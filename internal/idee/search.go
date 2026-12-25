package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AbrahamCete/idee-cli/internal/jsonx"
	"github.com/AbrahamCete/idee-cli/internal/safe"
)

const (
	DefaultLimit = 20
	MaxLimit     = 200
	MaxOffset    = 100000
	maxNameRunes = 100
	maxKm        = 10000

	// CRS84 is the only reference system this tool requests and accepts for features.
	crs84     = "http://www.opengis.net/def/crs/OGC/1.3/CRS84"
	crs84Name = "OGC:CRS84"

	NetworkRoad = "road"
	NetworkRail = "rail"
	prefixRoad  = "VIAL_"
	prefixRail  = "FFCC_"

	// zPlaceholder is the magnitude below which a height is IDEE's "not measured" filler.
	zPlaceholder = 0.001
)

// SearchQuery selects features. The zero value of each optional field means "not set".
type SearchQuery struct {
	Kind    string
	Name    *string
	Center  *Point
	RadiusM float64
	BBox    *BBox
	Code    string // station code
	IATA    string
	ICAO    string
	Km      *int
	Network string
	RouteID string
	Limit   int
	Offset  int
}

func isAlnum(s string, extra string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'A' || r > 'Z') && !strings.ContainsRune(extra, r) {
			return false
		}
	}
	return s != ""
}

func normalizeName(raw string) (string, error) {
	if safe.HasInvalidInput(raw) {
		return "", invalidf("name must not contain control, BiDi, or invisible characters")
	}
	name := strings.Join(strings.Fields(raw), " ")
	if safe.IsEffectivelyEmpty(name) {
		return "", invalidf("name must not be empty")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", invalidf("name must be at most %d characters", maxNameRunes)
	}
	folded := foldText(name)
	letters := 0
	for _, r := range folded {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			letters++
		}
	}
	if letters < 2 {
		return "", invalidf("name must contain at least two letters or digits")
	}
	return folded, nil
}

// ValidateSearch checks a query completely before any network I/O.
func ValidateSearch(q SearchQuery) error {
	_, _, err := prepareSearch(q)
	return err
}

type searchPlan struct {
	col        *collection
	bbox       *BBox
	filter     string
	foldedName string
	center     *Point
}

// exhaustive reports whether every candidate must be fetched before filtering or ranking.
func (p searchPlan) exhaustive() bool { return p.center != nil || p.foldedName != "" }

func prepareSearch(q SearchQuery) (SearchQuery, searchPlan, error) {
	var plan searchPlan
	fail := func(format string, args ...any) (SearchQuery, searchPlan, error) {
		return q, plan, invalidf(format, args...)
	}
	col, err := findCollection(q.Kind)
	if err != nil {
		return q, plan, err
	}
	plan.col = col
	if q.Limit < 1 || q.Limit > MaxLimit {
		return fail("limit must be between 1 and %d", MaxLimit)
	}
	if q.Offset < 0 || q.Offset > MaxOffset {
		return fail("offset must be between 0 and %d", MaxOffset)
	}
	if q.Center != nil && q.BBox != nil {
		return fail("use either a bbox or a point with a radius, not both")
	}
	if (q.Center != nil) != (q.RadiusM != 0) {
		return fail("a radius search needs latitude, longitude, and radius together")
	}
	if q.Center != nil {
		if !inSpain(q.Center.Lon, q.Center.Lat) {
			return fail("coordinates are outside Spain")
		}
		if !(q.RadiusM >= 1 && q.RadiusM <= col.maxRadius) {
			return fail("radius for %s must be between 1 and %.0f metres", col.kind, col.maxRadius)
		}
		b := radiusBBox(*q.Center, q.RadiusM)
		plan.bbox, plan.center = &b, q.Center
	}
	if q.BBox != nil {
		b := *q.BBox
		if !(b.MinLon < b.MaxLon && b.MinLat < b.MaxLat) || !inSpain(b.MinLon, b.MinLat) || !inSpain(b.MaxLon, b.MaxLat) {
			return fail("bbox is invalid or outside Spain")
		}
		if col.maxSpan > 0 && (b.MaxLon-b.MinLon > col.maxSpan+1e-9 || b.MaxLat-b.MinLat > col.maxSpan+1e-9) {
			return fail("bbox for %s must span at most %g degrees per side", col.kind, col.maxSpan)
		}
		plan.bbox = &b
	}

	var filters []string
	if q.Name != nil {
		if !col.hasName {
			return fail("%s have no name in IDEE; use a bbox or a radius", col.kind)
		}
		if plan.foldedName, err = normalizeName(*q.Name); err != nil {
			return q, plan, err
		}
		filters = append(filters, "nombre ILIKE '"+namePattern(plan.foldedName)+"'")
	}
	for _, f := range []struct{ value, name, kind, field, extra string }{
		{q.Code, "station code", KindStations, "stationcode", ""},
		{q.IATA, "IATA code", KindAerodromes, "cod_iata", ""},
		{q.ICAO, "ICAO code", KindAerodromes, "cod_icao", ""},
		{q.RouteID, "route id", KindMarkerposts, "localid_vial", "_"},
	} {
		if f.value == "" {
			continue
		}
		if col.kind != f.kind {
			return fail("%s only applies to %s", f.name, f.kind)
		}
		v := strings.ToUpper(f.value)
		if len(v) > 40 || !isAlnum(v, f.extra) {
			return fail("%s has an invalid format", f.name)
		}
		filters = append(filters, f.field+" = '"+v+"'")
	}
	if q.Km != nil {
		if col.kind != KindMarkerposts {
			return fail("kilometre only applies to %s", KindMarkerposts)
		}
		if *q.Km < 0 || *q.Km > maxKm {
			return fail("kilometre must be between 0 and %d", maxKm)
		}
		filters = append(filters, "numero = "+strconv.Itoa(*q.Km))
	}
	if q.Network != "" {
		if col.kind != KindMarkerposts {
			return fail("network only applies to %s", KindMarkerposts)
		}
		prefix := map[string]string{NetworkRoad: prefixRoad, NetworkRail: prefixRail}[q.Network]
		if prefix == "" {
			return fail("network must be %s or %s", NetworkRoad, NetworkRail)
		}
		filters = append(filters, "localid_vial ILIKE '"+prefix+"%'")
	}
	if col.needsArea && plan.bbox == nil && (col.kind != KindMarkerposts || (q.Km == nil && q.RouteID == "")) {
		return fail("%s is a very large collection: it %s", col.kind, col.scope)
	}
	plan.filter = strings.Join(filters, " AND ")
	return q, plan, nil
}

type rawFeature struct {
	Type       string                     `json:"type"`
	ID         json.RawMessage            `json:"id"`
	Geometry   json.RawMessage            `json:"geometry"`
	Properties map[string]json.RawMessage `json:"properties"`
}

var featureReservedKeys = []string{
	"type", "features", "id", "geometry", "coordinates", "properties", "numberMatched", "numberReturned", "links", "crs", "nombre",
}

type fetchedFeature struct {
	Feature
	geom *geometry
}

type page struct {
	matched  *int
	features []fetchedFeature
}

// checkContentCRS requires exactly one Content-Crs header naming CRS84.
func checkContentCRS(values []string) error {
	if len(values) != 1 {
		return &UpstreamError{Message: "IDEE sent a missing or repeated Content-Crs header, so coordinates cannot be trusted"}
	}
	if strings.TrimSpace(values[0]) != "<"+crs84+">" {
		return &UpstreamError{Message: "IDEE returned coordinates in an unexpected Content-Crs"}
	}
	return nil
}

func (c *Client) fetchPage(ctx context.Context, plan searchPlan, offset, limit int) (*page, error) {
	name := plan.col.id + " items"
	query := url.Values{"f": {"json"}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	if plan.bbox != nil {
		query.Set("bbox", plan.bbox.query())
	}
	if plan.filter != "" {
		query.Set("filter", plan.filter)
		query.Set("filter-lang", "cql-text")
	}
	res, err := c.get(ctx, &c.features, "/collections/"+plan.col.id+"/items", query, name)
	if err != nil {
		return nil, err
	}
	if err := checkContentCRS(res.header.Values("Content-Crs")); err != nil {
		return nil, err
	}
	if err := jsonx.Validate(ctx, res.body, jsonx.Options{
		MaxDepth: 16, MaxTokens: 8 << 20, MaxTotalMembers: 8 << 20, ReservedKeys: featureReservedKeys,
		// Excess features are refused during the scan, before any of them is decoded.
		MaxArrayItems: map[string]int{"features": limit},
	}); err != nil {
		return nil, safetyError(err, name)
	}
	bad := func(msg string) (*page, error) {
		return nil, &UpstreamError{Message: fmt.Sprintf("IDEE returned an inconsistent response for %s: %s", name, msg)}
	}
	var body struct {
		Type     string          `json:"type"`
		CRS      json.RawMessage `json:"crs"`
		Features *[]rawFeature   `json:"features"`
		Matched  json.RawMessage `json:"numberMatched"`
		Returned json.RawMessage `json:"numberReturned"`
	}
	if err := json.Unmarshal(res.body, &body); err != nil {
		return bad("unexpected JSON shape")
	}
	if body.Type != "FeatureCollection" || body.Features == nil {
		return bad("not a FeatureCollection")
	}
	if body.CRS != nil {
		return bad("the body overrides the coordinate reference system")
	}
	count := func(raw json.RawMessage) (*int, bool) {
		if raw == nil || jsonx.IsNull(raw) {
			return nil, true
		}
		n, err := jsonx.ParseExactJSONInt64(raw)
		if err != nil || n < 0 || n > math.MaxInt32 {
			return nil, false
		}
		v := int(n)
		return &v, true
	}
	matched, ok1 := count(body.Matched)
	returned, ok2 := count(body.Returned)
	n := len(*body.Features)
	if !ok1 || !ok2 {
		return bad("invalid counts")
	}
	if returned != nil && *returned != n {
		return bad("numberReturned does not match the features sent")
	}
	if matched != nil {
		if want := min(limit, max(0, *matched-offset)); n != want {
			return bad("numberMatched does not match the features sent")
		}
	}
	out := &page{matched: matched, features: make([]fetchedFeature, 0, n)}
	for _, rf := range *body.Features {
		f, err := normalizeFeature(plan.col, rf)
		if err != nil {
			return bad(err.Error())
		}
		out.features = append(out.features, f)
	}
	return out, nil
}

func normalizeFeature(col *collection, rf rawFeature) (fetchedFeature, error) {
	var out fetchedFeature
	var id string
	if rf.Type != "Feature" || rf.ID == nil || json.Unmarshal(rf.ID, &id) != nil || strings.TrimSpace(id) == "" {
		return out, fmt.Errorf("feature without a valid type or id")
	}
	out.ID = id
	var perr error
	p := props{m: rf.Properties, err: &perr}
	if col.hasName {
		out.Name = p.str("nombre")
	}
	out.RecordedAt = p.str("fecha_alta")
	col.fill(p, &out.Feature)
	if perr != nil {
		return out, perr
	}
	out.GeometryStatus = GeometryMissing
	if rf.Geometry == nil || jsonx.IsNull(rf.Geometry) {
		return out, nil
	}
	var g struct {
		Type        string          `json:"type"`
		Coordinates json.RawMessage `json:"coordinates"`
	}
	if err := json.Unmarshal(rf.Geometry, &g); err != nil {
		return out, errGeometry
	}
	if g.Coordinates == nil || jsonx.IsNull(g.Coordinates) || emptyCoordinates(g.Coordinates) {
		return out, nil
	}
	geom, err := parseGeometry(g.Type, g.Coordinates)
	if err != nil {
		return out, err
	}
	out.GeometryType = geom.kind
	if !geom.inSpain() {
		out.GeometryStatus = GeometryOutOfBounds
		return out, nil
	}
	out.GeometryStatus, out.geom = GeometryOK, geom
	if geom.kind != "Point" {
		out.GeometryBBox = geom.bbox()
		return out, nil
	}
	pos := geom.parts[0][0]
	out.Lat, out.Lon = &pos.lat, &pos.lon
	if geom.hasZ && math.Abs(pos.z) >= zPlaceholder && pos.z > minElevation && pos.z < maxElevation {
		out.GeometryZM = &pos.z
	}
	return out, nil
}

// fetchRange reads count rows from offset, checking that pages describe one result set.
// maxTotal > 0 refuses result sets above that size instead of ranking a partial one.
func (c *Client) fetchRange(ctx context.Context, plan searchPlan, offset, count, maxTotal int) ([]fetchedFeature, UpstreamCounts, error) {
	var (
		all    []fetchedFeature
		counts UpstreamCounts
	)
	seen := map[string]struct{}{}
	for len(all) < count {
		size := min(plan.col.pageSize, count-len(all))
		pg, err := c.fetchPage(ctx, plan, offset+len(all), size)
		if err != nil {
			return nil, counts, err
		}
		counts.Requests++
		if counts.Requests > 1 && (pg.matched == nil) != (counts.NumberMatched == nil) ||
			counts.Requests > 1 && pg.matched != nil && *pg.matched != *counts.NumberMatched {
			return nil, counts, &UpstreamError{Message: "IDEE changed the result set during pagination; try again"}
		}
		counts.NumberMatched = pg.matched
		if maxTotal > 0 && pg.matched != nil && *pg.matched > maxTotal {
			return nil, counts, invalidf("the query matches %d %s, above the limit of %d that can be ranked or matched by name; use a smaller radius or bbox, or a more specific name",
				*pg.matched, plan.col.kind, maxTotal)
		}
		for _, f := range pg.features {
			if _, dup := seen[f.ID]; dup {
				return nil, counts, &UpstreamError{Message: "IDEE repeated a feature during pagination; try again"}
			}
			seen[f.ID] = struct{}{}
			all = append(all, f)
		}
		counts.NumberReturned = len(all)
		if len(pg.features) < size {
			return all, counts, nil
		}
	}
	return all, counts, nil
}

// Search returns one page of features. Radius results are ranked by distance; other
// results keep the upstream order.
func (c *Client) Search(ctx context.Context, q SearchQuery) (*SearchResult, error) {
	q, plan, err := prepareSearch(q)
	if err != nil {
		return nil, err
	}
	out := &SearchResult{
		Source: c.features.source(plan.col.title), Kind: plan.col.kind, Collection: plan.col.id, CRS: crs84Name,
		Offset: q.Offset, Features: []Feature{},
	}
	if plan.bbox != nil {
		out.BBox = plan.bbox.slice()
	}
	var rows []fetchedFeature
	if !plan.exhaustive() {
		if rows, out.Upstream, err = c.fetchRange(ctx, plan, q.Offset, q.Limit, 0); err != nil {
			return nil, err
		}
		out.NumberMatched = out.Upstream.NumberMatched
		if out.NumberMatched == nil {
			out.Truncated = len(rows) == q.Limit
			out.Notes = append(out.Notes, "IDEE did not declare the total number of matches")
		} else {
			out.Truncated = q.Offset+len(rows) < *out.NumberMatched
		}
	} else {
		limit := plan.col.maxCandidates
		// One extra row reveals an oversized result even when IDEE declares no total.
		candidates, counts, err := c.fetchRange(ctx, plan, 0, limit+1, limit)
		if err != nil {
			return nil, err
		}
		if len(candidates) > limit {
			return nil, invalidf("the query matches more than %d %s; narrow it", limit, plan.col.kind)
		}
		out.Upstream = counts
		unplaced := 0
		for _, f := range candidates {
			if plan.foldedName != "" && (f.Name == nil || !strings.Contains(foldText(strings.Join(strings.Fields(*f.Name), " ")), plan.foldedName)) {
				continue
			}
			if plan.center != nil {
				if f.geom == nil {
					unplaced++
					continue
				}
				d := f.geom.distance(*plan.center)
				if d > q.RadiusM {
					continue
				}
				f.DistanceM = &d
			}
			rows = append(rows, f)
		}
		if unplaced > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf("%d features without usable geometry were left out of the distance ranking", unplaced))
		}
		if plan.center != nil {
			sort.SliceStable(rows, func(i, j int) bool {
				if *rows[i].DistanceM != *rows[j].DistanceM {
					return *rows[i].DistanceM < *rows[j].DistanceM
				}
				return rows[i].ID < rows[j].ID
			})
		}
		total := len(rows)
		out.NumberMatched = &total
		start := min(q.Offset, total)
		end := min(start+q.Limit, total)
		rows = rows[start:end]
		out.Truncated = end < total
	}
	for _, f := range rows {
		out.Features = append(out.Features, f.Feature)
	}
	out.NumberReturned = len(out.Features)
	if out.Truncated {
		next := q.Offset + out.NumberReturned
		out.NextOffset = &next
	}
	crestOmitted := 0
	for _, f := range out.Features {
		if f.crestOmitted {
			crestOmitted++
		}
	}
	if crestOmitted > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("implausible crest values (zero, negative, or filler such as 99999) published by IDEE were omitted from %d dams", crestOmitted))
	}
	if q.Kind == KindAerodromes {
		for _, f := range out.Features {
			if f.Altitude != nil {
				out.Notes = append(out.Notes, "altitude_as_published is copied unchanged from IDEE and some values are wrong; use 'elevation' for terrain height")
				break
			}
		}
	}
	return out, nil
}

var exposedProcesses = []CatalogEntry{
	{ID: "getElevation", Kind: "elevation", Scope: fmt.Sprintf("1 to %d points", MaxElevationPoints)},
	{ID: "elevationProfile", Kind: "profile", Scope: fmt.Sprintf("2 to %d points, up to %d samples", MaxProfileVertices, MaxProfileSamples)},
	{ID: "coordinatesTransform", Kind: "transform", Scope: "one point per call"},
}

var exclusions = []Exclusion{
	{"address", "addresses and geocoding belong to CartoCiudad"},
	{"flood coverages (api-coverages.idee.es)", "flood hazard belongs to inundabilidad-cli"},
	{"radiacion_solar", "the service returned a database error for a documented point query when this version was built"},
}

// Catalog lists the exposed collections and processes and checks that IDEE still offers them.
func (c *Client) Catalog(ctx context.Context) (*CatalogResult, error) {
	list := func(ep *endpoint, path, name string) (map[string]string, error) {
		res, err := c.get(ctx, ep, path, url.Values{"f": {"json"}}, name)
		if err != nil {
			return nil, err
		}
		if err := jsonx.Validate(ctx, res.body, jsonx.Options{MaxDepth: 32, ReservedKeys: []string{"collections", "processes", "id"}}); err != nil {
			return nil, safetyError(err, name)
		}
		type item struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		var body struct {
			Collections []item `json:"collections"`
			Processes   []item `json:"processes"`
		}
		if err := json.Unmarshal(res.body, &body); err != nil {
			return nil, &UpstreamError{Message: fmt.Sprintf("IDEE returned an unexpected JSON shape for %s", name)}
		}
		found := map[string]string{}
		for _, it := range append(body.Collections, body.Processes...) {
			found[it.ID] = it.Title
		}
		if len(found) == 0 {
			return nil, &UpstreamError{Message: fmt.Sprintf("IDEE returned an empty list for %s", name)}
		}
		return found, nil
	}
	cols, err := list(&c.features, "/collections", "collections")
	if err != nil {
		return nil, err
	}
	procs, err := list(&c.processes, "/processes", "processes")
	if err != nil {
		return nil, err
	}
	out := &CatalogResult{
		Sources:  []Source{c.features.source("IDEE OGC API Features"), c.processes.source("IDEE OGC API Processes")},
		Excluded: exclusions,
	}
	for _, col := range collections {
		title, ok := cols[col.id]
		out.Collections = append(out.Collections, CatalogEntry{ID: col.id, Kind: col.kind, Title: title, Available: ok, Scope: col.scope})
	}
	for _, p := range exposedProcesses {
		p.Title, p.Available = procs[p.ID]
		out.Processes = append(out.Processes, p)
	}
	return out, nil
}
