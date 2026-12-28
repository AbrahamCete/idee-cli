package idee

import (
	"math"
	"strings"
	"testing"
)

func TestParsePointBounds(t *testing.T) {
	tests := []struct {
		name, lat, lon, wantErr string
	}{
		{"madrid", "40.4168", "-3.7038", ""},
		{"exact upper bounds", "45", "6.000", ""},
		{"exact lower bounds", "26.0", "-20", ""},
		{"json exponent near greenwich", "40", "1e-05", ""},
		{"just above 45", "45.00000000000000000001", "0", "outside Spain"},
		{"just below -20", "40", "-20.00000000000000000001", "outside Spain"},
		{"swapped", "-3.7038", "40.4168", "swapped"},
		{"zero zero", "0", "0", "outside Spain"},
		{"blank", "", "0", "empty"},
		{"nan", "NaN", "0", "decimal number"},
		{"infinity", "Inf", "0", "decimal number"},
		{"hex", "0x28", "0", "decimal number"},
		{"fraction", "81/2", "0", "decimal number"},
		{"underscore", "4_0", "0", "decimal number"},
		{"huge exponent", "1e999999999", "0", "decimal number"},
		{"comma decimal", "40,4", "0", "decimal number"},
		{"two signs", "+-40", "0", "decimal number"},
		{"space", " 40", "0", "decimal number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParsePoint(tt.lat, tt.lon)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			wantKind(t, err, "validation")
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseBBox(t *testing.T) {
	b, err := ParseBBox(strings.Split("-3.71, 40.40,-3.68,40.43", ","))
	if err != nil || b != (BBox{-3.71, 40.40, -3.68, 40.43}) {
		t.Fatalf("bbox = %+v, %v", b, err)
	}
	for in, want := range map[string]string{
		"40.40,-3.71,40.43,-3.68":    "swapped",
		"-3.68,40.40,-3.71,40.43":    "lower",
		"-3.71,40.40,-3.71,40.43":    "lower",
		"-3.71,40.40,-3.68":          "four numbers",
		"-3.71,40.40,-3.68,46":       "outside Spain",
		"-3.71,40.40,-3.68,x":        "decimal number",
		"-3.71,40.40,-3.68,40.43,50": "four numbers",
	} {
		if _, err := ParseBBox(strings.Split(in, ",")); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want %q", in, err, want)
		}
	}
}

const wgs84B = wgs84A * (1 - wgs84F)

// geodesic returns the WGS 84 ellipsoidal distance in metres (Vincenty inverse). Spain's
// extent is far from the antipodal region where the iteration may fail to converge.
func geodesic(a, b Point) float64 {
	if a == b {
		return 0
	}
	u1 := math.Atan((1 - wgs84F) * math.Tan(radians(a.Lat)))
	u2 := math.Atan((1 - wgs84F) * math.Tan(radians(b.Lat)))
	l := radians(b.Lon - a.Lon)
	sinU1, cosU1 := math.Sincos(u1)
	sinU2, cosU2 := math.Sincos(u2)
	lambda := l
	var sinSigma, cosSigma, sigma, cosSqAlpha, cos2SigmaM float64
	for i := 0; i < 100; i++ {
		sinL, cosL := math.Sincos(lambda)
		sinSigma = math.Hypot(cosU2*sinL, cosU1*sinU2-sinU1*cosU2*cosL)
		if sinSigma == 0 {
			return 0
		}
		cosSigma = sinU1*sinU2 + cosU1*cosU2*cosL
		sigma = math.Atan2(sinSigma, cosSigma)
		sinAlpha := cosU1 * cosU2 * sinL / sinSigma
		cosSqAlpha = 1 - sinAlpha*sinAlpha
		cos2SigmaM = 0
		if cosSqAlpha != 0 {
			cos2SigmaM = cosSigma - 2*sinU1*sinU2/cosSqAlpha
		}
		c := wgs84F / 16 * cosSqAlpha * (4 + wgs84F*(4-3*cosSqAlpha))
		prev := lambda
		lambda = l + (1-c)*wgs84F*sinAlpha*(sigma+c*sinSigma*(cos2SigmaM+c*cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)))
		if math.Abs(lambda-prev) < 1e-13 {
			break
		}
	}
	uSq := cosSqAlpha * (wgs84A*wgs84A - wgs84B*wgs84B) / (wgs84B * wgs84B)
	bigA := 1 + uSq/16384*(4096+uSq*(-768+uSq*(320-175*uSq)))
	bigB := uSq / 1024 * (256 + uSq*(-128+uSq*(74-47*uSq)))
	dSigma := bigB * sinSigma * (cos2SigmaM + bigB/4*(cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)-
		bigB/6*cos2SigmaM*(-3+4*sinSigma*sinSigma)*(-3+4*cos2SigmaM*cos2SigmaM)))
	return wgs84B * bigA * (sigma - dSigma)
}

// destination solves the direct problem on a sphere of the given radius.
func destination(p Point, bearing, dist, radius float64) Point {
	d, la, lo := dist/radius, radians(p.Lat), radians(p.Lon)
	lat := math.Asin(math.Sin(la)*math.Cos(d) + math.Cos(la)*math.Sin(d)*math.Cos(bearing))
	lon := lo + math.Atan2(math.Sin(bearing)*math.Sin(d)*math.Cos(la), math.Cos(d)-math.Sin(la)*math.Sin(lat))
	return Point{degrees(lat), degrees(lon)}
}

func TestRadiusBBoxNeverUndershoots(t *testing.T) {
	for _, lat := range []float64{26, 28.1, 36, 40.4168, 43.7, 45} {
		for _, r := range []float64{1, 50, 2000, 50000, 100000} {
			p := Point{lat, -3.7038}
			b := radiusBBox(p, r)
			for deg := 0; deg < 360; deg++ {
				q := destination(p, radians(float64(deg)), r, earthMeanRadius)
				if q.Lat < b.MinLat || q.Lat > b.MaxLat || q.Lon < b.MinLon || q.Lon > b.MaxLon {
					t.Fatalf("lat %v r %v bearing %d: %v is outside %v", lat, r, deg, q, b)
				}
			}
			// Every edge midpoint must be at least r away on the ellipsoid too.
			for _, e := range []Point{{b.MinLat, p.Lon}, {b.MaxLat, p.Lon}, {p.Lat, b.MinLon}, {p.Lat, b.MaxLon}} {
				if d := geodesic(p, e); d < r {
					t.Fatalf("lat %v r %v: edge %v is only %v m away", lat, r, e, d)
				}
			}
		}
	}
}

func TestDistances(t *testing.T) {
	if d := Haversine(Point{40, 0}, Point{41, 0}); math.Abs(d-111195.0797) > 0.01 {
		t.Errorf("Haversine = %v", d)
	}
	// IDEE itself reports 1110.4 m and 848.7 m for these legs, which checks the test helper.
	if d := geodesic(Point{40.42, -3.70}, Point{40.43, -3.70}); math.Abs(d-1110.4) > 0.06 {
		t.Errorf("meridian geodesic = %v", d)
	}
	if d := geodesic(Point{40.42, -3.70}, Point{40.42, -3.69}); math.Abs(d-848.7) > 0.06 {
		t.Errorf("parallel geodesic = %v", d)
	}
	if d := geodesic(sol, sol); d != 0 {
		t.Errorf("zero geodesic = %v", d)
	}
}

func mustGeometry(t *testing.T, kind, coords string) *geometry {
	t.Helper()
	g, err := parseGeometry(kind, []byte(coords))
	if err != nil {
		t.Fatalf("%s %s: %v", kind, coords, err)
	}
	return g
}

func TestGeometryDistance(t *testing.T) {
	square := `[[[-4,40],[-3,40],[-3,41],[-4,41],[-4,40]],[[-3.6,40.4],[-3.4,40.4],[-3.4,40.6],[-3.6,40.6],[-3.6,40.4]]]`
	poly := mustGeometry(t, "Polygon", square)
	if d := poly.distance(Point{40.2, -3.8}); d != 0 {
		t.Errorf("inside polygon = %v, want 0", d)
	}
	if d := poly.distance(Point{40.5, -3.5}); d < 8000 || d > 8700 {
		t.Errorf("inside hole = %v, want the distance to the hole edge", d)
	}
	if d := poly.distance(Point{39.9, -3.5}); math.Abs(d-Haversine(Point{39.9, -3.5}, Point{40, -3.5})) > 0.01 {
		t.Errorf("below polygon = %v", d)
	}
	multi := mustGeometry(t, "MultiPolygon", "["+square+"]")
	if d := multi.distance(Point{40.2, -3.8}); d != 0 {
		t.Errorf("inside multipolygon = %v", d)
	}
	// The nearest place is the middle of the segment, far from both vertices.
	line := mustGeometry(t, "LineString", `[[-4,40],[-3,40]]`)
	if d := line.distance(Point{40.01, -3.5}); math.Abs(d-1111.95) > 0.1 {
		t.Errorf("segment distance = %v", d)
	}
	if d := mustGeometry(t, "MultiPoint", `[[-4,40],[-3.5,40.01]]`).distance(Point{40.01, -3.5}); d != 0 {
		t.Errorf("multipoint distance = %v", d)
	}
}

func TestParseGeometryRejectsFabrication(t *testing.T) {
	for _, tt := range []struct{ kind, coords string }{
		{"Point", `[null,null]`}, {"Point", `[]`}, {"Point", `[1]`}, {"Point", `["1","2"]`}, {"Point", `[1,2,3,4]`},
		{"Point", `[1,null]`}, {"Point", `[[1,2]]`}, {"Point", `{}`}, {"Point", `[1e999,2]`},
		{"LineString", `[[1,2]]`}, {"LineString", `[1,2]`}, {"LineString", `[]`}, {"MultiPoint", `[]`},
		{"Polygon", `[]`}, {"Polygon", `[[[0,0],[1,0],[1,1]]]`}, {"Polygon", `[[[0,0],[1,0],[1,1],[0,1]]]`},
		{"GeometryCollection", `[]`}, {"", `[1,2]`},
	} {
		if g, err := parseGeometry(tt.kind, []byte(tt.coords)); err == nil {
			t.Errorf("%s %s accepted: %+v", tt.kind, tt.coords, g)
		}
	}
}
