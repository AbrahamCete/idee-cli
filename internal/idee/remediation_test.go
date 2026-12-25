package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// longDiagonalBody reproduces IDEE's Sevilla-Valencia answer at 5,000 m: 109 samples evenly
// spaced in degrees, while every declared step is the same nominal 5,012.0 m.
func longDiagonalBody(a, b Point, step func(i int) float64) string {
	const legs = 108
	values, steps := make([]string, 0, legs+1), make([]string, 0, legs)
	for i := 0; i <= legs; i++ {
		t := float64(i) / legs
		p := Point{Lat: a.Lat + t*(b.Lat-a.Lat), Lon: a.Lon + t*(b.Lon-a.Lon)}
		if i == legs {
			p = b
		}
		values = append(values, fmt.Sprintf("[%v,%v,100]", p.Lon, p.Lat))
		if i > 0 {
			steps = append(steps, fmt.Sprint(step(i)))
		}
	}
	return `{"id":"ElevationProfile","crs":4326,"values":[` + strings.Join(values, ",") + `],"distancias_sub":[` + strings.Join(steps, ",") + `]}`
}

func TestProfileAcceptsNominalStepsOnLongDiagonals(t *testing.T) {
	sevilla, valencia := Point{Lat: 37.3891, Lon: -5.9845}, Point{Lat: 39.4699, Lon: -0.3763}
	line := []Point{sevilla, valencia}
	run := func(step func(int) float64) (*ProfileResult, error) {
		return processClient(t, profilePath, longDiagonalBody(sevilla, valencia, step), nil).Profile(context.Background(), line, 5000)
	}
	res, err := run(func(int) float64 { return 5012 })
	if err != nil {
		t.Fatal(err)
	}
	worst, total := 0.0, 0.0
	for i := 1; i < len(res.Samples); i++ {
		a, b := res.Samples[i-1], res.Samples[i]
		d := geodesic(Point{a.Lat, a.Lon}, Point{b.Lat, b.Lon})
		total += d
		worst = math.Max(worst, math.Abs(5012-d)/d)
	}
	if worst < 0.011 || worst > 0.013 {
		t.Fatalf("fixture drift = %.4f, want about 0.012", worst)
	}
	// The length comes from the positions, not from the nominal steps.
	if res.SampleCount != 109 || math.Abs(res.LengthM-total) > 1e-6 {
		t.Fatalf("samples = %d, length = %v, want %v", res.SampleCount, res.LengthM, total)
	}
	for name, factor := range map[string]float64{"15% too long": 1.15, "15% too short": 0.85, "zero": 0} {
		t.Run(name, func(t *testing.T) {
			_, err := run(func(i int) float64 {
				if i == 50 {
					return 5012 * factor
				}
				return 5012
			})
			wantKind(t, err, "upstream")
		})
	}
}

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

func TestZeroElevationCarriesASeaNote(t *testing.T) {
	const note = "0 m may be sea; IDEE fills coastal sea cells with 0"
	line := []Point{sol, {40.42, -3.70}}
	for _, tt := range []struct {
		name, a, b string
		noted      bool
	}{
		{"zero", "0", "12", true},
		{"negative zero", "12", "-0.0", true},
		{"near zero", "0.01", "12", false},
		{"no data", "-9999", "12", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, err := processClient(t, elevationPath, `{"values":[`+tt.a+`,`+tt.b+`]}`, nil).Elevation(context.Background(), line)
			if err != nil {
				t.Fatal(err)
			}
			body := `{"crs":4326,"values":[[-3.7038,40.4168,` + tt.a + `],[-3.7,40.42,` + tt.b + `]],"distancias_sub":[479.8]}`
			p, err := processClient(t, profilePath, body, nil).Profile(context.Background(), line, 1000)
			if err != nil {
				t.Fatal(err)
			}
			if hasNote(e.Notes, note) != tt.noted || hasNote(p.Notes, note) != tt.noted {
				t.Fatalf("elevation notes = %q, profile notes = %q, want note: %v", e.Notes, p.Notes, tt.noted)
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

func TestOnlyFeaturesHasAHeaderTimeout(t *testing.T) {
	c := NewClient()
	limit := func(e endpoint) time.Duration { return e.httpClient.Transport.(*http.Transport).ResponseHeaderTimeout }
	if got := limit(c.features); got < 15*time.Second || got > 20*time.Second {
		t.Errorf("features header timeout = %s", got)
	}
	if got := limit(c.processes); got != 0 {
		t.Errorf("processes header timeout = %s, want none", got)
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
			c := NewClient(WithProcessesBaseURL(srv.URL), WithFeaturesBaseURL(srv.URL), WithRetryDelay(0), withFeaturesHeaderTimeout(headerLimit))
			if http2 {
				trusted := srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
				for _, e := range []endpoint{c.features, c.processes} {
					cfg := e.httpClient.Transport.(*http.Transport).TLSClientConfig
					if cfg == nil {
						t.Fatal("the transport has no TLS configuration")
					}
					cfg.RootCAs = trusted
				}
			}
			timed := func(call func(context.Context) error) time.Duration {
				ctx, cancel := context.WithTimeout(context.Background(), deadline)
				defer cancel()
				start := time.Now()
				if err := call(ctx); err != context.DeadlineExceeded {
					t.Fatalf("error = %v, want a timeout", err)
				}
				return time.Since(start)
			}
			if d := timed(func(ctx context.Context) error { _, err := c.Search(ctx, stationQuery()); return err }); d < headerLimit || d >= deadline {
				t.Errorf("stalled Features took %s", d)
			}
			if hits.Load() != 1 {
				t.Errorf("features hits = %d, want 1", hits.Load())
			}
			if d := timed(func(ctx context.Context) error { _, err := c.Elevation(ctx, []Point{sol}); return err }); d < deadline-20*time.Millisecond {
				t.Errorf("Processes gave up after %s, before its deadline", d)
			}
		})
	}
}

func TestNotesSerialize(t *testing.T) {
	raw, _ := json.Marshal(ElevationResult{})
	if strings.Contains(string(raw), "notes") {
		t.Errorf("empty notes serialized: %s", raw)
	}
}
