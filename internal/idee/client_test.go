package idee

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	emptyFC   = `{"type":"FeatureCollection","features":[],"numberMatched":0,"numberReturned":0}`
	crsHeader = "<" + crs84 + ">"
)

var sol = Point{Lat: 40.4168, Lon: -3.7038}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// testClient serves the API from a loopback handler.
func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(WithFeaturesBaseURL(srv.URL), WithRetryDelay(0))
}

func reply(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Crs", crsHeader)
	_, _ = io.WriteString(w, body)
}

func stationQuery() SearchQuery { return SearchQuery{Kind: KindStations, Limit: 10} }

func search(c *Client) error {
	_, err := c.Search(context.Background(), stationQuery())
	return err
}

func wantKind(t *testing.T, err error, want string) {
	t.Helper()
	var v *ValidationError
	var u *UpstreamError
	got := "other"
	switch {
	case err == nil:
		got = "none"
	case errors.As(err, &v):
		got = "validation"
	case errors.As(err, &u):
		got = "upstream"
	}
	if got != want {
		t.Fatalf("error kind = %s (%v), want %s", got, err, want)
	}
}

func TestStatusesThatNeverRetry(t *testing.T) {
	for _, status := range []int{400, 403, 404, 429, 500, 502, 504} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var hits atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(status)
			})
			err := search(c)
			wantKind(t, err, "upstream")
			var u *UpstreamError
			errors.As(err, &u)
			if u.StatusCode != status || u.Blocked != (status == 403 || status == 429) {
				t.Fatalf("error = %+v", u)
			}
			if hits.Load() != 1 {
				t.Fatalf("hits = %d, want 1", hits.Load())
			}
		})
	}
}

func Test503RetryPolicy(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		hits   int32
	}{
		{"absent header", nil, 2},
		{"zero", []string{"0"}, 2},
		{"identical repeats", []string{"0", "0"}, 2},
		{"blank", []string{""}, 1},
		{"conflicting", []string{"0", "1"}, 1},
		{"above five seconds", []string{"6"}, 1},
		{"int64 overflow", []string{"999999999999999999999999"}, 1},
		{"duration overflow", []string{"9223372036854775807"}, 1},
		{"wraps to a small duration", []string{"18446744074"}, 1},
		{"negative", []string{"-1"}, 1},
		{"text", []string{"soon"}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					for _, v := range tt.values {
						w.Header().Add("Retry-After", v)
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				reply(w, emptyFC)
			})
			err := search(c)
			if hits.Load() != tt.hits {
				t.Fatalf("hits = %d, want %d", hits.Load(), tt.hits)
			}
			if (err == nil) != (tt.hits == 2) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	t.Run("http dates", func(t *testing.T) {
		now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
		for offset, want := range map[time.Duration]int32{-time.Hour: 2, 6 * time.Second: 1, 24 * time.Hour: 1} {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Retry-After", now.Add(offset).Format(http.TimeFormat))
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				reply(w, emptyFC)
			}))
			c := NewClient(WithFeaturesBaseURL(srv.URL), WithRetryDelay(0), WithNowFunc(func() time.Time { return now }))
			_ = search(c)
			srv.Close()
			if hits.Load() != want {
				t.Errorf("date offset %s: hits = %d, want %d", offset, hits.Load(), want)
			}
		}
	})
	t.Run("only one retry", func(t *testing.T) {
		var hits atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		wantKind(t, search(c), "upstream")
		if hits.Load() != 2 {
			t.Fatalf("hits = %d, want 2", hits.Load())
		}
	})
}

func TestTransportErrorsNeverRetry(t *testing.T) {
	for name, cause := range map[string]error{
		"unknown authority": x509.UnknownAuthorityError{},
		"tls alert":         tls.AlertError(40),
		"connection cut":    io.ErrUnexpectedEOF,
	} {
		t.Run(name, func(t *testing.T) {
			var n atomic.Int32
			c := NewClient(WithRetryDelay(0), WithHTTPClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				n.Add(1)
				return nil, cause
			})}))
			wantKind(t, search(c), "upstream")
			if n.Load() != 1 {
				t.Fatalf("attempts = %d, want 1", n.Load())
			}
		})
	}
	t.Run("corrupt gzip", func(t *testing.T) {
		var hits atomic.Int32
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Content-Encoding", "gzip")
			reply(w, "not gzip")
		})
		wantKind(t, search(c), "upstream")
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1", hits.Load())
		}
	})
}

func TestRedirectGuard(t *testing.T) {
	var foreignHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		foreignHits.Add(1)
		reply(w, emptyFC)
	}))
	defer other.Close()
	tests := []struct {
		name     string
		status   int
		location func(r *http.Request) string
		want     string
	}{
		{"same target 302", 302, func(r *http.Request) string { return r.URL.RequestURI() }, "none"},
		{"same target 307", 307, func(r *http.Request) string { return r.URL.RequestURI() }, "none"},
		{"same target 308", 308, func(r *http.Request) string { return r.URL.RequestURI() }, "none"},
		{"cross origin", 302, func(r *http.Request) string { return other.URL + r.URL.RequestURI() }, "upstream"},
		{"other path", 302, func(r *http.Request) string { return "/collections/address/items?" + r.URL.RawQuery }, "upstream"},
		{"escaped path", 302, func(r *http.Request) string {
			return strings.Replace(r.URL.RequestURI(), "/items", "%2Fitems", 1)
		}, "upstream"},
		{"other query", 302, func(r *http.Request) string { return r.URL.Path + "?f=json&limit=1&offset=0" }, "upstream"},
		{"dropped query", 302, func(r *http.Request) string { return r.URL.Path }, "upstream"},
		{"fragment", 302, func(r *http.Request) string { return r.URL.RequestURI() + "#x" }, "upstream"},
		{"credentials", 302, func(r *http.Request) string { return "http://user:pw@" + r.Host + r.URL.RequestURI() }, "upstream"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					w.Header().Set("Location", tt.location(r))
					w.WriteHeader(tt.status)
					return
				}
				reply(w, emptyFC)
			})
			wantKind(t, search(c), tt.want)
		})
	}
	if foreignHits.Load() != 0 {
		t.Fatalf("another origin received %d requests", foreignHits.Load())
	}
}

func TestResponseIntegrity(t *testing.T) {
	tests := []struct {
		name, contentType, body string
	}{
		{"html", "text/html", emptyFC},
		{"no content type", "", emptyFC},
		{"invalid utf-8", "application/json", "{\"type\":\"\xff\"}"},
		{"duplicate key", "application/json", `{"type":"FeatureCollection","type":"x","features":[]}`},
		{"case variant", "application/json", `{"type":"FeatureCollection","features":[],"NumberMatched":3}`},
		{"unpaired surrogate", "application/json", `{"type":"\ud800","features":[]}`},
		{"trailing data", "application/json", emptyFC + "{}"},
		{"too deep", "application/json", `{"type":"FeatureCollection","features":[],"x":` + strings.Repeat("[", 20) + strings.Repeat("]", 20) + `}`},
		{"over the size cap", "application/json", `"` + strings.Repeat("a", maxResponseBytes) + `"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header()["Content-Type"] = []string{tt.contentType}
				w.Header().Set("Content-Crs", crsHeader)
				_, _ = io.WriteString(w, tt.body)
			})
			wantKind(t, search(c), "upstream")
		})
	}
}

func TestRequestHeaders(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "idee-cli/0.1 (+https://github.com/AbrahamCete/idee-cli)" {
			t.Errorf("User-Agent = %q", got)
		}
		reply(w, emptyFC)
	})
	if err := search(c); err != nil {
		t.Fatal(err)
	}
}

func TestValidateLoopbackBaseURL(t *testing.T) {
	good := map[string]string{
		"http://localhost:8080":    "http://localhost:8080",
		"http://LOCALHOST:8080/":   "http://localhost:8080",
		"HTTP://127.0.0.1:1":       "http://127.0.0.1:1",
		"http://[::1]:9":           "http://[::1]:9",
		"http://[::ffff:7f00:1]:9": "http://127.0.0.1:9",
	}
	for in, want := range good {
		if got, err := ValidateLoopbackBaseURL(FeaturesEnv, in); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "  \t", "http://example.com", "http://localhost.evil.com", "http://127.0.0.1.nip.io", "ftp://localhost",
		"http://user@localhost", "http://localhost?x=1", "http://localhost#f", "http://localhost/path", "http://localhost:",
		"http://localhost:0", "http://localhost:70000", "http://0.0.0.0", "http://10.0.0.1", "http://loc\u202ealhost", "localhost:80",
	} {
		_, err := ValidateLoopbackBaseURL(FeaturesEnv, in)
		if err == nil || !strings.Contains(err.Error(), FeaturesEnv) {
			t.Errorf("%q: error = %v", in, err)
		}
	}
}

func TestLoopbackIgnoresProxyAndDialsOnlyLoopback(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxyHits.Add(1) }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reply(w, emptyFC) }))
	defer srv.Close()
	mixed := strings.Replace(srv.URL, "127.0.0.1", "LocalHost", 1)
	c := NewClient(WithFeaturesBaseURL(mixed))
	res, err := c.Search(context.Background(), stationQuery())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Source.Loopback || proxyHits.Load() != 0 {
		t.Fatalf("loopback = %v, proxy hits = %d", res.Source.Loopback, proxyHits.Load())
	}
	if _, err := makeLoopbackDialContext(nil)(context.Background(), "tcp", "192.0.2.1:80"); err == nil {
		t.Fatal("the loopback dialer accepted a public address")
	}
}

func TestDeadlineAndCancellation(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Search(ctx, stationQuery()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want deadline exceeded", err)
	}
	canceled, cancel2 := context.WithCancel(context.Background())
	cancel2()
	if _, err := c.Search(canceled, stationQuery()); !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want canceled", err)
	}
}
