package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func pointFeature(id, name string, lon, lat float64) string {
	n, _ := json.Marshal(name)
	return fmt.Sprintf(`{"type":"Feature","id":%q,"properties":{"nombre":%s},"geometry":{"type":"Point","coordinates":[%v,%v,0.0]}}`, id, n, lon, lat)
}

func collectionJSON(matched int, features ...string) string {
	return fmt.Sprintf(`{"type":"FeatureCollection","features":[%s],"numberMatched":%d,"numberReturned":%d,"links":[]}`,
		strings.Join(features, ","), matched, len(features))
}

// featureServer pages through a fixed list the way IDEE does.
func featureServer(t *testing.T, features []string, queries *[]url.Values) *Client {
	t.Helper()
	return testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if queries != nil {
			*queries = append(*queries, q)
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		start := min(offset, len(features))
		end := min(start+limit, len(features))
		reply(w, collectionJSON(len(features), features[start:end]...))
	})
}

func one(t *testing.T, kind, feature string) (Feature, error) {
	t.Helper()
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) { reply(w, collectionJSON(1, feature)) })
	q := SearchQuery{Kind: kind, Limit: 1}
	if kind == KindMarkerposts || kind == KindRoads {
		q.BBox = &BBox{-3.75, 40.40, -3.70, 40.45}
	}
	res, err := c.Search(context.Background(), q)
	if err != nil {
		return Feature{}, err
	}
	return res.Features[0], nil
}

func TestSearchRequestAndPaging(t *testing.T) {
	var all []string
	for i := 0; i < 7; i++ {
		all = append(all, pointFeature(fmt.Sprintf("P%d", i), "x", -3.7, 40.4))
	}
	var queries []url.Values
	c := featureServer(t, all, &queries)
	res, err := c.Search(context.Background(), SearchQuery{Kind: KindStations, BBox: &BBox{-3.71, 40.4, -3.68, 40.43}, Code: "60000", Limit: 3, Offset: 3})
	if err != nil {
		t.Fatal(err)
	}
	q := queries[0]
	if len(queries) != 1 || q.Get("bbox") != "-3.71,40.4,-3.68,40.43" || q.Get("filter") != "stationcode = '60000'" ||
		q.Get("filter-lang") != "cql-text" || q.Get("limit") != "3" || q.Get("offset") != "3" || q.Get("f") != "json" {
		t.Fatalf("queries = %v", queries)
	}
	if *res.NumberMatched != 7 || res.NumberReturned != 3 || !res.Truncated || *res.NextOffset != 6 || res.Features[0].ID != "P3" {
		t.Fatalf("result = %+v", res)
	}
	last, err := c.Search(context.Background(), SearchQuery{Kind: KindStations, Limit: 3, Offset: 6})
	if err != nil || last.Truncated || last.NextOffset != nil || last.NumberReturned != 1 {
		t.Fatalf("last page = %+v, %v", last, err)
	}
	beyond, err := c.Search(context.Background(), SearchQuery{Kind: KindStations, Limit: 3, Offset: 50})
	if err != nil || beyond.Truncated || beyond.NumberReturned != 0 || beyond.Features == nil {
		t.Fatalf("beyond the end = %+v, %v", beyond, err)
	}
}

func TestSearchWithoutDeclaredTotal(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		reply(w, `{"type":"FeatureCollection","features":[`+pointFeature("A", "a", -3.7, 40.4)+`]}`)
	})
	res, err := c.Search(context.Background(), SearchQuery{Kind: KindPorts, Limit: 1})
	if err != nil || res.NumberMatched != nil || !res.Truncated || len(res.Notes) == 0 {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if raw, _ := json.Marshal(res); strings.Contains(string(raw), `"number_matched"`) {
		t.Fatalf("an undeclared total was serialized: %s", raw)
	}
}

func TestRadiusSearchRanksAndFiltersExactly(t *testing.T) {
	near := destination(sol, 1, 100, earthMeanRadius)
	nearer := destination(sol, 2, 99.999, earthMeanRadius)
	edge := destination(sol, 3, 499.99, earthMeanRadius)
	corner := destination(sol, radians(45), 501, earthMeanRadius) // inside the bbox, outside the circle
	features := []string{
		pointFeature("CORNER", "c", corner.Lon, corner.Lat), pointFeature("EDGE", "e", edge.Lon, edge.Lat),
		pointFeature("NEAR", "n", near.Lon, near.Lat), pointFeature("NEARER", "n", nearer.Lon, nearer.Lat),
		`{"type":"Feature","id":"NOGEOM","properties":{"nombre":"g"},"geometry":null}`,
	}
	c := featureServer(t, features, nil)
	q := SearchQuery{Kind: KindStations, Center: &sol, RadiusM: 500, Limit: 2}
	res, err := c.Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if *res.NumberMatched != 3 || *res.Upstream.NumberMatched != 5 || !res.Truncated || res.Features[0].ID != "NEARER" || res.Features[1].ID != "NEAR" {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "1 features without usable geometry") {
		t.Fatalf("notes = %v", res.Notes)
	}
	q.Offset = *res.NextOffset
	rest, err := c.Search(context.Background(), q)
	if err != nil || rest.NumberReturned != 1 || rest.Features[0].ID != "EDGE" || rest.Truncated {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
}

func TestNameSearchIsAccentInsensitiveAndExact(t *testing.T) {
	features := []string{
		pointFeature("1", "Estación de MÁLAGA", -4.4, 36.7), pointFeature("2", "Estación de Malagón", -3.8, 39.1),
		pointFeature("3", "Estación de Milegu", -3.8, 39.1), `{"type":"Feature","id":"4","properties":{"nombre":null},"geometry":null}`,
	}
	var queries []url.Values
	res, err := featureServer(t, features, &queries).Search(context.Background(), SearchQuery{Kind: KindStations, Name: ptr("  málaga "), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := queries[0].Get("filter"); got != "nombre ILIKE '%m_l_g_%'" {
		t.Fatalf("filter = %s", got)
	}
	if *res.NumberMatched != 1 || res.Features[0].ID != "1" || *res.Upstream.NumberMatched != 4 {
		t.Fatalf("result = %+v", res)
	}
}

func TestNamePatternCannotInjectCQL(t *testing.T) {
	for _, name := range []string{"x' OR 1=1 --", "l'Hospitalet", `a%_\b`, "ñandú (norte)", "日本 ab"} {
		folded, err := normalizeName(name)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		p := namePattern(folded)
		if inner := p[1 : len(p)-1]; strings.ContainsAny(inner, `'"%\()=-`) {
			t.Errorf("%q: pattern %q leaks syntax", name, p)
		}
	}
}

func TestLargeResultsAreRefusedNotMisranked(t *testing.T) {
	var hits atomic.Int32
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		reply(w, `{"type":"FeatureCollection","features":[],"numberMatched":0,"numberReturned":0}`)
	})
	if _, err := c.Search(context.Background(), SearchQuery{Kind: KindWetlands, Center: &sol, RadiusM: 1000, Limit: 1}); err != nil {
		t.Fatal(err)
	}
	big := make([]string, 400)
	for i := range big {
		big[i] = pointFeature(fmt.Sprint(i), "laguna", -3.7, 40.4)
	}
	_, err := featureServer(t, big, nil).Search(context.Background(), SearchQuery{Kind: KindWetlands, Name: ptr("laguna"), Limit: 1})
	wantKind(t, err, "validation")
	if !strings.Contains(err.Error(), "400") {
		t.Fatalf("error = %v", err)
	}
	// 60 candidates need three pages of 20 and are all ranked.
	res, err := featureServer(t, big[:60], nil).Search(context.Background(), SearchQuery{Kind: KindWetlands, Name: ptr("laguna"), Limit: 1})
	if err != nil || *res.NumberMatched != 60 || res.Upstream.Requests < 3 {
		t.Fatalf("result = %+v, %v", res, err)
	}
}

func TestPaginationInconsistencies(t *testing.T) {
	pageOf := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = pointFeature(fmt.Sprintf("%s%d", prefix, i), "laguna", -3.7, 40.4)
		}
		return out
	}
	for name, second := range map[string]string{
		"repeated ids":  collectionJSON(40, pageOf("A", 20)...),
		"changed total": collectionJSON(41, pageOf("B", 20)...),
		"short page":    collectionJSON(40, pageOf("B", 3)...),
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("offset") == "0" {
					reply(w, collectionJSON(40, pageOf("A", 20)...))
					return
				}
				reply(w, second)
			})
			_, err := c.Search(context.Background(), SearchQuery{Kind: KindWetlands, Limit: 40})
			wantKind(t, err, "upstream")
		})
	}
}

func TestContentCRSIsRequired(t *testing.T) {
	for name, tt := range map[string]struct {
		values []string
		want   string
	}{
		"crs84":     {[]string{crsHeader}, "none"},
		"missing":   {nil, "upstream"},
		"utm":       {[]string{"<http://www.opengis.net/def/crs/EPSG/0/25830>"}, "upstream"},
		"epsg 4326": {[]string{"<http://www.opengis.net/def/crs/EPSG/0/4326>"}, "upstream"},
		"repeated":  {[]string{crsHeader, crsHeader}, "upstream"},
		"no angles": {[]string{crs84}, "upstream"},
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				for _, v := range tt.values {
					w.Header().Add("Content-Crs", v)
				}
				_, _ = io.WriteString(w, emptyFC)
			})
			_, err := c.Search(context.Background(), stationQuery())
			wantKind(t, err, tt.want)
		})
	}
}

func TestCollectionShapeIsChecked(t *testing.T) {
	f := pointFeature("A", "a", -3.7, 40.4)
	for name, body := range map[string]string{
		"not a collection":     `{"type":"Feature","features":[]}`,
		"no features":          `{"type":"FeatureCollection"}`,
		"null features":        `{"type":"FeatureCollection","features":null}`,
		"returned mismatch":    `{"type":"FeatureCollection","features":[` + f + `],"numberMatched":1,"numberReturned":2}`,
		"matched below rows":   `{"type":"FeatureCollection","features":[` + f + `],"numberMatched":0,"numberReturned":1}`,
		"negative matched":     `{"type":"FeatureCollection","features":[],"numberMatched":-1}`,
		"text matched":         `{"type":"FeatureCollection","features":[],"numberMatched":"0"}`,
		"crs member":           `{"type":"FeatureCollection","crs":{"type":"name"},"features":[]}`,
		"missing id":           `{"type":"FeatureCollection","features":[{"type":"Feature","properties":{},"geometry":null}]}`,
		"numeric id":           `{"type":"FeatureCollection","features":[{"type":"Feature","id":3,"properties":{},"geometry":null}]}`,
		"null coordinate":      `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{},"geometry":{"type":"Point","coordinates":[null,null]}}]}`,
		"wrong property type":  `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{"nombre":5},"geometry":null}]}`,
		"wrong platforms type": `{"type":"FeatureCollection","features":[{"type":"Feature","id":"A","properties":{"n_andenes":"2"},"geometry":null}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) { reply(w, body) })
			_, err := c.Search(context.Background(), stationQuery())
			wantKind(t, err, "upstream")
		})
	}
}

func TestGeometryHonesty(t *testing.T) {
	for name, tt := range map[string]struct{ geometry, status string }{
		"null geometry":     {`null`, GeometryMissing},
		"null coordinates":  {`{"type":"Point","coordinates":null}`, GeometryMissing},
		"null island":       {`{"type":"Point","coordinates":[0,0]}`, GeometryOutOfBounds},
		"swapped axes":      {`{"type":"Point","coordinates":[40.4,-3.7]}`, GeometryOutOfBounds},
		"valid coordinates": {`{"type":"Point","coordinates":[-3.7,40.4,-2.35e-05]}`, GeometryOK},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := one(t, KindPorts, `{"type":"Feature","id":"A","properties":{},"geometry":`+tt.geometry+`}`)
			if err != nil {
				t.Fatal(err)
			}
			if f.GeometryStatus != tt.status || (f.Lat != nil) != (tt.status == GeometryOK) || f.GeometryZM != nil {
				t.Fatalf("feature = %+v", f)
			}
		})
	}
}

func TestNormalizedAttributes(t *testing.T) {
	feature := func(props, geometry string) string {
		return `{"type":"Feature","id":"A","properties":{` + props + `},"geometry":` + geometry + `}`
	}
	pt := `{"type":"Point","coordinates":[-3.7,40.4,593.25]}`
	tests := []struct{ name, kind, props, want string }{
		{"station", KindStations, `"stationcode":"60000","n_andenes":0,"use":"mixed","formofnode":"http://x/railwayStop","nombre":" "`,
			`"station_code":"60000","platforms":0,"use":"mixed","node_type":"railwayStop"`},
		{"road post", KindMarkerposts, `"numero":0,"localid_vial":"VIAL_LI6","localid_tramo":"VIAL_TR1","sentidopk":"https://x/inDirection"`,
			`"km":0,"network":"road","route_id":"VIAL_LI6","link_id":"VIAL_TR1","direction":"inDirection"`},
		{"rail post", KindMarkerposts, `"numero":505,"localid_vial":"FFCC_LI1"`, `"km":505,"network":"rail","route_id":"FFCC_LI1"`},
		{"unknown network", KindMarkerposts, `"numero":null,"localid_vial":"OTHER_1"`, `"route_id":"OTHER_1"`},
		{"aerodrome", KindAerodromes, `"cod_iata":"MAD","cod_icao":"LEMD","altitude":6090.21,"altitude_uom":"Metros"`,
			`"iata":"MAD","icao":"LEMD","altitude_as_published":6090.21,"altitude_unit_as_published":"Metros"`},
		{"dam sentinel", KindDams, `"z_coron":-999.0,"long_coron":null,"materiald":"Tierra","condicion":"http://x/functional","id_demarcd":"Duero"`,
			`"river_basin_district":"Duero","material":"Tierra","status":"functional"`},
		{"dam", KindDams, `"z_coron":732.0`, `"crest_elevation_m":732`},
		{"wetland", KindWetlands, `"tipo":"Marisma","marea":false,"area":271646.0`, `"type":"Marisma","tidal":false,"area_m2":271646`},
		{"road", KindRoads, `"surfacecategory":"paved","fictitious":"true","numberoflanes":2`, `"surface":"paved","lanes":2,"fictitious":true`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, err := one(t, tt.kind, feature(tt.props, pt))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(f)
			want := `{"id":"A","lat":40.4,"lon":-3.7,"geometry_z_m":593.25,"geometry_type":"Point","geometry_status":"ok",` + tt.want + `}`
			if string(raw) != want {
				t.Fatalf("got  %s\nwant %s", raw, want)
			}
		})
	}
}

func TestValidateSearch(t *testing.T) {
	small := &BBox{-3.71, 40.40, -3.68, 40.43}
	good := []SearchQuery{
		{Kind: KindStations, Limit: 200}, {Kind: KindMarkerposts, Limit: 1, Km: ptr(0)}, {Kind: KindMarkerposts, Limit: 1, RouteID: "FFCC_LI11000000002"},
		{Kind: KindMarkerposts, Limit: 1, BBox: &BBox{-4, 39, -2, 41}, Network: NetworkRoad}, {Kind: KindRoads, Limit: 1, BBox: small},
		{Kind: KindRoads, Limit: 1, Center: &sol, RadiusM: 2000}, {Kind: KindAerodromes, Limit: 1, IATA: "mad", ICAO: "LEMD"},
		{Kind: KindRoads, Limit: 1, BBox: &BBox{-3.8, 40.3, -3.7, 40.4}},
	}
	for _, q := range good {
		if err := ValidateSearch(q); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	bad := map[string]SearchQuery{
		"address is never exposed": {Kind: "address", Limit: 1},
		"no kind":                  {Limit: 1},
		"limit zero":               {Kind: KindStations},
		"limit high":               {Kind: KindStations, Limit: 201},
		"negative offset":          {Kind: KindStations, Limit: 1, Offset: -1},
		"unbounded roads":          {Kind: KindRoads, Limit: 1},
		"unbounded posts":          {Kind: KindMarkerposts, Limit: 1},
		"network alone":            {Kind: KindMarkerposts, Limit: 1, Network: NetworkRoad},
		"wide road bbox":           {Kind: KindRoads, Limit: 1, BBox: &BBox{-3.9, 40.3, -3.7, 40.35}},
		"wide post bbox":           {Kind: KindMarkerposts, Limit: 1, BBox: &BBox{-6, 39, -3, 40}},
		"wide road radius":         {Kind: KindRoads, Limit: 1, Center: &sol, RadiusM: 2001},
		"bbox and radius":          {Kind: KindStations, Limit: 1, BBox: small, Center: &sol, RadiusM: 5},
		"radius without centre":    {Kind: KindStations, Limit: 1, RadiusM: 5},
		"centre without radius":    {Kind: KindStations, Limit: 1, Center: &sol},
		"blank name":               {Kind: KindStations, Limit: 1, Name: ptr("  ")},
		"invisible name":           {Kind: KindStations, Limit: 1, Name: ptr("\u200b\u2060")},
		"bidi name":                {Kind: KindStations, Limit: 1, Name: ptr("sol\u202e")},
		"symbols only":             {Kind: KindStations, Limit: 1, Name: ptr("%%")},
		"name on posts":            {Kind: KindMarkerposts, Limit: 1, BBox: small, Name: ptr("sol")},
		"code injection":           {Kind: KindStations, Limit: 1, Code: "1' OR '1'='1"},
		"route injection":          {Kind: KindMarkerposts, Limit: 1, RouteID: "X%"},
		"code on ports":            {Kind: KindPorts, Limit: 1, Code: "1"},
		"iata on stations":         {Kind: KindStations, Limit: 1, IATA: "MAD"},
		"km on stations":           {Kind: KindStations, Limit: 1, Km: ptr(1)},
		"negative km":              {Kind: KindMarkerposts, Limit: 1, Km: ptr(-1)},
		"unknown network":          {Kind: KindMarkerposts, Limit: 1, Km: ptr(1), Network: "sea"},
	}
	for name, q := range bad {
		t.Run(name, func(t *testing.T) { wantKind(t, ValidateSearch(q), "validation") })
	}
}

func TestCatalogChecksAvailability(t *testing.T) {
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/collections":
			reply(w, `{"collections":[{"id":"portnode","title":"Puertos"},{"id":"address","title":"Direcciones"}]}`)
		case "/processes":
			reply(w, `{"processes":[{"id":"getElevation","title":"Altitud"}]}`)
		}
	})
	res, err := c.Catalog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Collections) != 7 || len(res.Processes) != 3 || len(res.Excluded) != 3 {
		t.Fatalf("catalog = %+v", res)
	}
	for _, e := range append(res.Collections, res.Processes...) {
		if e.ID == "address" {
			t.Error("address is exposed")
		}
		if e.Available != (e.ID == "portnode" || e.ID == "getElevation") {
			t.Errorf("%s available = %v", e.ID, e.Available)
		}
	}
}
