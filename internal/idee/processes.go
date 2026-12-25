package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/AbrahamCete/idee-cli/internal/jsonx"
	"github.com/AbrahamCete/idee-cli/internal/safe"
)

const (
	// MaxElevationPoints bounds one elevation query.
	MaxElevationPoints = 100
	// MaxProfileVertices bounds the vertices of one profile line.
	MaxProfileVertices = 50
	// MaxProfileSamples bounds the interpolated samples of one profile.
	MaxProfileSamples = 2000
	// Profile spacing limits, in metres. IDEE itself refuses less than 5 m.
	MinProfileInterval     = 5
	MaxProfileInterval     = 20000
	DefaultProfileInterval = 100

	// noDataElevation is the sentinel MDT05 returns offshore or outside its coverage. Sea
	// cells near the coast hold 0 instead, which cannot be told apart from land at sea level.
	noDataElevation = -9999
	// Plausible terrain range for Spain, whose summit is 3,715 m.
	minElevation, maxElevation = -500, 5000

	// IDEE declares one nominal step per leg but spaces samples evenly in degrees, so real
	// steps drift with latitude: about 1.2% from Sevilla to Valencia, and more on longer
	// legs. The cross-check therefore only catches distances that are clearly wrong.
	stepToleranceRatio = 0.10
	stepToleranceM     = 1

	seaLevelNote = "0 m may be sea; IDEE fills coastal sea cells with 0"

	crsWGS84 = "EPSG:4326"
)

var processReservedKeys = []string{"id", "values", "crs", "distancias_sub", "code", "description", "x", "y"}

func decodeProcess(ctx context.Context, res *response, name string, dst any) error {
	if err := jsonx.Validate(ctx, res.body, jsonx.Options{MaxDepth: 8, ReservedKeys: processReservedKeys, CaseInsensitiveKeys: true}); err != nil {
		return safetyError(err, name)
	}
	// IDEE reports process failures as HTTP 200 with an OGC exception body.
	var exc struct {
		Code json.RawMessage `json:"code"`
	}
	if err := json.Unmarshal(res.body, &exc); err != nil {
		return &UpstreamError{Message: fmt.Sprintf("IDEE returned an unexpected JSON shape for %s", name)}
	}
	if exc.Code != nil {
		return &UpstreamError{Message: fmt.Sprintf("IDEE could not compute %s for this input (process exception)", name)}
	}
	if err := json.Unmarshal(res.body, dst); err != nil {
		return &UpstreamError{Message: fmt.Sprintf("IDEE returned an unexpected JSON shape for %s", name)}
	}
	return nil
}

func safetyError(err error, name string) error {
	if _, ok := err.(*jsonx.ValidationError); !ok {
		return err // context cancellation
	}
	return &UpstreamError{Message: fmt.Sprintf("IDEE response for %s failed JSON safety validation: %s", name, err.Error())}
}

func wktMultiPoint(points []Point) string {
	var b strings.Builder
	b.WriteString("MULTIPOINT(")
	for i, p := range points {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(formatFloat(p.Lon) + " " + formatFloat(p.Lat))
	}
	b.WriteByte(')')
	return b.String()
}

func processPayload(inputs map[string]any) ([]byte, error) {
	return json.Marshal(map[string]any{"inputs": inputs})
}

// terrainValue maps an MDT05 cell to an elevation. nil means "no data", never 0 m.
func terrainValue(v *float64) (*float64, error) {
	if v == nil || *v == noDataElevation {
		return nil, nil
	}
	if *v < minElevation || *v > maxElevation {
		return nil, &UpstreamError{Message: "IDEE returned an implausible elevation"}
	}
	out := *v
	return &out, nil
}

func statusOf(v *float64) string {
	if v == nil {
		return StatusNoData
	}
	return StatusOK
}

// ValidateElevationPoints checks the number of points before any network I/O.
func ValidateElevationPoints(points []Point) error {
	if len(points) == 0 {
		return invalidf("at least one point is required")
	}
	if len(points) > MaxElevationPoints {
		return invalidf("at most %d points are accepted", MaxElevationPoints)
	}
	return nil
}

// Elevation returns the MDT05 terrain elevation of each point, in input order.
func (c *Client) Elevation(ctx context.Context, points []Point) (*ElevationResult, error) {
	if err := ValidateElevationPoints(points); err != nil {
		return nil, err
	}
	payload, err := processPayload(map[string]any{"geom": wktMultiPoint(points), "formato": "wkt", "crs": 4326})
	if err != nil {
		return nil, err
	}
	res, err := c.execute(ctx, "getElevation", payload, "elevation")
	if err != nil {
		return nil, err
	}
	var body struct {
		Values []*float64 `json:"values"`
	}
	if err := decodeProcess(ctx, res, "elevation", &body); err != nil {
		return nil, err
	}
	if len(body.Values) != len(points) {
		return nil, &UpstreamError{Message: "IDEE returned a different number of elevations than points requested"}
	}
	out := &ElevationResult{Source: c.processes.source(datasetMDT05), CRS: crsWGS84, Points: make([]ElevationPoint, len(points))}
	seaLevel := false
	for i, p := range points {
		v, err := terrainValue(body.Values[i])
		if err != nil {
			return nil, err
		}
		if v == nil {
			out.NoDataCount++
		} else if *v == 0 {
			seaLevel = true
		}
		out.Points[i] = ElevationPoint{Lat: p.Lat, Lon: p.Lon, ElevationM: v, Status: statusOf(v)}
	}
	if out.NoDataCount == len(points) {
		return nil, &NotFoundError{Message: "MDT05 has no elevation for the requested coordinates (offshore or outside Spanish coverage)"}
	}
	if seaLevel {
		out.Notes = append(out.Notes, seaLevelNote)
	}
	return out, nil
}

// profileVertices subdivides the legs that run exactly north-south or east-west. IDEE
// ignores the requested spacing on those legs and returns only their two ends.
func profileVertices(points []Point, interval int) ([]Point, bool) {
	out := []Point{points[0]}
	densified := false
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		if (a.Lat == b.Lat) != (a.Lon == b.Lon) {
			if n := int(math.Round(geodesic(a, b) / float64(interval))); n > 1 && n <= MaxProfileSamples {
				densified = true
				for k := 1; k < n; k++ {
					t := float64(k) / float64(n)
					p := b // keep the shared coordinate bit-identical
					if a.Lat != b.Lat {
						p.Lat = a.Lat + t*(b.Lat-a.Lat)
					} else {
						p.Lon = a.Lon + t*(b.Lon-a.Lon)
					}
					out = append(out, p)
				}
			}
		}
		out = append(out, b)
	}
	return out, densified
}

// ValidateProfile checks a profile request before any network I/O.
func ValidateProfile(points []Point, interval int) error {
	if len(points) < 2 {
		return invalidf("a profile needs at least two points")
	}
	if len(points) > MaxProfileVertices {
		return invalidf("a profile accepts at most %d points", MaxProfileVertices)
	}
	if interval < MinProfileInterval || interval > MaxProfileInterval {
		return invalidf("interval must be between %d and %d metres", MinProfileInterval, MaxProfileInterval)
	}
	samples, length := 1.0, 0.0
	for i := 1; i < len(points); i++ {
		if points[i] == points[i-1] {
			return invalidf("consecutive profile points must differ")
		}
		d := geodesic(points[i-1], points[i])
		length += d
		samples += math.Max(1, math.Ceil(d/float64(interval)))
	}
	if samples > MaxProfileSamples {
		return invalidf("profile would need about %.0f samples (limit %d); use an interval of at least %.0f metres or a shorter line",
			samples, MaxProfileSamples, math.Ceil(length/float64(MaxProfileSamples-2*len(points))))
	}
	return nil
}

// Profile returns terrain elevations along a line, sampled about every interval metres.
func (c *Client) Profile(ctx context.Context, points []Point, interval int) (*ProfileResult, error) {
	if err := ValidateProfile(points, interval); err != nil {
		return nil, err
	}
	vertices, densified := profileVertices(points, interval)
	payload, err := processPayload(map[string]any{
		"geom": wktMultiPoint(vertices), "formato": "wkt", "crs": 4326,
		"distance": interval, "withCoord": true, "withDistances": true,
	})
	if err != nil {
		return nil, err
	}
	const name = "elevation profile"
	res, err := c.execute(ctx, "elevationProfile", payload, name)
	if err != nil {
		return nil, err
	}
	var body struct {
		CRS       *int         `json:"crs"`
		Values    [][]*float64 `json:"values"`
		Distances []*float64   `json:"distancias_sub"`
	}
	if err := decodeProcess(ctx, res, name, &body); err != nil {
		return nil, err
	}
	bad := func(msg string) error {
		return &UpstreamError{Message: "IDEE returned an inconsistent profile: " + msg}
	}
	if body.CRS == nil || *body.CRS != 4326 {
		return nil, bad("unexpected or missing CRS")
	}
	if len(body.Values) < len(vertices) || len(body.Values) > 2*MaxProfileSamples {
		return nil, bad("unexpected number of samples")
	}
	if len(body.Distances) != len(body.Values)-1 {
		return nil, bad("distances do not match samples")
	}
	out := &ProfileResult{Source: c.processes.source(datasetMDT05), CRS: crsWGS84, IntervalM: interval, SampleCount: len(body.Values)}
	next := 0 // next requested vertex that must appear, in order
	longest := 0.0
	seaLevel := false
	for i, v := range body.Values {
		if len(v) != 3 || v[0] == nil || v[1] == nil || !inSpain(*v[0], *v[1]) {
			return nil, bad("invalid sample position")
		}
		p := Point{Lat: *v[1], Lon: *v[0]}
		if i > 0 {
			prev := Point{Lat: out.Samples[i-1].Lat, Lon: out.Samples[i-1].Lon}
			// IDEE rounds each step to 0.1 m, which accumulates over many samples, so the
			// length uses unrounded geodesics and IDEE's nominal steps only verify it.
			d, step := geodesic(prev, p), body.Distances[i-1]
			if step == nil || math.Abs(*step-d) > stepToleranceM+d*stepToleranceRatio {
				return nil, bad("distances disagree with sample positions")
			}
			out.LengthM += d
			longest = math.Max(longest, d)
		}
		if next < len(vertices) && geodesic(p, vertices[next]) < 0.05 {
			next++
		}
		elev, err := terrainValue(v[2])
		if err != nil {
			return nil, err
		}
		if elev == nil {
			out.NoDataCount++
		} else {
			seaLevel = seaLevel || *elev == 0
			if out.MinElevationM == nil || *elev < *out.MinElevationM {
				out.MinElevationM = elev
			}
			if out.MaxElevationM == nil || *elev > *out.MaxElevationM {
				out.MaxElevationM = elev
			}
		}
		out.Samples = append(out.Samples, ProfileSample{Lat: p.Lat, Lon: p.Lon, DistanceM: out.LengthM, ElevationM: elev, Status: statusOf(elev)})
	}
	if next != len(vertices) {
		return nil, bad("requested vertices are missing")
	}
	if out.NoDataCount == len(out.Samples) {
		return nil, &NotFoundError{Message: "MDT05 has no elevation along the requested line (offshore or outside Spanish coverage)"}
	}
	if out.NoDataCount == 0 {
		up, down := 0.0, 0.0
		for i := 1; i < len(out.Samples); i++ {
			if d := *out.Samples[i].ElevationM - *out.Samples[i-1].ElevationM; d > 0 {
				up += d
			} else {
				down -= d
			}
		}
		out.AscentM, out.DescentM = &up, &down
		out.Notes = append(out.Notes, "ascent and descent depend on the sampling interval")
	} else {
		out.Notes = append(out.Notes, "ascent and descent are omitted because some samples have no data")
	}
	if seaLevel {
		out.Notes = append(out.Notes, seaLevelNote)
	}
	if densified {
		out.Notes = append(out.Notes, "legs running exactly north-south or east-west were subdivided by idee-cli, because IDEE does not sample them")
	}
	if longest > 1.6*float64(interval) {
		out.Notes = append(out.Notes, fmt.Sprintf("IDEE used a wider spacing than requested on some legs (up to %.1f m)", longest))
	}
	return out, nil
}

// window is an inclusive coordinate range.
type window struct{ minX, minY, maxX, maxY float64 }

func (w window) has(x, y float64) bool {
	return x >= w.minX && x <= w.maxX && y >= w.minY && y <= w.maxY
}

type crsInfo struct {
	epsg       int
	name       string
	geographic bool
	window     window
	region     *window // geographic area where the datum is defined, when smaller than Spain
}

var (
	spainWindow = window{spainMinLon, spainMinLat, spainMaxLon, spainMaxLat}
	utmWindow   = window{-2.5e6, 2.8e6, 3.5e6, 5.6e6}
	ed50UTM     = window{-1.0e6, 3.85e6, 1.6e6, 5.1e6}
	ed50Region  = window{-10, 35, 5, 44.5}
	regcan      = window{-19, 27, -13, 30}
)

// SupportedCRS lists the reference systems accepted by Transform, in display order.
var supportedCRS = []crsInfo{
	{4326, "WGS 84", true, spainWindow, nil},
	{4258, "ETRS89", true, spainWindow, nil},
	{4230, "ED50", true, ed50Region, &ed50Region},
	{4081, "REGCAN95", true, regcan, &regcan},
	{25828, "ETRS89 / UTM zone 28N", false, utmWindow, nil},
	{25829, "ETRS89 / UTM zone 29N", false, utmWindow, nil},
	{25830, "ETRS89 / UTM zone 30N", false, utmWindow, nil},
	{25831, "ETRS89 / UTM zone 31N", false, utmWindow, nil},
	{4083, "REGCAN95 / UTM zone 28N", false, window{1e5, 2.95e6, 8e5, 3.35e6}, &regcan},
	{23029, "ED50 / UTM zone 29N", false, ed50UTM, &ed50Region},
	{23030, "ED50 / UTM zone 30N", false, ed50UTM, &ed50Region},
	{23031, "ED50 / UTM zone 31N", false, ed50UTM, &ed50Region},
	{32628, "WGS 84 / UTM zone 28N", false, utmWindow, nil},
	{32629, "WGS 84 / UTM zone 29N", false, utmWindow, nil},
	{32630, "WGS 84 / UTM zone 30N", false, utmWindow, nil},
	{32631, "WGS 84 / UTM zone 31N", false, utmWindow, nil},
	{3857, "WGS 84 / Pseudo-Mercator", false, window{-2.3e6, 2.9e6, 0.7e6, 5.7e6}, nil},
	{3035, "ETRS89-extended / LAEA Europe", false, window{1e6, 5e5, 4.5e6, 3.2e6}, nil},
}

// SupportedEPSG returns the accepted EPSG codes in display order.
func SupportedEPSG() []int {
	out := make([]int, len(supportedCRS))
	for i, c := range supportedCRS {
		out[i] = c.epsg
	}
	return out
}

// CRSHelp describes the accepted reference systems, one per line.
func CRSHelp() string {
	var b strings.Builder
	for _, c := range supportedCRS {
		fmt.Fprintf(&b, "  %-6d %s\n", c.epsg, c.name)
	}
	return b.String()
}

func (c crsInfo) units() string {
	if c.geographic {
		return "degrees"
	}
	return "metres"
}

// ParseEPSG accepts "25830" or "EPSG:25830" for a supported reference system.
func ParseEPSG(name, text string) (int, error) {
	digits := text
	if len(text) > 5 && strings.EqualFold(text[:5], "EPSG:") {
		digits = text[5:]
	}
	n, err := strconv.Atoi(digits)
	if err != nil || strconv.Itoa(n) != digits {
		return 0, invalidf("%s must be an EPSG code such as 25830, got %s", name, safe.QuoteInput(text))
	}
	if _, err := findCRS(name, n); err != nil {
		return 0, err
	}
	return n, nil
}

func findCRS(name string, epsg int) (crsInfo, error) {
	for _, c := range supportedCRS {
		if c.epsg == epsg {
			return c, nil
		}
	}
	return crsInfo{}, invalidf("%s EPSG:%d is not supported (see 'idee help transform')", name, epsg)
}

// TransformRequest is a validated coordinate transformation.
type TransformRequest struct {
	x, y     float64
	src, dst crsInfo
}

// NewTransformRequest validates a transformation before any network I/O. x is longitude or
// easting and y is latitude or northing, whatever axis order the EPSG registry defines.
func NewTransformRequest(xText, yText string, source, target int) (TransformRequest, error) {
	var req TransformRequest
	src, err := findCRS("source", source)
	if err != nil {
		return req, err
	}
	dst, err := findCRS("target", target)
	if err != nil {
		return req, err
	}
	if source == target {
		return req, invalidf("source and target reference systems must differ")
	}
	if src.geographic {
		p, err := ParsePoint(yText, xText)
		if err != nil {
			return req, err
		}
		if src.region != nil && !src.region.has(p.Lon, p.Lat) {
			return req, invalidf("EPSG:%d (%s) is not defined at this position", src.epsg, src.name)
		}
		if dst.region != nil && !dst.region.has(p.Lon, p.Lat) {
			return req, invalidf("EPSG:%d (%s) is not defined at this position", dst.epsg, dst.name)
		}
		return TransformRequest{p.Lon, p.Lat, src, dst}, nil
	}
	x, err := parseRat("x (easting)", xText)
	if err != nil {
		return req, err
	}
	y, err := parseRat("y (northing)", yText)
	if err != nil {
		return req, err
	}
	w := src.window
	if !within(x, ratOf(w.minX), ratOf(w.maxX)) || !within(y, ratOf(w.minY), ratOf(w.maxY)) {
		hint := ""
		if within(y, ratOf(w.minX), ratOf(w.maxX)) && within(x, ratOf(w.minY), ratOf(w.maxY)) {
			hint = "; x and y look swapped"
		}
		return req, invalidf("coordinates are outside the range of EPSG:%d in Spain: x must be within [%.0f, %.0f] and y within [%.0f, %.0f]%s",
			src.epsg, w.minX, w.maxX, w.minY, w.maxY, hint)
	}
	fx, _ := x.Float64()
	fy, _ := y.Float64()
	return TransformRequest{fx, fy, src, dst}, nil
}

func ratOf(f float64) *big.Rat { return new(big.Rat).SetFloat64(f) }

// Transform converts one coordinate pair between supported reference systems.
func (c *Client) Transform(ctx context.Context, req TransformRequest) (*TransformResult, error) {
	if req.src.epsg == 0 || req.dst.epsg == 0 {
		return nil, invalidf("transformation request is not initialized")
	}
	const name = "coordinate transformation"
	payload, err := processPayload(map[string]any{
		"points": []json.Number{json.Number(formatFloat(req.x)), json.Number(formatFloat(req.y))},
		"source": req.src.epsg, "target": req.dst.epsg,
	})
	if err != nil {
		return nil, err
	}
	res, err := c.execute(ctx, "coordinatesTransform", payload, name)
	if err != nil {
		return nil, err
	}
	var body struct {
		X *float64 `json:"x"`
		Y *float64 `json:"y"`
	}
	if err := decodeProcess(ctx, res, name, &body); err != nil {
		return nil, err
	}
	if body.X == nil || body.Y == nil {
		return nil, &UpstreamError{Message: "IDEE returned no transformed coordinates"}
	}
	if !req.dst.window.has(*body.X, *body.Y) {
		return nil, &UpstreamError{Message: fmt.Sprintf("the transformed position is outside the area of EPSG:%d in Spain", req.dst.epsg)}
	}
	out := &TransformResult{
		Source: c.processes.source(datasetTransform),
		Input:  CRSPosition{req.src.epsg, req.src.name, req.src.units(), req.x, req.y},
		Output: CRSPosition{req.dst.epsg, req.dst.name, req.dst.units(), *body.X, *body.Y},
	}
	if (req.src.region == &ed50Region) != (req.dst.region == &ed50Region) {
		out.Notes = append(out.Notes, "according to IDEE, transformations between ED50 and ETRS89 use the PENR2009 and BALR2009 grids")
	}
	return out, nil
}
