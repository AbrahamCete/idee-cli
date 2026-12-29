package idee

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// liveClient skips unless IDEE_LIVE=1, because these tests query the real IDEE services.
// They run one at a time on purpose, to keep the load on a public service low.
func liveClient(t *testing.T) (*Client, context.Context) {
	t.Helper()
	if testing.Short() || os.Getenv("IDEE_LIVE") != "1" {
		t.Skip("set IDEE_LIVE=1 to run live tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	t.Cleanup(cancel)
	return NewClient(), ctx
}

func liveSearch(t *testing.T, q SearchQuery) *SearchResult {
	t.Helper()
	c, ctx := liveClient(t)
	start := time.Now()
	res, err := c.Search(ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: matched=%d returned=%d requests=%d in %s", q.Kind, *res.NumberMatched, res.NumberReturned, res.Upstream.Requests, time.Since(start).Round(time.Millisecond))
	return res
}

func TestLiveMadridStationsBBox(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindStations, BBox: &BBox{-3.71, 40.40, -3.68, 40.43}, Limit: 200})
	if *res.NumberMatched < 20 || res.Truncated {
		t.Fatalf("result = %+v", res)
	}
	found := false
	for _, f := range res.Features {
		found = found || (f.Name != nil && strings.Contains(*f.Name, "Atocha"))
	}
	if !found {
		t.Fatal("Atocha is missing")
	}
}

func TestLiveStationsRadius(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindStations, Center: &sol, RadiusM: 600, Limit: 3})
	if !strings.Contains(*res.Features[0].Name, "Sol") || *res.Features[0].DistanceM > 100 {
		t.Fatalf("nearest = %+v", res.Features[0])
	}
}

func TestLiveStationName(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindStations, Name: ptr("malaga"), Limit: 10})
	if *res.NumberMatched < 1 || *res.NumberMatched > *res.Upstream.NumberMatched {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveAlmendraDam(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindDams, Name: ptr("almendra"), Limit: 5})
	if res.NumberReturned != 1 || *res.Features[0].Name != "Presa de Almendra" || *res.Features[0].CrestElevationM != 732 {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveDamsRadius(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindDams, Center: &Point{41.27, -6.32}, RadiusM: 5000, Limit: 5})
	if *res.NumberMatched < 1 || res.Features[0].DistanceM == nil {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveMarkerposts(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindMarkerposts, Center: &sol, RadiusM: 20000, Network: NetworkRoad, Limit: 5})
	if res.NumberReturned != 5 || !res.Truncated || res.NextOffset == nil || *res.NextOffset != 5 {
		t.Fatalf("result = %+v", res)
	}
	for _, f := range res.Features {
		if f.Km == nil || *f.Network != NetworkRoad {
			t.Fatalf("post = %+v", f)
		}
	}
}

func TestLiveRoads(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindRoads, Center: &sol, RadiusM: 300, Limit: 5})
	if res.NumberReturned != 5 || res.Features[0].GeometryType == "" {
		t.Fatalf("result = %+v", res)
	}
}

func TestLivePorts(t *testing.T) {
	if res := liveSearch(t, SearchQuery{Kind: KindPorts, Limit: 200, Offset: 500}); *res.NumberMatched < 500 {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveAerodromeCodes(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindAerodromes, IATA: "MAD", Limit: 5})
	if res.NumberReturned != 1 || *res.Features[0].ICAO != "LEMD" {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveWetlandsRadius(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindWetlands, Center: &Point{37.0, -6.4}, RadiusM: 30000, Limit: 3})
	if *res.NumberMatched < 10 || *res.Features[0].DistanceM > 1000 {
		t.Fatalf("result = %+v", res)
	}
}

func TestLiveCatalog(t *testing.T) {
	c, ctx := liveClient(t)
	res, err := c.Catalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Collections {
		if !e.Available {
			t.Errorf("%s is no longer offered", e.ID)
		}
	}
}

// TestLiveNamesFromReview pins the searches that used to miss records published under an
// official, hyphenated, or co-official name.
func TestLiveNamesFromReview(t *testing.T) {
	for _, tt := range []struct {
		kind, name string
		want       []string
	}{
		{KindStations, "Barcelona Sants", []string{"Barcelona-Sants"}},
		{KindStations, "Sevilla Santa Justa", []string{"Sevilla-Santa Justa"}},
		{KindStations, "Madrid Atocha", []string{"Madrid-P. de Atocha Almudena Grandes", "Madrid-Atocha Cercanías"}},
		{KindStations, "Alicante", []string{"Alacant-Terminal"}},
		{KindStations, "Orense", []string{"Estación de Ourense"}},
		{KindDams, "Embalse de Almendra", []string{"Presa de Almendra"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res := liveSearch(t, SearchQuery{Kind: tt.kind, Name: &tt.name, Limit: 50})
			var names []string
			for _, f := range res.Features {
				names = append(names, *f.Name)
			}
			t.Logf("%q", names)
			for _, want := range tt.want {
				if !strings.Contains(strings.Join(names, "\n"), want) {
					t.Errorf("%q is missing", want)
				}
			}
		})
	}
}

func TestLiveStationCodePadding(t *testing.T) {
	for code, want := range map[string]string{"2000": "02000", "02000": "02000", "6001": "6001", "06001": "6001"} {
		res := liveSearch(t, SearchQuery{Kind: KindStations, Code: code, Limit: 5})
		if res.NumberReturned != 1 || *res.Features[0].StationCode != want {
			t.Errorf("%s: result = %+v", code, res)
			continue
		}
		t.Logf("%s -> %s %s", code, *res.Features[0].StationCode, *res.Features[0].Name)
	}
}

func TestLiveZeroMatchNote(t *testing.T) {
	res := liveSearch(t, SearchQuery{Kind: KindDams, Name: ptr("Embalse de Zzyzx"), Limit: 5})
	if *res.NumberMatched != 0 || len(res.Notes) != 1 {
		t.Fatalf("result = %+v", res)
	}
}
