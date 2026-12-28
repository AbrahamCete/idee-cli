package idee

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/AbrahamCete/idee-cli/internal/safe"
)

const (
	wgs84A = 6378137.0
	wgs84F = 1 / 298.257223563
	// earthMeanRadius is the IUGG mean radius used for Haversine distances.
	earthMeanRadius = 6371008.8
	// minCurvatureRadius is the smallest WGS 84 radius of curvature, a(1-e²), reached by
	// the meridian at the equator. Dividing by it yields the largest possible angle.
	minCurvatureRadius = wgs84A * (1 - wgs84F) * (1 - wgs84F)

	maxNumberText = 64
	bboxDecimals  = 1e7
)

// Spain bounds, covering the mainland, the Balearic and Canary Islands, Ceuta, and Melilla.
var (
	minLat, maxLat = big.NewRat(26, 1), big.NewRat(45, 1)
	minLon, maxLon = big.NewRat(-20, 1), big.NewRat(6, 1)
)

const (
	spainMinLat, spainMaxLat = 26.0, 45.0
	spainMinLon, spainMaxLon = -20.0, 6.0
)

// Point is a validated WGS 84 position.
type Point struct{ Lat, Lon float64 }

// BBox is a validated CRS84 bounding box.
type BBox struct{ MinLon, MinLat, MaxLon, MaxLat float64 }

func (b BBox) slice() []float64 { return []float64{b.MinLon, b.MinLat, b.MaxLon, b.MaxLat} }

func (b BBox) query() string {
	return formatFloat(b.MinLon) + "," + formatFloat(b.MinLat) + "," + formatFloat(b.MaxLon) + "," + formatFloat(b.MaxLat)
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func invalidf(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// parseRat parses a decimal number exactly. It accepts an optional small exponent, as
// JSON encoders emit for values such as 1e-05, and rejects fractions, hex, and names.
func parseRat(name, text string) (*big.Rat, error) {
	if text == "" {
		return nil, invalidf("%s must not be empty", name)
	}
	if len(text) > maxNumberText {
		return nil, invalidf("%s is too long", name)
	}
	bad := func() error { return invalidf("%s must be a decimal number, got %s", name, safe.QuoteInput(text)) }
	mantissa, exponent := text, ""
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		mantissa, exponent = text[:i], text[i+1:]
		if e, err := strconv.Atoi(exponent); err != nil || e < -30 || e > 30 {
			return nil, bad()
		}
	}
	mantissa = strings.TrimPrefix(strings.TrimPrefix(mantissa, "+"), "-")
	digits, dots := 0, 0
	for _, r := range mantissa {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.':
			dots++
		default:
			return nil, bad()
		}
	}
	if digits == 0 || dots > 1 {
		return nil, bad()
	}
	v, ok := new(big.Rat).SetString(text)
	if !ok {
		return nil, bad()
	}
	return v, nil
}

func within(v, lo, hi *big.Rat) bool { return v.Cmp(lo) >= 0 && v.Cmp(hi) <= 0 }

// ParsePoint validates decimal latitude and longitude text exactly against Spain's bounds.
func ParsePoint(latText, lonText string) (Point, error) {
	lat, err := parseRat("latitude", latText)
	if err != nil {
		return Point{}, err
	}
	lon, err := parseRat("longitude", lonText)
	if err != nil {
		return Point{}, err
	}
	if !within(lat, minLat, maxLat) || !within(lon, minLon, maxLon) {
		if within(lon, minLat, maxLat) && within(lat, minLon, maxLon) {
			return Point{}, invalidf("coordinates look swapped: latitude must be within [26, 45] and longitude within [-20, 6]; try latitude %s and longitude %s", lonText, latText)
		}
		return Point{}, invalidf("coordinates are outside Spain: latitude must be within [26, 45] and longitude within [-20, 6]")
	}
	la, _ := lat.Float64()
	lo, _ := lon.Float64()
	return Point{Lat: la, Lon: lo}, nil
}

// ParseBBox validates four decimal texts in minlon, minlat, maxlon, maxlat order.
func ParseBBox(parts []string) (BBox, error) {
	if len(parts) != 4 {
		return BBox{}, invalidf("bbox must have exactly four numbers: minlon,minlat,maxlon,maxlat")
	}
	names := [4]string{"bbox minlon", "bbox minlat", "bbox maxlon", "bbox maxlat"}
	var v [4]*big.Rat
	for i, p := range parts {
		r, err := parseRat(names[i], strings.TrimSpace(p))
		if err != nil {
			return BBox{}, err
		}
		v[i] = r
	}
	inOrder := func(lon1, lat1, lon2, lat2 *big.Rat) bool {
		return within(lon1, minLon, maxLon) && within(lon2, minLon, maxLon) && within(lat1, minLat, maxLat) && within(lat2, minLat, maxLat)
	}
	if !inOrder(v[0], v[1], v[2], v[3]) {
		if inOrder(v[1], v[0], v[3], v[2]) {
			return BBox{}, invalidf("bbox coordinates look swapped: the order is minlon,minlat,maxlon,maxlat")
		}
		return BBox{}, invalidf("bbox is outside Spain: longitudes must be within [-20, 6] and latitudes within [26, 45]")
	}
	if v[0].Cmp(v[2]) >= 0 || v[1].Cmp(v[3]) >= 0 {
		return BBox{}, invalidf("bbox minimums must be lower than its maximums (minlon,minlat,maxlon,maxlat)")
	}
	var f [4]float64
	for i := range v {
		f[i], _ = v[i].Float64()
	}
	return BBox{f[0], f[1], f[2], f[3]}, nil
}

// ParseRadius validates a radius in metres.
func ParseRadius(text string) (float64, error) {
	r, err := parseRat("radius", text)
	if err != nil {
		return 0, err
	}
	if r.Cmp(big.NewRat(1, 1)) < 0 || r.Cmp(big.NewRat(maxRadiusM, 1)) > 0 {
		return 0, invalidf("radius must be between 1 and %d metres", maxRadiusM)
	}
	f, _ := r.Float64()
	return f, nil
}

func radians(d float64) float64 { return d * math.Pi / 180 }
func degrees(r float64) float64 { return r * 180 / math.Pi }

// Haversine returns the great-circle distance in metres, without rounding.
func Haversine(a, b Point) float64 {
	sLat := math.Sin(radians(b.Lat-a.Lat) / 2)
	sLon := math.Sin(radians(b.Lon-a.Lon) / 2)
	h := sLat*sLat + math.Cos(radians(a.Lat))*math.Cos(radians(b.Lat))*sLon*sLon
	return 2 * earthMeanRadius * math.Asin(math.Min(1, math.Sqrt(h)))
}

// radiusBBox returns a box that contains every point within radius metres of p, for both
// the WGS 84 ellipsoid and the mean sphere used by Haversine. The angular radius uses the
// smallest ellipsoidal curvature, and each edge rounds outward, so the box never undershoots.
func radiusBBox(p Point, radius float64) BBox {
	delta := radius / minCurvatureRadius
	dLat := degrees(delta)
	dLon := degrees(math.Asin(math.Min(1, math.Sin(delta)/math.Cos(radians(p.Lat)))))
	down := func(v float64) float64 { return (math.Floor(v*bboxDecimals) - 1) / bboxDecimals }
	up := func(v float64) float64 { return (math.Ceil(v*bboxDecimals) + 1) / bboxDecimals }
	return BBox{down(p.Lon - dLon), down(p.Lat - dLat), up(p.Lon + dLon), up(p.Lat + dLat)}
}

func inSpain(lon, lat float64) bool {
	return lat >= spainMinLat && lat <= spainMaxLat && lon >= spainMinLon && lon <= spainMaxLon
}
