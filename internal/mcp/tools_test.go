package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/AbrahamCete/idee-cli/internal/idee"
)

func handshakeLines() []string {
	return []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
}

func callLine(id int, name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

type toolCase struct{ tool, args string }

func runTools(t *testing.T, m *mockIDEE, cases []toolCase) []*rpcTestResp {
	t.Helper()
	// Calls run in batches, because the server refuses more than maxInflightToolCalls at once.
	out := make([]*rpcTestResp, 0, len(cases))
	for start := 0; start < len(cases); start += maxInflightToolCalls {
		batch := cases[start:min(start+maxInflightToolCalls, len(cases))]
		lines := handshakeLines()
		for i, c := range batch {
			lines = append(lines, callLine(100+i, c.tool, c.args))
		}
		resps, err := runMCP(t, m, defaultServeOptions(), lines...)
		if err != nil {
			t.Fatalf("serveStdio: %v", err)
		}
		for i := range batch {
			out = append(out, byID(resps, fmt.Sprint(100+i)))
		}
	}
	return out
}

func toolText(t *testing.T, r *rpcTestResp) (string, bool) {
	t.Helper()
	if r == nil || r.Error != nil {
		t.Fatalf("tool response = %+v", r)
	}
	var res struct {
		Content []struct{ Type, Text string }
		IsError bool
	}
	if err := json.Unmarshal(r.Result, &res); err != nil || len(res.Content) != 1 || res.Content[0].Type != "text" {
		t.Fatalf("tool result = %s, %v", r.Result, err)
	}
	return res.Content[0].Text, res.IsError
}

func TestEveryToolReturnsAttributedData(t *testing.T) {
	cases := []toolCase{
		{"idee_search_transport", `{"kind":"stations","bbox":[-3.71,40.40,-3.68,40.43],"limit":5}`},
		{"idee_search_hydrography", `{"kind":"dams","lat":40.4,"lon":-3.7,"radius_m":1000}`},
	}
	for i, r := range runTools(t, newMockIDEE(t), cases) {
		text, isErr := toolText(t, r)
		if isErr || !strings.Contains(text, `"attribution":"IGN / IDEE"`) || !strings.Contains(text, `"loopback_override":true`) {
			t.Errorf("%+v: %s", cases[i], text)
		}
	}
}

func TestInvalidArgumentsNeverReachTheNetwork(t *testing.T) {
	m := newMockIDEE(t)
	cases := []toolCase{
		{"unknown_tool", `{}`},
		{"idee_get_elevation", `{"lat":40.4168,"lon":-3.7038}`},
		{"idee_elevation_profile", `{"points":[{"lat":40,"lon":-3},{"lat":40.1,"lon":-3}]}`},
		{"idee_transform_coords", `{"x":-3.7,"y":40.4,"source_epsg":4326,"target_epsg":25830}`},
		{"idee_search_transport", `{"kind":"stations","lat":"40","lon":-3,"radius_m":5}`},
		{"idee_search_transport", `{"kind":"stations","lat":null,"lon":-3,"radius_m":5}`},
		{"idee_search_transport", `{"kind":"stations","lat":-3.7,"lon":40.4,"radius_m":5}`},
		{"idee_search_transport", `{"kind":"stations","lat":45.0000000000000000001,"lon":-3,"radius_m":5}`},
		{"idee_search_transport", `{"kind":"stations","extra":1}`},
		{"idee_search_transport", `{"kind":"stations","limit":5.5}`},
		{"idee_search_transport", `{}`},
		{"idee_search_transport", `{"kind":"address"}`},
		{"idee_search_transport", `{"kind":"dams"}`},
		{"idee_search_hydrography", `{"kind":"stations"}`},
		{"idee_search_hydrography", `{"kind":"dams","iata":"MAD"}`},
		{"idee_search_transport", `{"kind":"roads"}`},
		{"idee_search_transport", `{"kind":"markerposts","network":"road"}`},
		{"idee_search_transport", `{"kind":"stations","lat":40.4,"lon":-3.7}`},
		{"idee_search_transport", `{"kind":"stations","bbox":[40.40,-3.71,40.43,-3.68]}`},
		{"idee_search_transport", `{"kind":"stations","bbox":"-3.71,40.40,-3.68,40.43"}`},
		{"idee_search_transport", `{"kind":"stations","name":""}`},
		{"idee_search_transport", `{"kind":"stations","name":"\u200b\u200b"}`},
		{"idee_search_transport", `{"kind":"stations","station_code":"1' OR 1=1"}`},
		{"idee_search_transport", `{"kind":"stations","limit":201}`},
		{"idee_search_transport", `{"kind":"stations","offset":-1}`},
	}
	for i, r := range runTools(t, m, cases) {
		if r == nil || r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("%+v: %+v", cases[i], r)
		}
	}
	if m.hits.Load() != 0 {
		t.Fatalf("invalid arguments caused %d requests", m.hits.Load())
	}
}

func TestToolErrorsAreStructured(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"rate limited": {429, ``, `"code":"rate_limited"`},
		"server error": {500, `secret http://internal.example/x`, `"code":"upstream_error"`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			client := idee.NewClient(idee.WithFeaturesBaseURL(srv.URL))
			resp := handleToolCall(context.Background(), client, json.RawMessage(`1`), json.RawMessage(`{"name":"idee_search_transport","arguments":{"kind":"stations"}}`), 0)
			res, ok := resp.Result.(toolCallResult)
			if !ok || !res.IsError || !strings.Contains(res.Content[0].Text, tt.want) || strings.Contains(res.Content[0].Text, "internal.example") {
				t.Fatalf("response = %+v", resp)
			}
		})
	}
}

func TestSchemasMatchHandlers(t *testing.T) {
	tools := listTools()
	if len(tools) != len(toolHandlers) {
		t.Fatalf("%d tools listed, %d handled", len(tools), len(toolHandlers))
	}
	for _, tool := range tools {
		h, ok := toolHandlers[tool.Name]
		if !ok {
			t.Fatalf("%s has no handler", tool.Name)
		}
		properties := tool.InputSchema["properties"].(map[string]any)
		if len(properties) != len(h.args) || tool.InputSchema["additionalProperties"] != false {
			t.Errorf("%s: %d schema properties, %d accepted arguments", tool.Name, len(properties), len(h.args))
		}
		for name := range properties {
			if !h.args[name] {
				t.Errorf("%s: schema property %q is not accepted", tool.Name, name)
			}
		}
	}
	raw, _ := json.Marshal(tools)
	for _, hint := range []string{`"readOnlyHint":true`, `"destructiveHint":false`, `"idempotentHint":true`, `"openWorldHint":true`} {
		if strings.Count(string(raw), hint) != len(toolHandlers) {
			t.Errorf("%s is not explicit on every tool", hint)
		}
	}
	for _, removed := range []string{"idee_get_elevation", "idee_elevation_profile", "idee_transform_coords"} {
		if strings.Contains(string(raw), removed) {
			t.Errorf("the tool list still mentions %s", removed)
		}
	}
}

func TestInitializeRequiresClientIdentity(t *testing.T) {
	for name, params := range map[string]string{
		"no capabilities": `{"protocolVersion":"2025-06-18","clientInfo":{"name":"a","version":"1"}}`,
		"no client info":  `{"protocolVersion":"2025-06-18","capabilities":{}}`,
		"no name":         `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"version":"1"}}`,
		"blank version":   `{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"a","version":" "}}`,
	} {
		t.Run(name, func(t *testing.T) {
			resps, err := runMCP(t, newMockIDEE(t), defaultServeOptions(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+params+`}`,
				`{"jsonrpc":"2.0","method":"notifications/initialized"}`, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
			if err != nil {
				t.Fatal(err)
			}
			if r := byID(resps, "1"); r == nil || r.Error == nil || r.Error.Code != -32602 {
				t.Fatalf("initialize = %+v", r)
			}
			if r := byID(resps, "2"); r == nil || r.Error == nil || r.Error.Code != -32600 {
				t.Fatalf("tools/list after a failed handshake = %+v", r)
			}
		})
	}
}

func TestUnicodeFoldedEnvelopeKeyIsRejected(t *testing.T) {
	resps, err := runMCP(t, newMockIDEE(t), defaultServeOptions(), "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\",\"re\u017fult\":{}}")
	if err != nil || len(resps) != 1 || resps[0].Error == nil || resps[0].Error.Code != -32600 || string(resps[0].ID) != "null" {
		t.Fatalf("responses = %+v, %v", resps, err)
	}
}

// slowReader drains steadily, but takes longer than one progress window per frame.
type slowReader struct {
	delay time.Duration
	limit int
	total int
}

func (w *slowReader) Write(p []byte) (int, error) {
	for off := 0; off < len(p); off += w.limit {
		time.Sleep(w.delay)
	}
	w.total += len(p)
	return len(p), nil
}

func TestSteadySlowReaderIsNotCutOff(t *testing.T) {
	m := newMockIDEE(t)
	m.searchOut = stationsJSON(strings.Repeat("A", 1<<20))
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 250 * time.Millisecond
	out := &slowReader{delay: 20 * time.Millisecond, limit: 32 << 10}
	in := strings.Join(append(handshakeLines(), callLine(2, "idee_search_transport", `{"kind":"stations"}`)), "\n") + "\n"
	if err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(in), out, opts); err != nil {
		t.Fatalf("steady reader cut off after %d bytes: %v", out.total, err)
	}
	if out.total < 1<<20 {
		t.Fatalf("wrote %d bytes, want the full frame", out.total)
	}
}

type stuckWriter struct{ release chan struct{} }

func (w *stuckWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }

func TestStuckReaderEndsTheSession(t *testing.T) {
	opts := defaultServeOptions()
	opts.writeProgressTimeout = 50 * time.Millisecond
	out := &stuckWriter{release: make(chan struct{})}
	defer close(out.release)
	done := make(chan error, 1)
	go func() {
		done <- serveStdio(context.Background(), newMockIDEE(t).client(), "0.1.0", strings.NewReader(handshakeLines()[0]+"\n"), out, opts)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a blocked stdout was reported as success")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the server hung on a blocked stdout")
	}
}

func TestEOFDrainCoversToolTimeout(t *testing.T) {
	opts := defaultServeOptions()
	if opts.eofDrainTimeout <= opts.toolTimeout {
		t.Fatalf("EOF drain %v does not cover tool timeout %v", opts.eofDrainTimeout, opts.toolTimeout)
	}
}

func TestOversizedFallbackTerminatesForAnyCap(t *testing.T) {
	for _, limit := range []int{1, 50, 1000} {
		resp := toolJSONResponse(json.RawMessage(`1`), strings.Repeat("A", 2000), false, limit)
		res, ok := resp.Result.(toolCallResult)
		if !ok || !res.IsError || !strings.Contains(res.Content[0].Text, "response_too_large") {
			t.Fatalf("cap %d: %+v", limit, resp)
		}
	}
}

func TestToolDescriptionsStateDataLimits(t *testing.T) {
	want := map[string][]string{
		"idee_search_transport":   {"need a bbox"},
		"idee_search_hydrography": {"implausible"},
	}
	for _, tool := range listTools() {
		for _, text := range want[tool.Name] {
			if !strings.Contains(strings.ToLower(tool.Description), text) {
				t.Errorf("%s does not mention %q", tool.Name, text)
			}
		}
	}
}

func TestToolsShareNameMatchingAndZeroNotes(t *testing.T) {
	names := map[string]string{
		"stations": "Estación de Alacant-Terminal", "dams": "Presa de Ourense", "wetlands": "Laguna de Eivissa",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind := map[string]string{"railwaystationnode": "stations", "damorweir": "dams", "wetland": "wetlands"}[strings.Split(r.URL.Path, "/")[2]]
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Crs", "<http://www.opengis.net/def/crs/OGC/1.3/CRS84>")
		_, _ = fmt.Fprintf(w, `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{"nombre":%q},"geometry":null}],"numberMatched":1,"numberReturned":1}`, names[kind])
	}))
	defer srv.Close()
	client := idee.NewClient(idee.WithFeaturesBaseURL(srv.URL))
	for _, tt := range []struct{ tool, args, want string }{
		{"idee_search_transport", `{"kind":"stations","name":"Alicante Terminal"}`, "Alacant-Terminal"},
		{"idee_search_transport", `{"kind":"stations","name":"Zuera"}`, "some stations have no name"},
		{"idee_search_hydrography", `{"kind":"dams","name":"Embalse de Orense"}`, "Presa de Ourense"},
		{"idee_search_hydrography", `{"kind":"wetlands","name":"Laguna Ibiza"}`, "Laguna de Eivissa"},
		{"idee_search_hydrography", `{"kind":"dams","name":"Embalse de Zuera"}`, "most dams have no name"},
	} {
		var args toolArgs
		if err := json.Unmarshal([]byte(tt.args), &args); err != nil {
			t.Fatal(err)
		}
		res, err := toolHandlers[tt.tool].call(context.Background(), client, args)
		raw, _ := json.Marshal(res)
		if err != nil || !strings.Contains(string(raw), tt.want) {
			t.Errorf("%s %s: %s, %v", tt.tool, tt.args, raw, err)
		}
	}
}
