package idee

import (
	"slices"
	"strings"
	"unicode"
)

const (
	// maxSkippedWords is how many published words may stand between two searched words, so
	// that "Madrid Atocha" finds "Madrid-P. de Atocha Almudena Grandes".
	maxSkippedWords = 3
	// maxNameVariants bounds the alternatives sent to IDEE for one name.
	maxNameVariants = 8
)

// placeNames groups the folded spellings of one place: Spanish, co-official, and the
// abbreviations IDEE uses. Spellings that differ only in accents need no entry.
var placeNames = [][]string{
	{"alicante", "alacant"},
	{"castellon", "castello"},
	{"valencia"}, // its accented spelling folds alike; listed so "Valencia/València" is one place
	{"elche", "elx"},
	{"alcoy", "alcoi"},
	{"sagunto", "sagunt"},
	{"jativa", "xativa"},
	{"villarreal", "vila real", "villareal"},
	{"villajoyosa", "la vila joiosa"},
	{"calpe", "calp"},
	{"burriana", "borriana"},
	{"vinaroz", "vinaros"},
	{"benicasim", "benicassim"},
	{"alcira", "alzira"},
	{"gerona", "girona"},
	{"lerida", "lleida"},
	{"tarrasa", "terrassa"},
	{"figueras", "figueres"},
	{"san cugat", "sant cugat"},
	{"barcelona", "barna"},
	{"palma de mallorca", "palma"},
	{"ibiza", "eivissa"},
	{"mahon", "mao"},
	{"ciudadela", "ciutadella"},
	{"orense", "ourense"},
	{"la coruna", "a coruna"},
	{"villagarcia", "vilagarcia"},
	{"sangenjo", "sanxenxo"},
	{"san sebastian", "donostia"},
	{"bilbao", "bilbo"},
	{"vitoria", "gasteiz"},
	{"pamplona", "iruna"},
	{"fuenterrabia", "hondarribia"},
	{"renteria", "errenteria"},
	{"zarauz", "zarautz"},
	{"guernica", "gernika"},
	{"lequeitio", "lekeitio"},
	{"mondragon", "arrasate"},
	{"puerta de atocha", "p de atocha"},
}

// otherPlaces lists, for a spelling reached only through placeNames, the published phrases
// where the same words name somewhere else.
var otherPlaces = map[string][]string{
	"palma":         {"la palma", "palma del"},
	"castello":      {"castello d", "gaston castello", "son castello"},
	"mao":           {"edrada mao", "leboreiro mao"},
	"san sebastian": {"san sebastian de", "prado de san sebastian"},
	"villarreal":    {"villarreal de"},
}

// damWords are the type words people and IDEE use interchangeably before a dam's name.
var damWords = []string{"presa", "embalse", "pantano", "encoro"}

// nameVariant is one way to write the searched name.
type nameVariant struct {
	words []string
	// not holds phrases that show a published name is a different place.
	not []string
}

// nameMatcher decides which published names satisfy a search.
type nameMatcher struct {
	query    string
	variants []nameVariant
}

// foldName folds s and turns every run of punctuation, symbols, and spaces into one space.
// The Catalan middle dot joins two letters instead of separating words.
func foldName(s string) string {
	s = strings.NewReplacer("·", "", "ŀ", "l").Replace(foldText(s))
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }), " ")
}

// containsPhrase reports whether phrase appears in s as whole words.
func containsPhrase(s, phrase string) bool {
	return strings.Contains(" "+s+" ", " "+phrase+" ")
}

// newNameMatcher prepares a search for a name already folded by foldName.
func newNameMatcher(kind, folded string) *nameMatcher {
	base := folded
	if kind == KindDams {
		base = withoutDamWord(folded)
	}
	m := &nameMatcher{query: folded, variants: []nameVariant{{words: strings.Fields(base)}}}
	for _, group := range placeNames {
		for _, v := range slices.Clone(m.variants) {
			for _, alt := range v.respell(group, folded) {
				if len(m.variants) == maxNameVariants {
					return m
				}
				m.variants = append(m.variants, alt)
			}
		}
	}
	return m
}

// withoutDamWord drops a leading "embalse de" or similar when a name follows it.
func withoutDamWord(folded string) string {
	words := strings.Fields(folded)
	if !slices.Contains(damWords, words[0]) {
		return folded
	}
	words = words[1:]
	if len(words) > 0 && slices.Contains([]string{"de", "del", "d", "da", "do", "das", "dos"}, words[0]) {
		words = words[1:]
	}
	if rest := strings.Join(words, " "); len(rest) >= 2 {
		return rest
	}
	return folded
}

// respell returns v with the group's place written in each other way. Two spellings side by
// side, as in "Alicante/Alacant", count as one place.
func (v nameVariant) respell(group []string, query string) []nameVariant {
	const mark = "\x00"
	text := " " + strings.Join(v.words, " ") + " "
	original := text
	for _, form := range group {
		// Neighbours share a space, so a second pass is needed to replace both.
		for range 2 {
			text = strings.ReplaceAll(text, " "+form+" ", " "+mark+" ")
		}
	}
	if text == original {
		return nil
	}
	for strings.Contains(text, mark+" "+mark) {
		text = strings.ReplaceAll(text, mark+" "+mark, mark)
	}
	var out []nameVariant
	for _, form := range group {
		spelled := strings.ReplaceAll(text, mark, form)
		if spelled == original {
			continue
		}
		alt := nameVariant{words: strings.Fields(spelled), not: slices.Clone(v.not)}
		for _, phrase := range otherPlaces[form] {
			if !containsPhrase(query, phrase) {
				alt.not = append(alt.not, phrase)
			}
		}
		out = append(out, alt)
	}
	return out
}

// matches reports whether a published name contains the searched text, or every word of one
// of its variants in the same order.
func (m *nameMatcher) matches(published string) bool {
	name := foldName(published)
	if strings.Contains(name, m.query) {
		return true
	}
	words := strings.Fields(name)
	for _, v := range m.variants {
		if inOrder(words, v.words) && !slices.ContainsFunc(v.not, func(phrase string) bool { return containsPhrase(name, phrase) }) {
			return true
		}
	}
	return false
}

// inOrder reports whether want appears in words in order, with at most maxSkippedWords
// other words between two consecutive ones.
func inOrder(words, want []string) bool {
	// reach[i] tells whether the words wanted so far can end at words[i].
	reach := make([]bool, len(words))
	for n, w := range want {
		next, found := make([]bool, len(words)), false
		for i := range words {
			if words[i] != w {
				continue
			}
			ok := n == 0
			for j := max(0, i-1-maxSkippedWords); j < i && !ok; j++ {
				ok = reach[j]
			}
			next[i], found = ok, found || ok
		}
		if !found {
			return false
		}
		reach = next
	}
	return true
}

// filter builds the server-side prefilter, which keeps every name that matches accepts.
func (m *nameMatcher) filter() string {
	parts := make([]string, len(m.variants))
	for i, v := range m.variants {
		parts[i] = "nombre ILIKE '" + namePattern(v.words) + "'"
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

// namePattern builds the ILIKE pattern for folded words. IDEE compares punctuation literally,
// so words are separated by the any-text wildcard. IDEE's ILIKE is also accent sensitive and
// its CQL parser rejects escaped quotes, so every letter that may carry an accent and every
// other character becomes the single-character wildcard. The exact match is then decided
// locally. The result can never contain a quote or a wildcard chosen by the user.
func namePattern(words []string) string {
	var b strings.Builder
	b.WriteByte('%')
	for _, w := range words {
		var last rune
		for _, r := range w {
			if r == 'l' && last == 'l' {
				b.WriteByte('%') // published with a middle dot in names such as "Paral·lel"
			}
			if (r >= 'b' && r <= 'z' && !strings.ContainsRune("eiounc", r)) || (r >= '0' && r <= '9') {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
			last = r
		}
		b.WriteByte('%')
	}
	return b.String()
}

// zeroNameNote explains an empty name search, because most dams have no published name.
func (col *collection) zeroNameNote() string {
	amount := "some"
	if col.kind == KindDams || col.kind == KindWetlands {
		amount = "most"
	}
	note := "no name matched: names are compared with the official or co-official name published in IDEE, and " +
		amount + " " + col.kind + " have no name there; try a shorter name, or search by area with a bbox (--bbox) or a point and radius (--lat, --lon, --radius)"
	if col.kind == KindDams {
		note += "; IDEE usually calls a dam \"Presa de ...\", even when its reservoir is better known"
	}
	return note
}

const zeroCodeNote = "no station has this code: most IDEE station codes have five digits and are zero-padded, such as 02000; some stations have no code, so also try a name or an area"

// stationCodes lists the ways IDEE may publish a numeric code: most are zero-padded to five
// digits, but a few four-digit ones are not.
func stationCodes(code string) []string {
	out := []string{code}
	if strings.Trim(code, "0123456789") != "" {
		return out
	}
	if len(code) < 5 {
		return append(out, strings.Repeat("0", 5-len(code))+code)
	}
	if len(code) == 5 && code[0] == '0' && code[1] != '0' {
		return append(out, code[1:])
	}
	return out
}
