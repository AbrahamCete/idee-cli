package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/AbrahamCete/idee-cli/internal/idee"
	"github.com/AbrahamCete/idee-cli/internal/safe"
)

func writeJSON(ctx context.Context, w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return writeBytesContext(ctx, w, safe.WireEscapeJSON(buf.Bytes()))
}

// human accumulates terminal output. Every string argument is sanitized, so upstream text
// cannot reach the terminal raw.
type human struct{ b strings.Builder }

func (h *human) line(format string, args ...any) {
	for i, a := range args {
		if s, ok := a.(string); ok {
			args[i] = safe.SanitizeText(s)
		}
	}
	fmt.Fprintf(&h.b, format+"\n", args...)
}

func (h *human) notes(notes []string) {
	for _, n := range notes {
		h.line("Note: %s", n)
	}
}

func (h *human) source(src idee.Source) {
	h.line("Source: %s, %s (%s) - %s", src.Attribution, src.License, src.LicenseURL, src.Dataset)
	if src.Loopback {
		h.line("Notice: a loopback override is active; this data did not come from the official IDEE service.")
	}
}

func metres(v *float64) string {
	if v == nil {
		return "no data"
	}
	return strconv.FormatFloat(*v, 'f', 2, 64) + " m"
}

func number(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func total(n *int) string {
	if n == nil {
		return "an undeclared number"
	}
	return strconv.Itoa(*n)
}

func renderHuman(v any) string {
	h := &human{}
	switch r := v.(type) {
	case *idee.ElevationResult:
		for _, p := range r.Points {
			h.line("%s, %s: %s", number(p.Lat), number(p.Lon), metres(p.ElevationM))
		}
		h.notes(r.Notes)
		h.source(r.Source)
	case *idee.ProfileResult:
		h.line("Profile: %.1f m, %d samples (%d without data)", r.LengthM, r.SampleCount, r.NoDataCount)
		h.line("Minimum: %s  Maximum: %s", metres(r.MinElevationM), metres(r.MaxElevationM))
		if r.AscentM != nil && r.DescentM != nil {
			h.line("Ascent: %s  Descent: %s", metres(r.AscentM), metres(r.DescentM))
		}
		for _, s := range r.Samples {
			h.line("  %10.1f m  %s  (%.6f, %.6f)", s.DistanceM, metres(s.ElevationM), s.Lat, s.Lon)
		}
		h.notes(r.Notes)
		h.source(r.Source)
	case *idee.TransformResult:
		for _, p := range []idee.CRSPosition{r.Input, r.Output} {
			h.line("EPSG:%d %s: x=%s y=%s (%s)", p.EPSG, p.Name, number(p.X), number(p.Y), p.Units)
		}
		h.notes(r.Notes)
		h.source(r.Source)
	case *idee.SearchResult:
		h.line("%s: %d of %s matches (offset %d)", r.Kind, r.NumberReturned, total(r.NumberMatched), r.Offset)
		for _, f := range r.Features {
			renderFeature(h, f)
		}
		if r.NextOffset != nil {
			h.line("More results: use --offset %d", *r.NextOffset)
		}
		h.notes(r.Notes)
		h.source(r.Source)
	case *idee.CatalogResult:
		for _, group := range []struct {
			title   string
			entries []idee.CatalogEntry
		}{{"Collections:", r.Collections}, {"Processes:", r.Processes}} {
			h.line("%s", group.title)
			for _, e := range group.entries {
				state := "available"
				if !e.Available {
					state = "NOT OFFERED by IDEE now"
				}
				h.line("  %-12s %-22s %s; %s", e.Kind, e.ID, state, e.Scope)
			}
		}
		h.line("Not exposed:")
		for _, e := range r.Excluded {
			h.line("  %s: %s", e.ID, e.Reason)
		}
		for _, s := range r.Sources {
			h.source(s)
		}
	}
	return h.b.String()
}

func renderFeature(h *human, f idee.Feature) {
	title := "(unnamed)"
	if f.Name != nil {
		title = *f.Name
	} else if f.Km != nil {
		title = "km " + strconv.FormatInt(*f.Km, 10)
	}
	h.line("- %s [%s]", title, f.ID)
	var where string
	switch {
	case f.Lat != nil && f.Lon != nil:
		where = fmt.Sprintf("%.6f, %.6f", *f.Lat, *f.Lon)
	case len(f.GeometryBBox) == 4:
		b := f.GeometryBBox
		where = fmt.Sprintf("%s within lat %.6f..%.6f, lon %.6f..%.6f", f.GeometryType, b[1], b[3], b[0], b[2])
	default:
		where = "position " + strings.ReplaceAll(f.GeometryStatus, "_", " ")
	}
	if f.DistanceM != nil {
		where += fmt.Sprintf(" (%.1f m away)", *f.DistanceM)
	}
	h.line("    %s", where)
	var attrs []string
	text := func(label string, v *string) {
		if v != nil {
			attrs = append(attrs, label+"="+*v)
		}
	}
	num := func(label string, v *float64) {
		if v != nil {
			attrs = append(attrs, label+"="+number(*v))
		}
	}
	integer := func(label string, v *int64) {
		if v != nil {
			attrs = append(attrs, label+"="+strconv.FormatInt(*v, 10))
		}
	}
	boolean := func(label string, v *bool) {
		if v != nil {
			attrs = append(attrs, label+"="+strconv.FormatBool(*v))
		}
	}
	text("code", f.StationCode)
	integer("platforms", f.Platforms)
	text("use", f.Use)
	text("network", f.Network)
	text("route", f.RouteID)
	text("direction", f.Direction)
	text("iata", f.IATA)
	text("icao", f.ICAO)
	text("type", f.Type)
	text("category", f.Category)
	num("altitude_as_published", f.Altitude)
	text("altitude_unit", f.AltitudeUnit)
	text("basin", f.RiverBasinDistrict)
	text("material", f.Material)
	num("crest_elevation_m", f.CrestElevationM)
	num("crest_length_m", f.CrestLengthM)
	boolean("tidal", f.Tidal)
	num("area_m2", f.AreaM2)
	text("surface", f.Surface)
	text("form_of_way", f.FormOfWay)
	text("functional_class", f.FunctionalClass)
	integer("lanes", f.Lanes)
	boolean("fictitious", f.Fictitious)
	text("status", f.Status)
	if len(attrs) > 0 {
		h.line("    %s", strings.Join(attrs, ", "))
	}
}
