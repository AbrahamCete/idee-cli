package idee

import (
	"bytes"
	"errors"
	"math"
	"strconv"

	"github.com/AbrahamCete/idee-cli/internal/jsonx"
)

type position struct{ lon, lat, z float64 }

// geometry is a parsed GeoJSON geometry. Each part is a point, a line, or a polygon ring;
// polygons groups ring indexes so holes are honoured.
type geometry struct {
	kind     string
	parts    [][]position
	polygons [][]int
	hasZ     bool
}

var errGeometry = errors.New("malformed GeoJSON geometry")

// coordNode is either a position or a list of child nodes.
type coordNode struct {
	pos  *position
	hasZ bool
	kids []coordNode
}

// geometryDepth maps each supported type to the array depth above its positions.
var geometryDepth = map[string]int{
	"Point": 0, "MultiPoint": 1, "LineString": 1, "MultiLineString": 2, "Polygon": 2, "MultiPolygon": 3,
}

// parseGeometry decodes coordinates strictly. encoding/json turns null array elements into
// 0, which would fabricate a (0, 0) position, so the tokens are read directly instead.
func parseGeometry(kind string, raw []byte) (*geometry, error) {
	depth, ok := geometryDepth[kind]
	if !ok {
		return nil, errGeometry
	}
	raw = jsonx.TrimWS(raw)
	node, rest, err := parseCoords(raw, depth)
	if err != nil {
		return nil, err
	}
	if len(jsonx.TrimWS(rest)) != 0 {
		return nil, errGeometry
	}
	g := &geometry{kind: kind, hasZ: true}
	addPart := func(nodes []coordNode, minLen int) error {
		if len(nodes) < minLen {
			return errGeometry
		}
		part := make([]position, len(nodes))
		for i, n := range nodes {
			part[i] = *n.pos
			g.hasZ = g.hasZ && n.hasZ
		}
		g.parts = append(g.parts, part)
		return nil
	}
	addPolygon := func(rings []coordNode) error {
		if len(rings) == 0 {
			return errGeometry
		}
		var idx []int
		for _, r := range rings {
			if err := addPart(r.kids, 4); err != nil {
				return err
			}
			ring := g.parts[len(g.parts)-1]
			first, last := ring[0], ring[len(ring)-1]
			if first.lon != last.lon || first.lat != last.lat {
				return errGeometry
			}
			idx = append(idx, len(g.parts)-1)
		}
		g.polygons = append(g.polygons, idx)
		return nil
	}
	switch kind {
	case "Point":
		err = addPart([]coordNode{node}, 1)
	case "MultiPoint":
		for _, n := range node.kids {
			if err = addPart([]coordNode{n}, 1); err != nil {
				break
			}
		}
	case "LineString":
		err = addPart(node.kids, 2)
	case "MultiLineString":
		for _, n := range node.kids {
			if err = addPart(n.kids, 2); err != nil {
				break
			}
		}
	case "Polygon":
		err = addPolygon(node.kids)
	case "MultiPolygon":
		for _, n := range node.kids {
			if err = addPolygon(n.kids); err != nil {
				break
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if len(g.parts) == 0 {
		return nil, errGeometry
	}
	return g, nil
}

// emptyCoordinates reports a "coordinates": [] member, which RFC 7946 section 3.1 lets
// readers treat as a null geometry.
func emptyCoordinates(raw []byte) bool {
	raw = jsonx.TrimWS(raw)
	return len(raw) >= 2 && raw[0] == '[' && raw[len(raw)-1] == ']' && len(jsonx.TrimWS(raw[1:len(raw)-1])) == 0
}

func parseCoords(raw []byte, depth int) (coordNode, []byte, error) {
	fail := func() (coordNode, []byte, error) { return coordNode{}, nil, errGeometry }
	raw = jsonx.TrimWS(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return fail()
	}
	raw = jsonx.TrimWS(raw[1:])
	var node coordNode
	var nums []float64
	if len(raw) > 0 && raw[0] == ']' {
		return fail() // no geometry may hold an empty position, line, ring, or polygon
	}
	for {
		if depth == 0 {
			end := bytes.IndexAny(raw, ", ]\t\r\n")
			if end <= 0 {
				return fail()
			}
			f, err := strconv.ParseFloat(string(raw[:end]), 64)
			if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
				return fail()
			}
			nums = append(nums, f)
			raw = raw[end:]
		} else {
			kid, rest, err := parseCoords(raw, depth-1)
			if err != nil {
				return fail()
			}
			node.kids = append(node.kids, kid)
			raw = rest
		}
		raw = trimLeftWS(raw)
		if len(raw) == 0 {
			return fail()
		}
		if raw[0] == ']' {
			raw = raw[1:]
			break
		}
		if raw[0] != ',' {
			return fail()
		}
		raw = trimLeftWS(raw[1:])
	}
	if depth == 0 {
		if len(nums) != 2 && len(nums) != 3 {
			return fail()
		}
		p := position{lon: nums[0], lat: nums[1]}
		if len(nums) == 3 {
			p.z, node.hasZ = nums[2], true
		}
		node.pos = &p
	}
	return node, raw, nil
}

func trimLeftWS(b []byte) []byte {
	return bytes.TrimLeft(b, " \t\r\n")
}

func (g *geometry) inSpain() bool {
	for _, part := range g.parts {
		for _, p := range part {
			if !inSpain(p.lon, p.lat) {
				return false
			}
		}
	}
	return true
}

func (g *geometry) bbox() []float64 {
	b := []float64{math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)}
	for _, part := range g.parts {
		for _, p := range part {
			b[0], b[1] = math.Min(b[0], p.lon), math.Min(b[1], p.lat)
			b[2], b[3] = math.Max(b[2], p.lon), math.Max(b[3], p.lat)
		}
	}
	return b
}

// distance returns the metres from c to the nearest part of the geometry, and 0 inside a
// polygon. The nearest position on each segment is located on a local plane centred on c;
// the distance to that position is then an exact Haversine distance.
func (g *geometry) distance(c Point) float64 {
	for _, rings := range g.polygons {
		if g.contains(rings, c) {
			return 0
		}
	}
	best := math.Inf(1)
	for _, part := range g.parts {
		if len(part) == 1 {
			best = math.Min(best, Haversine(c, Point{Lat: part[0].lat, Lon: part[0].lon}))
			continue
		}
		for i := 1; i < len(part); i++ {
			best = math.Min(best, Haversine(c, nearestOnSegment(c, part[i-1], part[i])))
		}
	}
	return best
}

func nearestOnSegment(c Point, a, b position) Point {
	k := math.Cos(radians(c.Lat))
	ax, ay := (a.lon-c.Lon)*k, a.lat-c.Lat
	dx, dy := (b.lon-a.lon)*k, b.lat-a.lat
	t := 0.0
	if n := dx*dx + dy*dy; n > 0 {
		t = math.Max(0, math.Min(1, -(ax*dx+ay*dy)/n))
	}
	return Point{Lat: a.lat + t*(b.lat-a.lat), Lon: a.lon + t*(b.lon-a.lon)}
}

// contains applies the even-odd rule across the outer ring and its holes.
func (g *geometry) contains(rings []int, c Point) bool {
	inside := false
	for _, r := range rings {
		ring := g.parts[r]
		for i, j := 0, len(ring)-1; i < len(ring); j, i = i, i+1 {
			a, b := ring[i], ring[j]
			if (a.lat > c.Lat) != (b.lat > c.Lat) &&
				c.Lon < (b.lon-a.lon)*(c.Lat-a.lat)/(b.lat-a.lat)+a.lon {
				inside = !inside
			}
		}
	}
	return inside
}
