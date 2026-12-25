package idee

import (
	"context"
	"math"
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

func TestLiveElevation(t *testing.T) {
	c, ctx := liveClient(t)
	res, err := c.Elevation(ctx, []Point{sol, {36, -3}, {28.2723, -16.6424}})
	if err != nil {
		t.Fatal(err)
	}
	if v := res.Points[0].ElevationM; v == nil || math.Abs(*v-648.11) > 2 {
		t.Fatalf("Puerta del Sol = %+v", res.Points[0])
	}
	if res.Points[1].ElevationM != nil || res.NoDataCount != 1 {
		t.Fatalf("Alboran Sea = %+v", res.Points[1])
	}
	if v := res.Points[2].ElevationM; v == nil || *v < 3500 {
		t.Fatalf("Teide = %+v", res.Points[2])
	}
}

func TestLiveElevationNoData(t *testing.T) {
	c, ctx := liveClient(t)
	_, err := c.Elevation(ctx, []Point{{36, -3}})
	wantKind(t, err, "not_found")
}

func TestLiveProfile(t *testing.T) {
	c, ctx := liveClient(t)
	res, err := c.Profile(ctx, []Point{sol, {40.42, -3.70}, {40.43, -3.70}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if res.SampleCount != 17 || res.NoDataCount != 0 || math.Abs(res.LengthM-1590.2) > 1 || res.AscentM == nil {
		t.Fatalf("profile = %+v", res)
	}
}

// IDEE needs 40 s or more for this line, so the test has its own deadline.
func TestLiveLongDiagonalProfile(t *testing.T) {
	c, _ := liveClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := c.Profile(ctx, []Point{{37.3891, -5.9845}, {39.4699, -0.3763}}, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if res.SampleCount != 109 || math.Abs(res.LengthM-541000) > 3000 {
		t.Fatalf("samples = %d, length = %.1f", res.SampleCount, res.LengthM)
	}
}

func TestLiveCoastalSeaIsZeroWithANote(t *testing.T) {
	c, ctx := liveClient(t)
	res, err := c.Elevation(ctx, []Point{{36.65, -4.40}})
	if err != nil {
		t.Fatal(err)
	}
	if v := res.Points[0].ElevationM; v == nil || *v != 0 || !hasNote(res.Notes, seaLevelNote) {
		t.Fatalf("off Malaga = %+v", res)
	}
}

func TestLiveTransform(t *testing.T) {
	c, ctx := liveClient(t)
	req, err := NewTransformRequest("-3.7038", "40.4168", 4258, 25830)
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Transform(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(res.Output.X-440290.458) > 0.01 || math.Abs(res.Output.Y-4474257.382) > 0.01 {
		t.Fatalf("output = %+v", res.Output)
	}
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
	for _, e := range append(res.Collections, res.Processes...) {
		if !e.Available {
			t.Errorf("%s is no longer offered", e.ID)
		}
	}
}
