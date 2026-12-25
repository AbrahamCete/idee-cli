package idee

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode"

	"github.com/AbrahamCete/idee-cli/internal/jsonx"
)

// Search kinds, as named by the CLI and the MCP tools.
const (
	KindStations    = "stations"
	KindMarkerposts = "markerposts"
	KindPorts       = "ports"
	KindAerodromes  = "aerodromes"
	KindRoads       = "roads"
	KindDams        = "dams"
	KindWetlands    = "wetlands"
)

const maxRadiusM = 100000

// Plausible dam dimensions in metres. IDEE fills unknown crest elevations with values such as
// 0, 9000, 9999, and 99999, while Spain's highest summit is 3,715 m.
const (
	maxCrestElevationM = 3800
	maxCrestLengthM    = 100000
)

type collection struct {
	kind  string
	id    string
	title string
	scope string
	// pageSize keeps each response far below the body cap; wetland polygons are very large.
	pageSize int
	// maxCandidates bounds how many rows a radius or name query may fetch before ranking.
	maxCandidates int
	maxRadius     float64
	// maxSpan bounds each side of a bbox in degrees; 0 means unbounded.
	maxSpan float64
	// needsArea is set for collections too large to query without a spatial bound.
	needsArea bool
	hasName   bool
	fill      func(p props, f *Feature)
}

// collections is the strict allowlist. "address" and flood coverages are never exposed.
var collections = []collection{
	{kind: KindStations, id: "railwaystationnode", title: "Railway stations", scope: "optional name, code, bbox, or radius",
		pageSize: 1000, maxCandidates: 4000, maxRadius: maxRadiusM, hasName: true, fill: fillStation},
	{kind: KindMarkerposts, id: "markerpost", title: "Road and railway kilometre posts", scope: "requires bbox, radius, kilometre, or route id",
		pageSize: 1000, maxCandidates: 10000, maxRadius: 50000, maxSpan: 2, needsArea: true, fill: fillMarkerpost},
	{kind: KindPorts, id: "portnode", title: "Ports", scope: "optional name, bbox, or radius",
		pageSize: 1000, maxCandidates: 4000, maxRadius: maxRadiusM, hasName: true, fill: fillPort},
	{kind: KindAerodromes, id: "aerodromenode", title: "Aerodromes and heliports", scope: "optional name, IATA, ICAO, bbox, or radius",
		pageSize: 1000, maxCandidates: 4000, maxRadius: maxRadiusM, hasName: true, fill: fillAerodrome},
	{kind: KindRoads, id: "roadlink", title: "Road links", scope: "requires a small bbox or radius",
		pageSize: 1000, maxCandidates: 10000, maxRadius: 2000, maxSpan: 0.1, needsArea: true, fill: fillRoad},
	{kind: KindDams, id: "damorweir", title: "Dams and weirs", scope: "optional name, bbox, or radius",
		pageSize: 500, maxCandidates: 5000, maxRadius: maxRadiusM, hasName: true, fill: fillDam},
	{kind: KindWetlands, id: "wetland", title: "Wetlands", scope: "optional name, bbox, or radius",
		pageSize: 20, maxCandidates: 300, maxRadius: maxRadiusM, hasName: true, fill: fillWetland},
}

func findCollection(kind string) (*collection, error) {
	for i := range collections {
		if collections[i].kind == kind {
			return &collections[i], nil
		}
	}
	kinds := make([]string, len(collections))
	for i, c := range collections {
		kinds[i] = c.kind
	}
	return nil, invalidf("unknown kind; use one of %s", strings.Join(kinds, ", "))
}

// props reads feature properties and remembers the first type mismatch.
type props struct {
	m   map[string]json.RawMessage
	err *error
}

func (p props) raw(key string) ([]byte, bool) {
	v, ok := p.m[key]
	if !ok || jsonx.IsNull(v) {
		return nil, false
	}
	return jsonx.TrimWS(v), true
}

func (p props) fail(key string) {
	if *p.err == nil {
		*p.err = fmt.Errorf("unexpected type for property %q", key)
	}
}

func (p props) str(key string) *string {
	v, ok := p.raw(key)
	if !ok {
		return nil
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		p.fail(key)
		return nil
	}
	if s = strings.TrimSpace(s); s == "" {
		return nil
	}
	return &s
}

// code shortens an INSPIRE codelist URL to its value.
func (p props) code(key string) *string {
	s := p.str(key)
	if s == nil {
		return nil
	}
	out := *s
	if strings.HasPrefix(out, "http://") || strings.HasPrefix(out, "https://") {
		out = out[strings.LastIndexByte(out, '/')+1:]
		if out == "" {
			return nil
		}
	}
	return &out
}

func (p props) integer(key string) *int64 {
	v, ok := p.raw(key)
	if !ok {
		return nil
	}
	n, err := jsonx.ParseIntegralJSONInt64(v)
	if err != nil {
		p.fail(key)
		return nil
	}
	return &n
}

// float reads a number and drops the -999 and -9999 "unknown" sentinels IDEE stores.
func (p props) float(key string) *float64 {
	v, ok := p.raw(key)
	if !ok {
		return nil
	}
	var f float64
	if v[0] == '"' || json.Unmarshal(v, &f) != nil {
		p.fail(key)
		return nil
	}
	if f == -999 || f == -9999 {
		return nil
	}
	return &f
}

// boolean accepts JSON booleans and the "true"/"false" strings used by road links.
func (p props) boolean(key string) *bool {
	v, ok := p.raw(key)
	if !ok {
		return nil
	}
	out := false
	switch string(v) {
	case "true", `"true"`:
		out = true
	case "false", `"false"`:
	default:
		p.fail(key)
		return nil
	}
	return &out
}

func fillStation(p props, f *Feature) {
	f.StationCode, f.Platforms = p.str("stationcode"), p.integer("n_andenes")
	f.Use, f.NodeType = p.str("use"), p.code("formofnode")
}

func fillMarkerpost(p props, f *Feature) {
	f.Km, f.RouteID, f.LinkID = p.integer("numero"), p.str("localid_vial"), p.str("localid_tramo")
	f.Direction = p.code("sentidopk")
	if f.RouteID != nil {
		for prefix, network := range map[string]string{prefixRoad: NetworkRoad, prefixRail: NetworkRail} {
			if strings.HasPrefix(*f.RouteID, prefix) {
				n := network
				f.Network = &n
			}
		}
	}
}

func fillPort(p props, f *Feature) {
	if f.Status = p.code("currentstatus"); f.Status == nil {
		f.Status = p.code("estadofis")
	}
}

func fillAerodrome(p props, f *Feature) {
	f.IATA, f.ICAO = p.str("cod_iata"), p.str("cod_icao")
	f.Type, f.Category, f.Status = p.code("aerodrometype"), p.code("aerodromecategory"), p.code("currentstatus")
	f.Altitude, f.AltitudeUnit = p.float("altitude"), p.str("altitude_uom")
}

func fillRoad(p props, f *Feature) {
	f.Surface, f.FormOfWay, f.FunctionalClass = p.code("surfacecategory"), p.code("formofway_href"), p.code("functionalclass")
	f.Lanes, f.Fictitious = p.integer("numberoflanes"), p.boolean("fictitious")
}

func fillDam(p props, f *Feature) {
	f.RiverBasinDistrict, f.Material = p.str("id_demarcd"), p.str("materiald")
	crest := func(key string, highest float64) *float64 {
		v := p.float(key)
		if v != nil && (*v <= 0 || *v > highest) {
			f.crestOmitted = true
			return nil
		}
		return v
	}
	f.CrestElevationM, f.CrestLengthM = crest("z_coron", maxCrestElevationM), crest("long_coron", maxCrestLengthM)
	f.Type = p.str("tipo_presad")
	if f.Status = p.code("condicion"); f.Status == nil {
		f.Status = p.str("condiciond")
	}
}

func fillWetland(p props, f *Feature) {
	f.RiverBasinDistrict, f.Type, f.Tidal = p.str("id_demarcd"), p.str("tipo"), p.boolean("marea")
	if a := p.float("area"); a != nil && *a > 0 && !math.IsInf(*a, 0) {
		f.AreaM2 = a
	}
}

// foldText lowercases s and removes Spanish and co-official accents for name matching. It
// also drops combining marks, so composed and decomposed Unicode names fold alike.
func foldText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, accentFolder.Replace(strings.ToLower(s)))
}

var accentFolder = strings.NewReplacer(
	"á", "a", "à", "a", "ä", "a", "â", "a", "ã", "a", "é", "e", "è", "e", "ë", "e", "ê", "e",
	"í", "i", "ì", "i", "ï", "i", "î", "i", "ó", "o", "ò", "o", "ö", "o", "ô", "o", "õ", "o",
	"ú", "u", "ù", "u", "ü", "u", "û", "u", "ñ", "n", "ç", "c",
)

// namePattern builds the server-side prefilter for a folded name. IDEE's ILIKE is accent
// sensitive and its CQL parser rejects escaped quotes, so every letter that may carry an
// accent and every symbol becomes the single-character wildcard. The exact match is then
// decided locally on the folded name. The result can never contain a quote or a wildcard
// chosen by the user.
func namePattern(folded string) string {
	var b strings.Builder
	b.WriteByte('%')
	for _, r := range folded {
		if (r >= 'b' && r <= 'z' && !strings.ContainsRune("eiounc", r)) || (r >= '0' && r <= '9') || r == ' ' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	b.WriteByte('%')
	return b.String()
}
