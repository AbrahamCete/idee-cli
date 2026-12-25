package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/AbrahamCete/idee-cli/internal/idee"
)

// argumentError marks a problem found in tool arguments before any network I/O.
type argumentError struct{ err error }

func (e *argumentError) Error() string { return e.err.Error() }
func (e *argumentError) Unwrap() error { return e.err }

func argErr(err error) error { return &argumentError{err: err} }

type toolArgs map[string]json.RawMessage

type toolHandler struct {
	args map[string]bool
	call func(ctx context.Context, client *idee.Client, args toolArgs) (any, error)
}

func argSet(names ...string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

var (
	areaArgs      = []string{"kind", "lat", "lon", "radius_m", "bbox", "name", "limit", "offset"}
	transportArgs = []string{"station_code", "km", "network", "route_id", "iata", "icao"}
)

var toolHandlers = map[string]toolHandler{
	"idee_get_elevation":     {argSet("lat", "lon", "points"), callElevation},
	"idee_elevation_profile": {argSet("points", "interval_m"), callProfile},
	"idee_transform_coords":  {argSet("x", "y", "source_epsg", "target_epsg"), callTransform},
	"idee_search_transport": {argSet(append(append([]string{}, areaArgs...), transportArgs...)...),
		searchTool(idee.KindStations, idee.KindMarkerposts, idee.KindPorts, idee.KindAerodromes, idee.KindRoads)},
	"idee_search_hydrography": {argSet(areaArgs...), searchTool(idee.KindDams, idee.KindWetlands)},
}

// numberText returns the literal text of a JSON number, so bounds are checked exactly.
func numberText(raw json.RawMessage, name string) (string, error) {
	t := trimJSONWhitespace(raw)
	if len(t) == 0 || (t[0] != '-' && (t[0] < '0' || t[0] > '9')) {
		return "", fmt.Errorf("argument %q must be a number", name)
	}
	return string(t), nil
}

func decodePoint(rawLat, rawLon json.RawMessage) (idee.Point, error) {
	lat, err := numberText(rawLat, "lat")
	if err != nil {
		return idee.Point{}, err
	}
	lon, err := numberText(rawLon, "lon")
	if err != nil {
		return idee.Point{}, err
	}
	return idee.ParsePoint(lat, lon)
}

func decodePoints(raw json.RawMessage, maxPoints int) ([]idee.Point, error) {
	var items []json.RawMessage
	if t := trimJSONWhitespace(raw); len(t) == 0 || t[0] != '[' || json.Unmarshal(t, &items) != nil {
		return nil, errors.New(`argument "points" must be an array of {"lat", "lon"} objects`)
	}
	if len(items) > maxPoints {
		return nil, fmt.Errorf(`argument "points" accepts at most %d items`, maxPoints)
	}
	out := make([]idee.Point, 0, len(items))
	for i, it := range items {
		if t := trimJSONWhitespace(it); len(t) == 0 || t[0] != '{' {
			return nil, fmt.Errorf(`points[%d] must be an object with "lat" and "lon"`, i)
		}
		fields, err := parseStrictArgs(it, argSet("lat", "lon"))
		if err != nil {
			return nil, fmt.Errorf("points[%d]: %w", i, err)
		}
		p, err := decodePoint(fields["lat"], fields["lon"])
		if err != nil {
			return nil, fmt.Errorf("points[%d]: %w", i, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (a toolArgs) has(name string) bool { _, ok := a[name]; return ok }

func (a toolArgs) integer(name string, def, lo, hi int) (int, error) {
	raw, ok := a[name]
	if !ok {
		return def, nil
	}
	return decodeIntegral(raw, name, lo, hi)
}

func (a toolArgs) text(name string) (string, error) {
	raw, ok := a[name]
	if !ok {
		return "", nil
	}
	s, err := decodeString(raw, name)
	if err == nil && strings.TrimSpace(s) == "" {
		err = fmt.Errorf("argument %q must not be empty", name)
	}
	return s, err
}

func callElevation(ctx context.Context, client *idee.Client, args toolArgs) (any, error) {
	var points []idee.Point
	var err error
	switch {
	case args.has("points") && (args.has("lat") || args.has("lon")):
		return nil, argErr(errors.New(`use either "points" or "lat" and "lon", not both`))
	case args.has("points"):
		points, err = decodePoints(args["points"], idee.MaxElevationPoints)
	case args.has("lat") && args.has("lon"):
		points = make([]idee.Point, 1)
		points[0], err = decodePoint(args["lat"], args["lon"])
	default:
		err = errors.New(`"lat" and "lon", or "points", are required`)
	}
	if err == nil {
		err = idee.ValidateElevationPoints(points)
	}
	if err != nil {
		return nil, argErr(err)
	}
	return client.Elevation(ctx, points)
}

func callProfile(ctx context.Context, client *idee.Client, args toolArgs) (any, error) {
	if !args.has("points") {
		return nil, argErr(errors.New(`missing required argument "points"`))
	}
	points, err := decodePoints(args["points"], idee.MaxProfileVertices)
	if err != nil {
		return nil, argErr(err)
	}
	interval, err := args.integer("interval_m", idee.DefaultProfileInterval, idee.MinProfileInterval, idee.MaxProfileInterval)
	if err != nil {
		return nil, argErr(err)
	}
	if err := idee.ValidateProfile(points, interval); err != nil {
		return nil, argErr(err)
	}
	return client.Profile(ctx, points, interval)
}

func callTransform(ctx context.Context, client *idee.Client, args toolArgs) (any, error) {
	for _, name := range []string{"x", "y", "source_epsg", "target_epsg"} {
		if !args.has(name) {
			return nil, argErr(fmt.Errorf("missing required argument %q", name))
		}
	}
	x, err := numberText(args["x"], "x")
	if err != nil {
		return nil, argErr(err)
	}
	y, err := numberText(args["y"], "y")
	if err != nil {
		return nil, argErr(err)
	}
	src, err := args.integer("source_epsg", 0, 1, 99999)
	if err != nil {
		return nil, argErr(err)
	}
	dst, err := args.integer("target_epsg", 0, 1, 99999)
	if err != nil {
		return nil, argErr(err)
	}
	req, err := idee.NewTransformRequest(x, y, src, dst)
	if err != nil {
		return nil, argErr(err)
	}
	return client.Transform(ctx, req)
}

func searchTool(kinds ...string) func(context.Context, *idee.Client, toolArgs) (any, error) {
	return func(ctx context.Context, client *idee.Client, args toolArgs) (any, error) {
		q, err := decodeSearch(args, kinds)
		if err == nil {
			err = idee.ValidateSearch(q)
		}
		if err != nil {
			return nil, argErr(err)
		}
		return client.Search(ctx, q)
	}
}

func decodeSearch(args toolArgs, kinds []string) (idee.SearchQuery, error) {
	var q idee.SearchQuery
	if !args.has("kind") {
		return q, errors.New(`missing required argument "kind"`)
	}
	var err error
	if q.Kind, err = args.text("kind"); err != nil {
		return q, err
	}
	allowed := false
	for _, k := range kinds {
		allowed = allowed || k == q.Kind
	}
	if !allowed {
		return q, fmt.Errorf(`argument "kind" must be one of %s`, strings.Join(kinds, ", "))
	}
	if args.has("name") {
		s, err := decodeString(args["name"], "name")
		if err != nil {
			return q, err
		}
		q.Name = &s
	}
	for name, dst := range map[string]*string{
		"station_code": &q.Code, "iata": &q.IATA, "icao": &q.ICAO, "route_id": &q.RouteID, "network": &q.Network,
	} {
		if *dst, err = args.text(name); err != nil {
			return q, err
		}
	}
	if args.has("km") {
		km, err := args.integer("km", 0, 0, 10000)
		if err != nil {
			return q, err
		}
		q.Km = &km
	}
	hasPoint := args.has("lat") || args.has("lon") || args.has("radius_m")
	if hasPoint {
		if !args.has("lat") || !args.has("lon") || !args.has("radius_m") {
			return q, errors.New(`"lat", "lon", and "radius_m" must be given together`)
		}
		p, err := decodePoint(args["lat"], args["lon"])
		if err != nil {
			return q, err
		}
		text, err := numberText(args["radius_m"], "radius_m")
		if err != nil {
			return q, err
		}
		if q.RadiusM, err = idee.ParseRadius(text); err != nil {
			return q, err
		}
		q.Center = &p
	}
	if args.has("bbox") {
		var items []json.RawMessage
		if t := trimJSONWhitespace(args["bbox"]); len(t) == 0 || t[0] != '[' || json.Unmarshal(t, &items) != nil {
			return q, errors.New(`argument "bbox" must be an array [minlon, minlat, maxlon, maxlat]`)
		}
		parts := make([]string, len(items))
		for i, it := range items {
			if parts[i], err = numberText(it, "bbox"); err != nil {
				return q, err
			}
		}
		b, err := idee.ParseBBox(parts)
		if err != nil {
			return q, err
		}
		q.BBox = &b
	}
	if q.Limit, err = args.integer("limit", idee.DefaultLimit, 1, idee.MaxLimit); err != nil {
		return q, err
	}
	q.Offset, err = args.integer("offset", 0, 0, idee.MaxOffset)
	return q, err
}

func listTools() []toolDefinition {
	ro := toolAnnotations{ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true}
	num := func(lo, hi float64, desc string) map[string]any {
		return map[string]any{"type": "number", "minimum": lo, "maximum": hi, "description": desc}
	}
	integer := func(lo, hi, def int, desc string) map[string]any {
		m := map[string]any{"type": "integer", "minimum": lo, "maximum": hi, "description": desc}
		if def >= 0 {
			m["default"] = def
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	enum := func(desc string, vals ...string) map[string]any {
		return map[string]any{"type": "string", "enum": vals, "description": desc}
	}
	object := func(required []string, properties map[string]any) map[string]any {
		m := map[string]any{"type": "object", "additionalProperties": false, "properties": properties}
		if len(required) > 0 {
			m["required"] = required
		}
		return m
	}
	lat := num(26, 45, "WGS 84 latitude in decimal degrees.")
	lon := num(-20, 6, "WGS 84 longitude in decimal degrees (negative = west).")
	points := func(lo, hi int, desc string) map[string]any {
		return map[string]any{
			"type": "array", "minItems": lo, "maxItems": hi, "description": desc,
			"items": object([]string{"lat", "lon"}, map[string]any{"lat": lat, "lon": lon}),
		}
	}
	area := func(kind map[string]any) map[string]any {
		return map[string]any{
			"kind":     kind,
			"name":     str("Name contains this text, ignoring case and accents. Not available for markerposts or roads."),
			"lat":      lat,
			"lon":      lon,
			"radius_m": num(1, 100000, "Search radius in metres; needs lat and lon. Results are ranked by distance. Lower limits: markerposts 50000, roads 2000."),
			"bbox": map[string]any{
				"type": "array", "minItems": 4, "maxItems": 4, "items": map[string]any{"type": "number"},
				"description": "[minlon, minlat, maxlon, maxlat] in decimal degrees; not combinable with lat/lon. Limits per side: markerposts 2 degrees, roads 0.1 degrees.",
			},
			"limit":  integer(1, idee.MaxLimit, idee.DefaultLimit, "Maximum features returned."),
			"offset": integer(0, idee.MaxOffset, 0, "Features to skip; pass next_offset to continue a truncated result."),
		}
	}
	transport := area(enum("What to search.", idee.KindStations, idee.KindMarkerposts, idee.KindPorts, idee.KindAerodromes, idee.KindRoads))
	transport["station_code"] = str("Exact railway station code, such as 60000 (stations only).")
	transport["km"] = integer(0, 10000, -1, "Exact kilometre number (markerposts only).")
	transport["network"] = enum("Road or railway posts (markerposts only).", idee.NetworkRoad, idee.NetworkRail)
	transport["route_id"] = str("Exact IDEE route id, such as FFCC_LI11000000002 (markerposts only). Road names such as A-4 are not published here.")
	transport["iata"] = str("Exact IATA code (aerodromes only).")
	transport["icao"] = str("Exact ICAO code (aerodromes only).")

	epsgDesc := "Supported EPSG code."
	return []toolDefinition{
		{
			Name:        "idee_get_elevation",
			Description: "Terrain elevation in metres from the IGN MDT05 model for one point (lat, lon) or up to 100 points. Points offshore or outside Spanish coverage have status no_data and no elevation_m. IDEE fills sea cells near the coast with 0 m and status ok, so exactly 0 m may be sea, not land; a note flags it.",
			InputSchema: object(nil, map[string]any{
				"lat": lat, "lon": lon, "points": points(1, idee.MaxElevationPoints, "Several points, instead of lat and lon."),
			}),
			Annotations: ro,
		},
		{
			Name:        "idee_elevation_profile",
			Description: "Terrain elevation profile along a line of 2 to 50 points in Spain, with distances, minimum, maximum, ascent, and descent. Limited to 2000 samples. IDEE's processing time grows with the geographic extent of the line, not only with the sample count, and calls stop after 60 seconds: split long diagonal routes into shorter legs. Samples of exactly 0 m may be sea, because IDEE fills coastal sea cells with 0; offshore samples have status no_data.",
			InputSchema: object([]string{"points"}, map[string]any{
				"points":     points(2, idee.MaxProfileVertices, "Line vertices in order."),
				"interval_m": integer(idee.MinProfileInterval, idee.MaxProfileInterval, idee.DefaultProfileInterval, "Approximate spacing between samples in metres."),
			}),
			Annotations: ro,
		},
		{
			Name:        "idee_transform_coords",
			Description: "Transform one coordinate pair in Spain between WGS 84, ETRS89, ED50, REGCAN95, UTM zones 28N to 31N, Web Mercator, and LAEA Europe. x is always longitude or easting; y is always latitude or northing.",
			InputSchema: object([]string{"x", "y", "source_epsg", "target_epsg"}, map[string]any{
				"x":           map[string]any{"type": "number", "description": "Longitude (degrees) or easting (metres)."},
				"y":           map[string]any{"type": "number", "description": "Latitude (degrees) or northing (metres)."},
				"source_epsg": map[string]any{"type": "integer", "enum": idee.SupportedEPSG(), "description": epsgDesc},
				"target_epsg": map[string]any{"type": "integer", "enum": idee.SupportedEPSG(), "description": epsgDesc},
			}),
			Annotations: ro,
		},
		{
			Name:        "idee_search_transport",
			Description: "Search IGN/IDEE transport infrastructure: railway stations, road and railway kilometre posts, ports, aerodromes and heliports, and road links. Markerposts need a bbox, radius, km, or route_id; roads need a small bbox or radius.",
			InputSchema: object([]string{"kind"}, transport),
			Annotations: ro,
		},
		{
			Name:        "idee_search_hydrography",
			Description: "Search IGN/IDEE dams and weirs or wetlands by name, bbox, or radius. Most of these records have no name in IDEE, so prefer a bbox or a radius to list everything in an area. Implausible dam crest values published by IDEE (0 or filler such as 99999) are omitted with a note.",
			InputSchema: object([]string{"kind"}, area(enum("What to search.", idee.KindDams, idee.KindWetlands))),
			Annotations: ro,
		},
	}
}
