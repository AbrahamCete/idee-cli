package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AbrahamCete/idee-cli/internal/idee"
)

const dirtyStations = `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{"nombre":"Sol \u001b[31mred\u202e\u0085 end"},
"geometry":{"type":"Point","coordinates":[-3.7038,40.4168]}},{"type":"Feature","id":"B","properties":{"nombre":null},"geometry":null}],"numberMatched":9,"numberReturned":2}`

type fixture struct {
	app            *App
	stdout, stderr bytes.Buffer
	hits           atomic.Int32
	status         int
	path           string
	query          string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{status: 200}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits.Add(1)
		f.path, f.query = r.URL.Path, r.URL.Query().Get("filter")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Crs", "<http://www.opengis.net/def/crs/OGC/1.3/CRS84>")
		w.WriteHeader(f.status)
		body := map[string]string{
			"/processes/getElevation/execution":         `{"values":[648.1129760742188]}`,
			"/processes/elevationProfile/execution":     `{"crs":4326,"values":[[-3.7038,40.4168,648.1],[-3.7,40.42,-9999]],"distancias_sub":[479.8]}`,
			"/processes/coordinatesTransform/execution": `{"x":440290.45805394615,"y":4474257.381891726}`,
			"/collections":                          `{"collections":[{"id":"portnode","title":"Puertos"}]}`,
			"/processes":                            `{"processes":[{"id":"getElevation","title":"Altitud"}]}`,
			"/collections/railwaystationnode/items": dirtyStations,
		}[r.URL.Path]
		if body == "" {
			body = `{"type":"FeatureCollection","features":[],"numberMatched":0,"numberReturned":0}`
		}
		if r.URL.Query().Get("limit") != "2" {
			body = strings.Replace(body, `"numberMatched":9`, `"numberMatched":2`, 1)
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	f.app = &App{
		Version: "1.2.3", Stdout: &f.stdout, Stderr: &f.stderr, Stdin: strings.NewReader(""),
		Client: idee.NewClient(idee.WithProcessesBaseURL(srv.URL), idee.WithFeaturesBaseURL(srv.URL), idee.WithRetryDelay(0)),
	}
	return f
}

func (f *fixture) run(args ...string) int {
	f.stdout.Reset()
	f.stderr.Reset()
	return f.app.Run(context.Background(), args)
}

func TestCommandsProduceAttributedOutput(t *testing.T) {
	f := newFixture(t)
	for _, tt := range []struct {
		args []string
		path string
	}{
		{[]string{"elevation", "--lat", "40.4168", "--lon", "-3.7038"}, "/processes/getElevation/execution"},
		{[]string{"elevation", "--points=40.4168,-3.7038"}, "/processes/getElevation/execution"},
		{[]string{"profile", "--points", "40.4168,-3.7038; 40.42,-3.70", "--interval", "1000"}, "/processes/elevationProfile/execution"},
		{[]string{"transform", "--x", "-3.7038", "--y", "40.4168", "--from", "4326", "--to", "EPSG:25830"}, "/processes/coordinatesTransform/execution"},
		{[]string{"stations", "--bbox", "-3.71,40.40,-3.68,40.43"}, "/collections/railwaystationnode/items"},
		{[]string{"markerposts", "--km", "10", "--network", "road"}, "/collections/markerpost/items"},
		{[]string{"dams", "--name", "almendra"}, "/collections/damorweir/items"},
		{[]string{"infra", "--kind", "ports"}, "/collections/portnode/items"},
		{[]string{"infra", "--kind", "aerodromes", "--iata", "MAD"}, "/collections/aerodromenode/items"},
		{[]string{"infra", "--kind", "wetlands"}, "/collections/wetland/items"},
		{[]string{"infra", "--kind", "roads", "--lat", "40.4", "--lon", "-3.7", "--radius", "50"}, "/collections/roadlink/items"},
		{[]string{"collections"}, "/processes"},
	} {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			if code := f.run(tt.args...); code != ExitOK || f.stderr.Len() != 0 {
				t.Fatalf("exit = %d, stderr = %s", code, f.stderr.String())
			}
			if f.path != tt.path || !json.Valid(f.stdout.Bytes()) {
				t.Fatalf("path = %s, stdout = %s", f.path, f.stdout.String())
			}
			for _, want := range []string{`"attribution": "IGN / IDEE"`, `"license": "CC-BY 4.0"`, idee.LicenseURL, `"loopback_override": true`} {
				if !strings.Contains(f.stdout.String(), want) {
					t.Errorf("stdout lacks %s", want)
				}
			}
			if code := f.run(append(tt.args, "--human")...); code != ExitOK {
				t.Fatalf("human exit = %d, stderr = %s", code, f.stderr.String())
			}
			for _, want := range []string{"Source: IGN / IDEE, CC-BY 4.0", "Notice: a loopback override is active"} {
				if !strings.Contains(f.stdout.String(), want) {
					t.Errorf("human output lacks %q: %s", want, f.stdout.String())
				}
			}
		})
	}
}

func TestOutputIsSanitized(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{{"stations", "--limit", "2"}, {"stations", "--limit", "2", "--human"}} {
		if code := f.run(args...); code != ExitOK {
			t.Fatalf("exit = %d, %s", code, f.stderr.String())
		}
		if strings.ContainsAny(f.stdout.String(), "\x1b\u202e\u0085") {
			t.Errorf("%v leaked control runes: %q", args, f.stdout.String())
		}
	}
	for _, want := range []string{"Sol red end", "(unnamed) [B]", "position missing", "2 of 9 matches", "--offset 2"} {
		if !strings.Contains(f.stdout.String(), want) {
			t.Errorf("human output lacks %q:\n%s", want, f.stdout.String())
		}
	}
}

func TestMissingElevationIsNeverZero(t *testing.T) {
	f := newFixture(t)
	args := []string{"profile", "--points", "40.4168,-3.7038;40.42,-3.70", "--interval", "1000"}
	f.run(args...)
	if strings.Contains(f.stdout.String(), "9999") || strings.Contains(f.stdout.String(), `"elevation_m": 0`) || !strings.Contains(f.stdout.String(), `"status": "no_data"`) {
		t.Fatalf("stdout = %s", f.stdout.String())
	}
	f.run(append(args, "--human")...)
	if !strings.Contains(f.stdout.String(), "no data") || strings.Contains(f.stdout.String(), "Ascent:") {
		t.Fatalf("human = %s", f.stdout.String())
	}
}

func TestInvalidUsageExits2WithoutIO(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{
		{"bogus"}, {"elevation"}, {"elevation", "--lat", "40"}, {"elevation", "--lat", "-3.7", "--lon", "40.4"},
		{"elevation", "--lat", "40", "--lat", "41", "--lon", "-3"}, {"elevation", "--lat", "40", "--lat=40", "--lon", "-3"},
		{"stations", "--human", "--human"}, {"stations", "--human=maybe"}, {"stations", "--human=true", "-human"},
		{"elevation", "40", "-3"}, {"elevation", "--lat", "40", "--lon"}, {"elevation", "--points", "40;-3"},
		{"stations", "--name", ""}, {"stations", "--name", "  "}, {"stations", "--name", "\u200b"}, {"stations", "--name", "a\u202eb"},
		{"stations", "--name", "a\x00b"}, {"stations", "--name", "a\xffb"}, {"stations", "--name", "--human"},
		{"stations", "--limit", "0"}, {"stations", "--limit", "010"}, {"stations", "--limit", "+5"}, {"stations", "--offset", "-1"},
		{"stations", "--timeout", "0s"}, {"stations", "--timeout", "5"}, {"stations", "--timeout", "11m"}, {"stations", "--km", "3"},
		{"stations", "--lat", "40", "--lon", "-3"}, {"stations", "--radius", "5"}, {"stations", "--bbox", "40.4,-3.7,40.5,-3.6"},
		{"stations", "--lat", "40", "--lon", "-3", "--radius", "0"}, {"stations", "--lat", "40", "--lon", "-3", "--radius", "100000.01"},
		{"markerposts"}, {"markerposts", "--network", "road"}, {"infra"}, {"infra", "--kind", "address"}, {"infra", "--kind", "stations"},
		{"infra", "--kind", "roads"}, {"profile"}, {"profile", "--points", "40,-3"}, {"profile", "--points", "40,-3;43,-8", "--interval", "5"},
		{"transform", "--x", "1"}, {"transform", "--x", "-3", "--y", "40", "--from", "4326", "--to", "1"},
		{"collections", "x"}, {"mcp", "x"}, {"version", "x"}, {"help", "a", "b"}, {"help", "nope"}, {"--help", "x"}, {"bogus", "--help"}, {"stations", "--name", "x", "--", "-h"},
	} {
		if code := f.run(args...); code != ExitUsage || f.stdout.Len() != 0 || !strings.Contains(f.stderr.String()+"invalid", "invalid") {
			t.Errorf("%q: exit = %d, stdout = %q, stderr = %q", args, code, f.stdout.String(), f.stderr.String())
		}
	}
	if f.hits.Load() != 0 {
		t.Fatalf("invalid usage caused %d requests", f.hits.Load())
	}
}

func TestExitCodes(t *testing.T) {
	f := newFixture(t)
	f.status = 429
	if code := f.run("stations"); code != ExitUpstream || !strings.Contains(f.stderr.String(), `"rate_limited"`) {
		t.Fatalf("429: exit = %d, %s", code, f.stderr.String())
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"values":[-9999]}`)
	}))
	defer srv.Close()
	f.app.Client = idee.NewClient(idee.WithProcessesBaseURL(srv.URL))
	if code := f.run("elevation", "--lat", "36", "--lon", "-3", "--human"); code != ExitNotFound || !strings.HasPrefix(f.stderr.String(), "Error: ") {
		t.Fatalf("no data: exit = %d, %s", code, f.stderr.String())
	}
}

func TestHelpAndVersion(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"-h"}} {
		if code := f.run(args...); code != ExitOK || f.stdout.String() != usageText {
			t.Fatalf("%v: exit = %d", args, code)
		}
	}
	for name := range commands {
		if !strings.Contains(usageText, "\n  "+name+" ") {
			t.Errorf("usage omits %s", name)
		}
		if code := f.run("help", name); code != ExitOK || !strings.Contains(f.stdout.String(), "Usage: idee "+name) {
			t.Errorf("help %s: exit = %d", name, code)
		}
		for _, flag := range commands[name].flags {
			if !strings.Contains(f.stdout.String(), "--"+flag) {
				t.Errorf("help %s omits --%s", name, flag)
			}
		}
	}
	f.run("help", "transform")
	if !strings.Contains(f.stdout.String(), "25830  ETRS89 / UTM zone 30N") {
		t.Errorf("transform help lacks the EPSG list: %s", f.stdout.String())
	}
	if code := f.run("version"); code != ExitOK || !strings.Contains(f.stdout.String(), `"version": "1.2.3"`) {
		t.Fatalf("version = %d %s", code, f.stdout.String())
	}
	if code := f.run("version", "--human"); code != ExitOK || f.stdout.String() != "idee-cli 1.2.3\n" {
		t.Fatalf("version --human = %d %q", code, f.stdout.String())
	}
}

func TestCommandHelpFlagPrintsHelpAndExits0(t *testing.T) {
	f := newFixture(t)
	names := []string{"mcp", "version", "help"}
	for name := range commands {
		names = append(names, name)
	}
	for _, name := range names {
		f.run("help", name)
		want := f.stdout.String()
		for _, args := range [][]string{{name, "-h"}, {name, "--help"}, {name, "--human", "--help"}, {name, "--bogus", "x", "-h"}} {
			if code := f.run(args...); code != ExitOK || f.stdout.String() != want || f.stderr.Len() != 0 {
				t.Errorf("%q: exit = %d, stdout = %q, stderr = %q", args, code, f.stdout.String(), f.stderr.String())
			}
		}
	}
	if f.hits.Load() != 0 {
		t.Fatalf("help caused %d requests", f.hits.Load())
	}
}

func TestHumanElevationShowsTheSeaNote(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"values":[0]}`)
	}))
	defer srv.Close()
	f.app.Client = idee.NewClient(idee.WithProcessesBaseURL(srv.URL))
	if code := f.run("elevation", "--lat", "36.65", "--lon", "-4.4", "--human"); code != ExitOK || !strings.Contains(f.stdout.String(), "Note: 0 m may be sea") {
		t.Fatalf("exit = %d, stdout = %s", code, f.stdout.String())
	}
}

func TestHelpStatesTheLimitsOfTheData(t *testing.T) {
	for topic, want := range map[string]string{"elevation": "0 m", "profile": "shorter legs", "dams": "implausible"} {
		if !strings.Contains(helpTexts[topic], want) {
			t.Errorf("help %s does not mention %q", topic, want)
		}
	}
}

func TestDiagnosticsRedactHiddenSecrets(t *testing.T) {
	f := newFixture(t)
	for _, secret := range []string{"Bearer abc123secret", "Bear\u202eer abc123secret", "https://u:abc123secret@example.com/x"} {
		if code := f.run(secret); code != ExitUsage || strings.Contains(f.stderr.String(), "abc123secret") {
			t.Errorf("%q: exit = %d, stderr = %s", secret, code, f.stderr.String())
		}
	}
}

type blockedWriter struct{ release chan struct{} }

func (w *blockedWriter) Write(p []byte) (int, error) { <-w.release; return len(p), nil }

func TestBlockedStdoutHonoursTheDeadline(t *testing.T) {
	f := newFixture(t)
	w := &blockedWriter{release: make(chan struct{})}
	defer close(w.release)
	f.app.Stdout = w
	start := time.Now()
	if code := f.run("stations", "--timeout", "100ms"); code != ExitUpstream || !strings.Contains(f.stderr.String(), "timeout") {
		t.Fatalf("exit = %d, stderr = %s", code, f.stderr.String())
	}
	f.app.Stderr = w
	if code := f.run("bogus"); code != ExitUsage {
		t.Fatalf("exit with blocked stderr = %d", code)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("blocked writers were not bounded")
	}
}

func TestMCPErrorsSetTheExitCode(t *testing.T) {
	f := newFixture(t)
	f.app.RunMCP = func(context.Context, *idee.Client, io.Reader, io.Writer) error { return errors.New("broken pipe") }
	if code := f.run("mcp"); code != ExitUpstream || !strings.Contains(f.stderr.String(), "broken pipe") {
		t.Fatalf("exit = %d, stderr = %s", code, f.stderr.String())
	}
}
