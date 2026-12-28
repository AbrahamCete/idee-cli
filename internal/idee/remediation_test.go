package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func hasNote(notes []string, want string) bool {
	for _, n := range notes {
		if strings.Contains(n, want) {
			return true
		}
	}
	return false
}

func TestImplausibleCrestValuesAreOmittedWithANote(t *testing.T) {
	const note = "crest"
	for _, tt := range []struct {
		props     string
		elevation *float64
		length    *float64
		noted     bool
	}{
		{`"z_coron":99999`, nil, nil, true},
		{`"z_coron":95070`, nil, nil, true},
		{`"z_coron":94570`, nil, nil, true},
		{`"z_coron":9999`, nil, nil, true},
		{`"z_coron":9000.0`, nil, nil, true},
		{`"z_coron":5250`, nil, nil, true},
		{`"z_coron":3800.01`, nil, nil, true},
		{`"z_coron":0`, nil, nil, true},
		{`"z_coron":-5`, nil, nil, true},
		{`"z_coron":3800`, ptr(3800.0), nil, false},
		{`"z_coron":0.5`, ptr(0.5), nil, false},
		{`"z_coron":732,"long_coron":3385`, ptr(732.0), ptr(3385.0), false},
		{`"z_coron":732,"long_coron":0`, ptr(732.0), nil, true},
		{`"z_coron":732,"long_coron":-1`, ptr(732.0), nil, true},
		{`"z_coron":732,"long_coron":100000`, ptr(732.0), ptr(100000.0), false},
		{`"z_coron":732,"long_coron":100001`, ptr(732.0), nil, true},
		{`"z_coron":-999,"long_coron":-9999`, nil, nil, false}, // documented "unknown" sentinels
		{`"z_coron":null`, nil, nil, false},
	} {
		t.Run(tt.props, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				reply(w, collectionJSON(1, `{"type":"Feature","id":"A","properties":{`+tt.props+`},"geometry":null}`))
			})
			res, err := c.Search(context.Background(), SearchQuery{Kind: KindDams, Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			f := res.Features[0]
			same := func(got, want *float64) bool {
				return (got == nil) == (want == nil) && (got == nil || *got == *want)
			}
			if !same(f.CrestElevationM, tt.elevation) || !same(f.CrestLengthM, tt.length) {
				t.Errorf("feature = %+v", f)
			}
			if hasNote(res.Notes, note) != tt.noted {
				t.Errorf("notes = %q, want a crest note: %v", res.Notes, tt.noted)
			}
		})
	}
}

func TestExcessFeaturesAreRejectedBeforeDecoding(t *testing.T) {
	const n = 500_000
	body := `{"type":"FeatureCollection","features":[{}` + strings.Repeat(",{}", n-1) + `]}`
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { reply(w, body) })
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := c.Search(context.Background(), stationQuery())
	runtime.ReadMemStats(&after)
	wantKind(t, err, "upstream")
	// The bound covers reading the 1.5 MB body with a growing buffer, and little else.
	if got := after.TotalAlloc - before.TotalAlloc; got > 12<<20 {
		t.Fatalf("allocated %d MiB to refuse a %d KiB body", got>>20, len(body)>>10)
	}
}

func TestDecomposedNamesFoldLikeComposedOnes(t *testing.T) {
	for in, want := range map[string]string{
		"Ma\u0301laga": "malaga", "Málaga": "malaga", "MA\u0301LAGA": "malaga", "Logron\u0303o": "logrono", "A\u0308\u0301b": "ab",
	} {
		if got := foldText(in); got != want {
			t.Errorf("foldText(%+q) = %q, want %q", in, got, want)
		}
	}
	for _, stored := range []string{"Málaga", "Ma\u0301laga"} {
		for _, asked := range []string{"málaga", "ma\u0301laga"} {
			var filter string
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				filter = r.URL.Query().Get("filter")
				reply(w, collectionJSON(1, pointFeature("1", stored, -4.4, 36.7)))
			})
			res, err := c.Search(context.Background(), SearchQuery{Kind: KindStations, Name: &asked, Limit: 5})
			if err != nil || res.NumberReturned != 1 || filter != "nombre ILIKE '%m_l_g_%'" {
				t.Errorf("stored %+q, asked %+q: %+v, %v, filter %s", stored, asked, res, err, filter)
			}
		}
	}
}

func TestEmptyCoordinatesAreMissingGeometry(t *testing.T) {
	odd := func(geometry string) string {
		return `{"type":"Feature","id":"ODD","properties":{},"geometry":` + geometry + `}`
	}
	for _, g := range []string{`{"type":"Point","coordinates":[]}`, `{"type":"MultiPolygon","coordinates":[ ]}`} {
		c := featureServer(t, []string{pointFeature("OK", "a", -3.7, 40.4), odd(g)}, nil)
		res, err := c.Search(context.Background(), SearchQuery{Kind: KindPorts, Limit: 5})
		if err != nil {
			t.Fatalf("%s: %v", g, err)
		}
		if f := res.Features[1]; res.NumberReturned != 2 || f.GeometryStatus != GeometryMissing || f.Lat != nil || f.GeometryBBox != nil {
			t.Errorf("%s: %+v", g, res)
		}
	}
	for _, g := range []string{`{"type":"MultiPoint","coordinates":[[]]}`, `{"type":"Polygon","coordinates":[[]]}`, `{"type":"Point","coordinates":[1]}`} {
		_, err := one(t, KindPorts, odd(g))
		wantKind(t, err, "upstream")
	}
}

func TestIntegerPropertiesAcceptIntegralFloats(t *testing.T) {
	platforms := func(raw string) (Feature, error) {
		return one(t, KindStations, `{"type":"Feature","id":"A","properties":{"n_andenes":`+raw+`},"geometry":null}`)
	}
	for raw, want := range map[string]int64{"2": 2, "2.0": 2, "12.000": 12, "0.0": 0} {
		if f, err := platforms(raw); err != nil || f.Platforms == nil || *f.Platforms != want {
			t.Errorf("%s: %+v, %v", raw, f, err)
		}
	}
	for _, raw := range []string{"2.5", "2.01", `"2.0"`, "9223372036854775808.0"} {
		_, err := platforms(raw)
		wantKind(t, err, "upstream")
	}
}

func TestFeaturesHeaderTimeoutIs20Seconds(t *testing.T) {
	if got := NewClient().httpClient.Transport.(*http.Transport).ResponseHeaderTimeout; got != 20*time.Second {
		t.Errorf("features header timeout = %s", got)
	}
}

func TestStalledFeaturesFailPromptlyWithoutRetry(t *testing.T) {
	const headerLimit, deadline = 100 * time.Millisecond, 700 * time.Millisecond
	for _, http2 := range []bool{false, true} {
		t.Run(fmt.Sprintf("http2=%v", http2), func(t *testing.T) {
			var hits atomic.Int32
			release := make(chan struct{})
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				<-release
			}))
			if srv.EnableHTTP2 = http2; http2 {
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			defer close(release)
			c := NewClient(WithFeaturesBaseURL(srv.URL), WithRetryDelay(0), withFeaturesHeaderTimeout(headerLimit))
			if http2 {
				trusted := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
				cfg := c.httpClient.Transport.(*http.Transport).TLSClientConfig
				if cfg == nil {
					t.Fatal("the transport has no TLS configuration")
				}
				cfg.RootCAs = trusted
			}
			ctx, cancel := context.WithTimeout(context.Background(), deadline)
			defer cancel()
			start := time.Now()
			if _, err := c.Search(ctx, stationQuery()); err != context.DeadlineExceeded {
				t.Fatalf("error = %v, want a timeout", err)
			}
			if d := time.Since(start); d < headerLimit || d >= deadline {
				t.Errorf("stalled Features took %s", d)
			}
			if hits.Load() != 1 {
				t.Errorf("features hits = %d, want 1", hits.Load())
			}
		})
	}
}

func TestNotesSerialize(t *testing.T) {
	raw, _ := json.Marshal(SearchResult{})
	if strings.Contains(string(raw), "notes") {
		t.Errorf("empty notes serialized: %s", raw)
	}
}
