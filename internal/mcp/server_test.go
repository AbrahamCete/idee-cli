package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbrahamCete/idee-cli/internal/idee"
)

type rpcTestError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcTestResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcTestError   `json:"error"`
}

func parseResponses(t *testing.T, raw []byte) []rpcTestResp {
	t.Helper()
	var out []rpcTestResp
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64*1024), maxFrameBytes+16)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r rpcTestResp
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatalf("response line is not JSON: %v\n%s", err, line)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan responses: %v", err)
	}
	return out
}

func byID(resps []rpcTestResp, id string) *rpcTestResp {
	for i := range resps {
		var got any
		if json.Unmarshal(resps[i].ID, &got) == nil {
			if fmt.Sprint(got) == id {
				return &resps[i]
			}
		}
	}
	return nil
}

type mockIDEE struct {
	srv       *httptest.Server
	hits      atomic.Int32
	mu        sync.Mutex
	searchOut string
	blockCh   chan struct{}
	blocked   chan struct{}
}

func newMockIDEE(t *testing.T) *mockIDEE {
	t.Helper()
	m := &mockIDEE{}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockIDEE) client() *idee.Client {
	return idee.NewClient(idee.WithProcessesBaseURL(m.srv.URL), idee.WithFeaturesBaseURL(m.srv.URL), idee.WithRetryDelay(0))
}

func stationsJSON(name string) string {
	return `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{"nombre":"` + name +
		`"},"geometry":{"type":"Point","coordinates":[-3.7,40.4]}}],"numberMatched":1,"numberReturned":1}`
}

func (m *mockIDEE) handle(w http.ResponseWriter, r *http.Request) {
	m.hits.Add(1)
	if m.blockCh != nil {
		select {
		case m.blocked <- struct{}{}:
		default:
		}
		select {
		case <-m.blockCh:
		case <-r.Context().Done():
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Crs", "<http://www.opengis.net/def/crs/OGC/1.3/CRS84>")
	switch r.URL.Path {
	case "/processes/getElevation/execution":
		_, _ = io.WriteString(w, `{"id":"GetElevacion","values":[648.1129760742188]}`)
	case "/processes/elevationProfile/execution":
		_, _ = io.WriteString(w, `{"crs":4326,"values":[[-3.7038,40.4168,648.1],[-3.7,40.42,655.8]],"distancias_sub":[479.8]}`)
	case "/processes/coordinatesTransform/execution":
		_, _ = io.WriteString(w, `{"x":440290.45805394615,"y":4474257.381891726}`)
	case "/collections/railwaystationnode/items", "/collections/damorweir/items":
		m.mu.Lock()
		out := m.searchOut
		m.mu.Unlock()
		if out == "" {
			out = stationsJSON("Estaci\u00f3n \u0085\u202e X")
		}
		_, _ = io.WriteString(w, out)
	default:
		http.NotFound(w, r)
	}
}

func initParamsJSON(proto string) string {
	return fmt.Sprintf(`{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":"tester","version":"1.0"}}`, proto)
}

func runMCP(t *testing.T, m *mockIDEE, opts serveOptions, lines ...string) ([]rpcTestResp, error) {
	t.Helper()
	input := strings.Join(lines, "\n") + "\n"
	var out bytes.Buffer
	err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(input), &out, opts)
	return parseResponses(t, out.Bytes()), err
}

func TestHandshakeAndToolsList(t *testing.T) {
	m := newMockIDEE(t)
	opts := defaultServeOptions()
	opts.writeShutdownTimeout = 200 * time.Millisecond
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","id":6,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"notifications/initialized"}`,
	}
	resps, err := runMCP(t, m, opts, lines...)
	if err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	if r := byID(resps, "1"); r == nil || r.Error == nil || r.Error.Code != -32600 {
		t.Fatalf("tools/list before init: %+v", r)
	}
	initResp := byID(resps, "2")
	if initResp == nil || initResp.Error != nil {
		t.Fatalf("initialize response: %+v", initResp)
	}
	var initResult struct {
		ProtocolVersion string `json:"protocolVersion"`
		Capabilities    struct {
			Tools map[string]any `json:"tools"`
		} `json:"capabilities"`
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(initResp.Result, &initResult); err != nil {
		t.Fatalf("initialize result: %v", err)
	}
	if initResult.ProtocolVersion != "2025-06-18" || initResult.ServerInfo.Name != "idee-cli" || initResult.ServerInfo.Version != "0.1.0" {
		t.Fatalf("initialize result = %+v", initResult)
	}
	if r := byID(resps, "3"); r == nil || r.Error == nil || !strings.Contains(r.Error.Message, "notifications/initialized") {
		t.Fatalf("tools/list awaiting initialized: %+v", r)
	}
	if byID(resps, "4") == nil {
		t.Fatal("missing tools/list response after initialized")
	}
	listResp := byID(resps, "4")
	var listResult struct {
		Tools []struct {
			Name        string         `json:"name"`
			Annotations map[string]any `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(listResp.Result, &listResult); err != nil {
		t.Fatalf("tools/list result: %v", err)
	}
	wantNames := []string{"idee_get_elevation", "idee_elevation_profile", "idee_transform_coords", "idee_search_transport", "idee_search_hydrography"}
	if len(listResult.Tools) != len(wantNames) {
		t.Fatalf("tools count = %d, want %d", len(listResult.Tools), len(wantNames))
	}
	for i, tool := range listResult.Tools {
		if tool.Name != wantNames[i] {
			t.Fatalf("tool[%d] = %q, want %q", i, tool.Name, wantNames[i])
		}
		ann := tool.Annotations
		if len(ann) != 4 || ann["readOnlyHint"] != true || ann["destructiveHint"] != false || ann["idempotentHint"] != true || ann["openWorldHint"] != true {
			t.Fatalf("tool %s annotations = %+v", tool.Name, ann)
		}
	}
	if r := byID(resps, "5"); r == nil || r.Error == nil || r.Error.Code != -32600 {
		t.Fatalf("second initialize: %+v", r)
	}
	if r := byID(resps, "6"); r == nil || r.Error != nil {
		t.Fatalf("ping: %+v", r)
	}
	if r := byID(resps, "7"); r == nil || r.Error == nil || r.Error.Code != -32600 {
		t.Fatalf("notifications/initialized with id: %+v", r)
	}
}

func TestHandshakeProtocolNegotiationAndValidation(t *testing.T) {
	m := newMockIDEE(t)
	opts := defaultServeOptions()
	resps, err := runMCP(t, m, opts,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"a","version":"b"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"cursor":""}}`,
	)
	if err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	if r := byID(resps, "1"); r == nil || r.Error == nil || r.Error.Code != -32602 {
		t.Fatalf("invalid initialize params: %+v", r)
	}
	if r := byID(resps, "2"); r == nil || r.Error != nil {
		t.Fatalf("valid initialize after bad params: %+v", r)
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(byID(resps, "2").Result, &res)
	if res.ProtocolVersion != "2024-11-05" {
		t.Fatalf("negotiated protocol = %q", res.ProtocolVersion)
	}
	if r := byID(resps, "3"); r == nil || r.Error != nil {
		t.Fatalf("tools/list cursor empty: %+v", r)
	}
}

func TestWholeFrameValidation(t *testing.T) {
	m := newMockIDEE(t)
	opts := defaultServeOptions()
	deepOK := strings.Repeat(`{"a":`, 61) + `1` + strings.Repeat(`}`, 61)  // root+params+_meta+61 = depth 64
	deepBad := strings.Repeat(`{"a":`, 62) + `1` + strings.Repeat(`}`, 62) // depth 65
	bigID := strings.Repeat("i", 1025)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping","x":"\ud800"}`,
		`{"jsonrpc":"2.0","id":4,"method":"ping","result":{}}`,
		`{"jsonrpc":"2.0","id":5,"method":"ping","Result":{}}`,
		`{"jsonrpc":"2.0","id":6,"method":"ping","params":{"_meta":{"x":` + deepBad + `}}}`,
		`[{"jsonrpc":"2.0","id":7,"method":"ping"}]`,
		`{"jsonrpc":"2.0","id":"` + bigID + `","method":"ping"}`,
		`{"jsonrpc":"2.0","id":8,"method":"ping","params":{"_meta":{"x":` + deepOK + `}}}`,
		`not json`,
	}
	resps, err := runMCP(t, m, opts, lines...)
	if err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	// The first 7 invalid frames each produce a single id:null JSON-RPC error or parse error.
	if len(resps) < 7 {
		t.Fatalf("expected at least 7 error responses, got %d: %+v", len(resps), resps)
	}
	for i := 0; i < 7; i++ {
		r := resps[i]
		if string(bytes.TrimSpace(r.ID)) != "null" || r.Error == nil {
			t.Fatalf("frame %d response should be id:null error, got %+v", i, r)
		}
	}
	if !strings.Contains(resps[0].Error.Message, "duplicate") {
		t.Fatalf("duplicate key message = %q", resps[0].Error.Message)
	}
	if resps[1].Error.Code != -32600 || !strings.Contains(resps[1].Error.Message, "surrogate") {
		t.Fatalf("surrogate response = %+v", resps[1])
	}
	if resps[5].Error.Code != -32600 || !strings.Contains(resps[5].Error.Message, "JSON object") {
		t.Fatalf("batch array response = %+v", resps[5])
	}
	if !strings.Contains(resps[6].Error.Message, "1024") {
		t.Fatalf("long id response = %+v", resps[6])
	}
	if resps[8].Error.Code != -32700 {
		t.Fatalf("malformed JSON response = %+v", resps[8])
	}
	// root-inclusive depth 64 is syntactically accepted
	if r8 := byID(resps, "8"); r8 == nil {
		t.Fatalf("deepOK frame not handled: %+v", resps)
	} else if r8.Error != nil && strings.Contains(r8.Error.Message, "nesting depth") {
		t.Fatalf("depth 64 frame rejected for nesting: %+v", r8.Error)
	}
}

type chanWriter struct {
	ch chan []byte
}

func (w *chanWriter) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	select {
	case w.ch <- cp:
	default:
	}
	return len(p), nil
}

func readFrame(t *testing.T, ch <-chan []byte, timeout time.Duration) rpcTestResp {
	t.Helper()
	select {
	case raw := <-ch:
		resps := parseResponses(t, raw)
		if len(resps) != 1 {
			t.Fatalf("expected 1 response per frame, got %d: %s", len(resps), raw)
		}
		return resps[0]
	case <-time.After(timeout):
		t.Fatal("timed out waiting for MCP response frame")
		return rpcTestResp{}
	}
}

func TestDuplicateActiveIDCollisionAndLateCompletion(t *testing.T) {
	m := newMockIDEE(t)
	m.blockCh = make(chan struct{})
	m.blocked = make(chan struct{}, 1)
	opts := defaultServeOptions()
	opts.toolTimeout = 5 * time.Second
	opts.eofDrainTimeout = 2 * time.Second

	inR, inW := io.Pipe()
	outW := &chanWriter{ch: make(chan []byte, 64)}
	done := make(chan error, 1)
	go func() {
		done <- serveStdio(context.Background(), m.client(), "0.1.0", inR, outW, opts)
	}()
	writeLine := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
	}
	writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")))
	if r := readFrame(t, outW.ch, 2*time.Second); byID([]rpcTestResp{r}, "1") == nil {
		t.Fatalf("initialize response: %+v", r)
	}
	writeLine(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	writeLine(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"idee_get_elevation","arguments":{"lat":40.4168,"lon":-3.7038}}}`)
	select {
	case <-m.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request did not start")
	}
	// Duplicate ID while the first response has not been written: id:null -32600 collision.
	writeLine(`{"jsonrpc":"2.0","id":10,"method":"ping"}`)
	collision := readFrame(t, outW.ch, 2*time.Second)
	if string(bytes.TrimSpace(collision.ID)) != "null" || collision.Error == nil || collision.Error.Code != -32600 || !strings.Contains(collision.Error.Message, "duplicate") {
		t.Fatalf("collision response = %+v", collision)
	}
	close(m.blockCh)
	result := readFrame(t, outW.ch, 3*time.Second)
	if string(bytes.TrimSpace(result.ID)) != "10" || result.Error != nil {
		t.Fatalf("original response = %+v", result)
	}

	// Second scenario: EOF arrives while a tool call is still in flight; late completion must not panic.
	m.blockCh = make(chan struct{})
	m.blocked = make(chan struct{}, 1)
	writeLine(`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"idee_get_elevation","arguments":{"lat":40.4168,"lon":-3.7038}}}`)
	select {
	case <-m.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("second upstream request did not start")
	}
	_ = inW.Close()
	time.AfterFunc(30*time.Millisecond, func() { close(m.blockCh) })
	late := readFrame(t, outW.ch, 3*time.Second)
	if string(bytes.TrimSpace(late.ID)) != "11" || late.Error != nil {
		t.Fatalf("late completion response = %+v", late)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveStdio late completion: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveStdio did not return after late completion")
	}
}

func TestIteratorShutdownTimeoutAndNoPanic(t *testing.T) {
	m := newMockIDEE(t)
	m.blockCh = make(chan struct{})
	m.blocked = make(chan struct{}, 1)
	opts := defaultServeOptions()
	opts.toolTimeout = 5 * time.Second
	opts.eofDrainTimeout = 60 * time.Millisecond
	opts.writeShutdownTimeout = 100 * time.Millisecond

	inR, inW := io.Pipe()
	outW := &chanWriter{ch: make(chan []byte, 64)}
	done := make(chan error, 1)
	go func() {
		done <- serveStdio(context.Background(), m.client(), "0.1.0", inR, outW, opts)
	}()
	writeLine := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
	}
	writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")))
	_ = readFrame(t, outW.ch, 2*time.Second)
	writeLine(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	writeLine(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"idee_get_elevation","arguments":{"lat":40.4168,"lon":-3.7038}}}`)
	select {
	case <-m.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request did not start")
	}
	// Close stdin while request is blocked; request ctx should cancel and server returns a bounded drain error.
	_ = inW.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected bounded EOF drain error for timed-out in-flight tool")
		}
		if !strings.Contains(err.Error(), "timed out") && !strings.Contains(err.Error(), "canceled") {
			t.Fatalf("unexpected shutdown error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("serveStdio hung on EOF drain")
	}
	close(m.blockCh)
}

func TestWireControlEscapingAndFrameCaps(t *testing.T) {
	m := newMockIDEE(t)
	opts := defaultServeOptions()
	lines := []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"idee_search_transport","arguments":{"kind":"stations"}}}`,
	}
	var out bytes.Buffer
	err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, opts)
	if err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	raw := out.Bytes()
	if bytes.Contains(raw, []byte("\u0085")) || bytes.Contains(raw, []byte("\u202e")) {
		t.Fatalf("wire frame contains raw C1/BiDi bytes")
	}
	if !bytes.Contains(raw, []byte(`\u0085`)) || !bytes.Contains(raw, []byte(`\u202e`)) {
		t.Fatalf("wire frame missing escaped C1/BiDi sequence")
	}

	// Inbound > 2 MiB frame rejected without killing the server; a later ping still works.
	huge := `{"jsonrpc":"2.0","id":3,"method":"ping"}` + strings.Repeat(" ", (2<<20)+10)
	in := strings.Join([]string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		huge,
		`{"jsonrpc":"2.0","id":4,"method":"ping"}`,
	}, "\n") + "\n"
	var out2 bytes.Buffer
	if err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(in), &out2, opts); err != nil {
		t.Fatalf("serveStdio oversized frame: %v", err)
	}
	resps := parseResponses(t, out2.Bytes())
	foundTooLarge := false
	for _, r := range resps {
		if r.Error != nil && strings.Contains(r.Error.Message, "exceeds") && string(bytes.TrimSpace(r.ID)) == "null" {
			foundTooLarge = true
		}
	}
	if !foundTooLarge {
		t.Fatalf("missing oversized-frame error: %s", out2.String())
	}
	if byID(resps, "4") == nil || byID(resps, "4").Error != nil {
		t.Fatalf("ping after oversized frame failed: %+v", byID(resps, "4"))
	}

	// Inbound > 1 MiB ingress queue budget (but < 2 MiB frame cap) rejected without empty-queue bypass.
	mid := `{"jsonrpc":"2.0","id":5,"method":"ping"}` + strings.Repeat(" ", (1<<20)+1024)
	inMid := strings.Join([]string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		mid,
		`{"jsonrpc":"2.0","id":6,"method":"ping"}`,
	}, "\n") + "\n"
	var out3 bytes.Buffer
	if err := serveStdio(context.Background(), m.client(), "0.1.0", strings.NewReader(inMid), &out3, opts); err != nil {
		t.Fatalf("serveStdio ingress overflow: %v", err)
	}
	resps3 := parseResponses(t, out3.Bytes())
	foundBudget := false
	for _, r := range resps3 {
		if r.Error != nil && strings.Contains(r.Error.Message, "ingress queue") {
			foundBudget = true
		}
	}
	if !foundBudget {
		t.Fatalf("missing ingress queue budget error: %s", out3.String())
	}
	if byID(resps3, "6") == nil || byID(resps3, "6").Error != nil {
		t.Fatalf("ping after ingress overflow failed: %+v", byID(resps3, "6"))
	}
}

func TestOversizedResponseFallsBackToBoundedError(t *testing.T) {
	m := newMockIDEE(t)
	big := strings.Repeat("A", (2<<20)+2000)
	m.searchOut = stationsJSON(big)
	opts := defaultServeOptions()
	lines := []string{
		fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")),
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"idee_search_transport","arguments":{"kind":"stations"}}}`,
	}
	resps, err := runMCP(t, m, opts, lines...)
	if err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	r := byID(resps, "2")
	if r == nil || r.Error != nil {
		t.Fatalf("expected bounded tool error response, got %+v", r)
	}
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(r.Result, &result); err != nil || !result.IsError || len(result.Content) != 1 {
		t.Fatalf("oversized response fallback = %+v err=%v", result, err)
	}
	if !strings.Contains(result.Content[0].Text, "response_too_large") && !strings.Contains(result.Content[0].Text, "exceeded") {
		t.Fatalf("fallback text = %s", result.Content[0].Text)
	}
}

func TestNotificationCancellation(t *testing.T) {
	m := newMockIDEE(t)
	m.blockCh = make(chan struct{})
	m.blocked = make(chan struct{}, 1)
	opts := defaultServeOptions()
	opts.toolTimeout = 5 * time.Second
	opts.eofDrainTimeout = 2 * time.Second
	inR, inW := io.Pipe()
	outW := &chanWriter{ch: make(chan []byte, 64)}
	done := make(chan error, 1)
	go func() { done <- serveStdio(context.Background(), m.client(), "0.1.0", inR, outW, opts) }()
	writeLine := func(s string) {
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatalf("write stdin: %v", err)
		}
	}
	writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, initParamsJSON("2025-06-18")))
	_ = readFrame(t, outW.ch, 2*time.Second)
	writeLine(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	writeLine(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"idee_get_elevation","arguments":{"lat":40.4168,"lon":-3.7038}}}`)
	select {
	case <-m.blocked:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream request did not start")
	}
	writeLine(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7,"reason":"user"}}`)
	writeLine(`{"jsonrpc":"2.0","id":8,"method":"ping"}`)
	// The next frame should be the ping response: canceled tool produces no response frame.
	next := readFrame(t, outW.ch, 2*time.Second)
	if string(bytes.TrimSpace(next.ID)) != "8" {
		t.Fatalf("expected ping id 8 after cancellation, got %+v", next)
	}
	close(m.blockCh)
	_ = inW.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serveStdio: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serveStdio did not finish")
	}
}
