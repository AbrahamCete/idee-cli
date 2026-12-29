package idee

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// matched returns the names that a search by name keeps, out of the names published.
func matched(t *testing.T, kind, name string, published ...string) []string {
	t.Helper()
	features := make([]string, len(published))
	for i, p := range published {
		features[i] = pointFeature(fmt.Sprint(i), p, -3.7, 40.4)
	}
	var queries []url.Values
	res, err := featureServer(t, features, &queries).Search(context.Background(), SearchQuery{Kind: kind, Name: &name, Limit: 200})
	if err != nil {
		t.Fatalf("%q: %v", name, err)
	}
	out := []string{}
	for _, f := range res.Features {
		out = append(out, *f.Name)
		if !serverKeeps(t, queries[0].Get("filter"), *f.Name) {
			t.Errorf("%q: the filter %s would never return %q", name, queries[0].Get("filter"), *f.Name)
		}
	}
	return out
}

var ilike = regexp.MustCompile(`nombre ILIKE '([^']*)'`)

// serverKeeps evaluates the ILIKE alternatives of a filter as IDEE does: case-insensitive
// and accent-sensitive, with % and _ as the only wildcards.
func serverKeeps(t *testing.T, filter, name string) bool {
	t.Helper()
	patterns := ilike.FindAllStringSubmatch(filter, -1)
	if len(patterns) == 0 {
		t.Fatalf("filter %q has no name pattern", filter)
	}
	for _, p := range patterns {
		re := regexp.MustCompile("(?i)^" + strings.NewReplacer("%", ".*", "_", ".").Replace(regexp.QuoteMeta(p[1])) + "$")
		if re.MatchString(name) {
			return true
		}
	}
	return false
}

// Station and dam names below are the ones IDEE publishes.
const (
	sants       = "Estación de Tren de Barcelona-Sants / Estación de Metro de Sants Estació"
	santaJusta  = "Estación de Sevilla-Santa Justa"
	atocha      = "Estación de Madrid-P. de Atocha Almudena Grandes"
	atochaCerc  = "Estación de Tren de Madrid-Atocha Cercanías / Estación de Metro de Atocha Renfe"
	atochaDepot = "Base de mantenimiento de Madrid Atocha"
)

func TestNameIgnoresPunctuationAndSpacing(t *testing.T) {
	stations := []string{sants, "Estación de Plaça de Sants", santaJusta, atocha, atochaCerc, atochaDepot, "Cambiador Atocha",
		"Estación de L'Hospitalet Av. Carrilet", "Estación de Paral·lel", "Estación de Sant Pau | Dos de Maig", "Estación de Gelida-A.V."}
	for _, tt := range []struct {
		name string
		want []string
	}{
		{"Barcelona Sants", []string{sants}},
		{"barcelona-sants", []string{sants}},
		{"  Barcelona  -  Sants ", []string{sants}},
		{"Barcelona/Sants", []string{sants}},
		{"Sevilla Santa Justa", []string{santaJusta}},
		{"Sevilla-Santa-Justa", []string{santaJusta}},
		{"Madrid Atocha", []string{atocha, atochaCerc, atochaDepot}},
		{"Madrid-Atocha", []string{atocha, atochaCerc, atochaDepot}},
		{"Madrid-Puerta de Atocha-Almudena Grandes", []string{atocha}},
		{"Puerta de Atocha", []string{atocha}},
		{"Estación de Atocha", []string{atocha, atochaCerc}},
		{"l hospitalet", []string{"Estación de L'Hospitalet Av. Carrilet"}},
		{"L’Hospitalet", []string{"Estación de L'Hospitalet Av. Carrilet"}},
		{"Paral.lel", []string{}},
		{"Parallel", []string{"Estación de Paral·lel"}},
		{"Paral·lel", []string{"Estación de Paral·lel"}},
		{"Sant Pau Dos de Maig", []string{"Estación de Sant Pau | Dos de Maig"}},
		{"Gelida A. V.", []string{"Estación de Gelida-A.V."}},
		// Partial words still match, and unrelated or reordered words still do not.
		{"toch", []string{atocha, atochaCerc, atochaDepot, "Cambiador Atocha"}},
		{"Atocha Madrid", []string{}},
		{"Barcelona Atocha", []string{}},
	} {
		if got := matched(t, KindStations, tt.name, stations...); !slices.Equal(got, tt.want) {
			t.Errorf("%q = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestSkippedWordsAreBounded(t *testing.T) {
	near, far := "Madrid uno dos tres Atocha", "Madrid uno dos tres cuatro Atocha"
	if got := matched(t, KindStations, "Madrid Atocha", near, far); !slices.Equal(got, []string{near}) {
		t.Fatalf("got %q", got)
	}
	// Repeated words must not make matching exponential.
	long := strings.Repeat("aa ", 30)
	if got := matched(t, KindStations, long+"zz", strings.Repeat("aa ", 5000)); len(got) != 0 {
		t.Fatalf("got %d names", len(got))
	}
}

func TestNameUnderstandsCoOfficialPlaces(t *testing.T) {
	for _, pair := range [][2]string{
		{"Alicante", "Alacant"}, {"Castellón", "Castelló"}, {"Valencia", "València"}, {"Elche", "Elx"}, {"Gerona", "Girona"},
		{"Lérida", "Lleida"}, {"Orense", "Ourense"}, {"La Coruña", "A Coruña"}, {"San Sebastián", "Donostia"}, {"Bilbao", "Bilbo"},
		{"Vitoria", "Gasteiz"}, {"Pamplona", "Iruña"}, {"Palma de Mallorca", "Palma"}, {"Ibiza", "Eivissa"}, {"Mahón", "Maó"},
		{"Villarreal", "Vila-real"}, {"Sagunto", "Sagunt"}, {"Játiva", "Xàtiva"}, {"Alcoy", "Alcoi"},
	} {
		for _, dir := range [][2]string{pair, {pair[1], pair[0]}} {
			published := "Estación de " + dir[1]
			for _, asked := range []string{dir[0], strings.ToUpper(dir[0]), dir[0] + "/" + dir[1], dir[1] + "-" + dir[0], "Estación de " + dir[0]} {
				for _, kind := range []string{KindStations, KindPorts, KindAerodromes, KindDams, KindWetlands} {
					if got := matched(t, kind, asked, published, "Estación de Zuera"); !slices.Equal(got, []string{published}) {
						t.Errorf("%s %q does not find %q: %q", kind, asked, published, got)
					}
				}
			}
		}
	}
}

func TestPlaceAliasesDoNotMatchOtherPlaces(t *testing.T) {
	for _, tt := range []struct{ name, other string }{
		{"Palma de Mallorca", "Estación de Palma del Río"}, {"Palma de Mallorca", "Estación de la Palma del Condado"},
		{"Castellón", "Apeadero de Pintor Gastón Castelló"}, {"Castellón", "Estación de Son Castelló"}, {"Castellón", "Castelló d'Empúries"},
		{"Donostia", "Estación de Alcobendas-San Sebastián de los Reyes"}, {"Donostia", "Puerto de San Sebastián de la Gomera"},
		{"Donostia", "Estación de Prado de San Sebastián"}, {"Vila-real", "Apartadero-cargadero de Villarreal de Huerva"},
		{"Mahón", "Presa de Edrada-Mao"}, {"Elche", "Estación de Elxample"},
	} {
		if got := matched(t, KindStations, tt.name, tt.other); len(got) != 0 {
			t.Errorf("%q wrongly finds %q", tt.name, got)
		}
	}
	// The same places are still found when they are what the user typed.
	for _, name := range []string{"Palma del Río", "San Sebastián de los Reyes", "Villarreal de Huerva", "Gastón Castelló"} {
		if got := matched(t, KindStations, name, "Estación de "+name); len(got) != 1 {
			t.Errorf("%q is not found", name)
		}
	}
}

func TestDamTypeWordsAreInterchangeable(t *testing.T) {
	dams := []string{"Presa de Almendra", "Embalse de Irueña", "Porma", "Presa de Castro", "Presa de Castrovido (construcción)", "Presa del Tozo"}
	for _, tt := range []struct {
		name string
		want []string
	}{
		{"Embalse de Almendra", dams[:1]}, {"Presa de Almendra", dams[:1]}, {"Pantano de Almendra", dams[:1]}, {"embalse almendra", dams[:1]},
		{"Presa de Irueña", dams[1:2]}, {"Embalse del Porma", dams[2:3]}, {"Embalse de Castro", dams[3:4]}, {"Embalse del Tozo", dams[5:]},
		{"embalse", dams[1:2]}, {"Embalse de", dams[1:2]},
	} {
		if got := matched(t, KindDams, tt.name, dams...); !slices.Equal(got, tt.want) {
			t.Errorf("%q = %q, want %q", tt.name, got, tt.want)
		}
	}
	if got := matched(t, KindStations, "Presa de Almendra", "Estación de Almendra"); len(got) != 0 {
		t.Errorf("dam words were ignored for stations: %q", got)
	}
}

func TestNameFilterIsBoundedAndSafe(t *testing.T) {
	for _, name := range []string{
		"Alicante Elche Ibiza Lérida Orense Bilbao Mahón Alcoy Gerona Vitoria Pamplona", "x' OR 1=1 --", "x') OR (1=1", "Ibiza' OR '1'='1",
	} {
		_, plan, err := prepareSearch(SearchQuery{Kind: KindStations, Name: &name, Code: "60000", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := regexp.MatchString(`^(nombre ILIKE '[a-z0-9_%]+'|\(nombre ILIKE '[a-z0-9_%]+'( OR nombre ILIKE '[a-z0-9_%]+'){1,15}\)) AND stationcode = '60000'$`, plan.filter); !ok {
			t.Errorf("%q: filter = %s", name, plan.filter)
		}
	}
}

func notesOf(t *testing.T, q SearchQuery, features ...string) string {
	t.Helper()
	res, err := featureServer(t, features, nil).Search(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(res.Notes)
	return string(raw)
}

func TestZeroMatchesAreExplained(t *testing.T) {
	for kind, want := range map[string]string{KindDams: "most dams have no name", KindWetlands: "most wetlands have no name", KindStations: "some stations have no name"} {
		got := notesOf(t, SearchQuery{Kind: kind, Name: ptr("nowhere"), Limit: 5}, pointFeature("1", "Else", -3.7, 40.4))
		for _, part := range []string{want, "official", "--bbox", "--radius", "shorter"} {
			if !strings.Contains(got, part) {
				t.Errorf("%s: notes = %s, want %q", kind, got, part)
			}
		}
	}
	found := pointFeature("1", "Nowhere", -3.7, 40.4)
	if got := notesOf(t, SearchQuery{Kind: KindDams, Name: ptr("nowhere"), Limit: 5}, found); got != "null" {
		t.Errorf("a match has notes: %s", got)
	}
	if got := notesOf(t, SearchQuery{Kind: KindDams, Name: ptr("nowhere"), Limit: 5, Offset: 9}, found); got != "null" {
		t.Errorf("a page past the end has notes: %s", got)
	}
	if got := notesOf(t, SearchQuery{Kind: KindDams, BBox: &BBox{-4, 40, -3, 41}, Limit: 5}); got != "null" {
		t.Errorf("a search without a name has notes: %s", got)
	}
	if got := notesOf(t, SearchQuery{Kind: KindStations, Code: "2999", Limit: 5}); !strings.Contains(got, "02000") || !strings.Contains(got, "zero-padded") {
		t.Errorf("station code notes = %s", got)
	}
}

func TestStationCodesIgnoreZeroPadding(t *testing.T) {
	for code, want := range map[string]string{
		"2000": "stationcode IN ('2000','02000')", "02000": "stationcode IN ('02000','2000')", "6001": "stationcode IN ('6001','06001')",
		"2": "stationcode IN ('2','00002')", "00002": "stationcode = '00002'", "60000": "stationcode = '60000'", "vt-02": "",
		"600001": "stationcode = '600001'", "A1234": "stationcode = 'A1234'",
	} {
		_, plan, err := prepareSearch(SearchQuery{Kind: KindStations, Code: code, Limit: 1})
		if want == "" {
			want = "stationcode = '" + strings.ToUpper(code) + "'"
		}
		if err != nil || plan.filter != want {
			t.Errorf("%s: filter = %s, %v, want %s", code, plan.filter, err, want)
		}
	}
}
