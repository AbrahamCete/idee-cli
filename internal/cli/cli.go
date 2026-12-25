// Package cli implements the idee command line.
package cli

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/AbrahamCete/idee-cli/internal/idee"
	"github.com/AbrahamCete/idee-cli/internal/safe"
)

// App encapsulates CLI dependencies for testable execution.
type App struct {
	Version string
	Client  *idee.Client
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	RunMCP  func(ctx context.Context, client *idee.Client, in io.Reader, out io.Writer) error
}

// request is a fully validated command, ready for network I/O.
type request func(ctx context.Context, c *idee.Client) (any, error)

type command struct {
	flags []string
	build func(o options) (request, error)
}

var areaFlags = []string{"lat", "lon", "radius", "bbox", "limit", "offset"}

func withArea(extra ...string) []string { return append(append([]string{}, areaFlags...), extra...) }

var commands = map[string]command{
	"elevation":   {[]string{"lat", "lon", "points"}, buildElevation},
	"profile":     {[]string{"points", "interval"}, buildProfile},
	"transform":   {[]string{"x", "y", "from", "to"}, buildTransform},
	"stations":    {withArea("name", "code"), buildSearch(idee.KindStations)},
	"markerposts": {withArea("km", "network", "route"), buildSearch(idee.KindMarkerposts)},
	"dams":        {withArea("name"), buildSearch(idee.KindDams)},
	"infra":       {withArea("kind", "name", "iata", "icao"), buildInfra},
	"collections": {nil, func(options) (request, error) {
		return func(ctx context.Context, c *idee.Client) (any, error) { return c.Catalog(ctx) }, nil
	}},
}

// Run executes one command and returns a stable exit code (0, 1, 2, or 3).
func (a *App) Run(ctx context.Context, args []string) int {
	if a.Client == nil {
		a.Client = idee.NewClient()
	}
	if a.Version == "" {
		a.Version = "dev"
	}
	if len(args) == 0 {
		return a.print(ctx, false, usageText)
	}
	name, rest := args[0], args[1:]
	if _, ok := helpTexts[name]; ok && wantsHelp(rest) {
		return a.runHelp(ctx, []string{name})
	}
	switch name {
	case "help":
		return a.runHelp(ctx, rest)
	case "-h", "--help":
		if len(rest) > 0 {
			return a.fail(ctx, EffectiveHumanFlag(rest), usagef("unexpected argument after %s", name))
		}
		return a.print(ctx, false, usageText)
	case "version", "--version":
		return a.runVersion(ctx, rest)
	case "mcp":
		return a.runMCP(ctx, rest)
	}
	cmd, ok := commands[name]
	if !ok {
		return a.fail(ctx, EffectiveHumanFlag(args), usagef("unknown command %s (run 'idee help' for usage)", safe.QuoteInput(name)))
	}
	opts, err := parseOptions(name, rest, cmd.flags...)
	if err != nil {
		return a.fail(ctx, EffectiveHumanFlag(rest), err)
	}
	req, err := cmd.build(opts)
	if err != nil {
		return a.fail(ctx, opts.human, err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	res, err := req(reqCtx, a.Client)
	if err == nil {
		err = reqCtx.Err()
	}
	if err != nil {
		return a.fail(ctx, opts.human, err)
	}
	if opts.human {
		err = writeBytesContext(reqCtx, a.Stdout, []byte(renderHuman(res)))
	} else {
		err = writeJSON(reqCtx, a.Stdout, res)
	}
	if err != nil {
		return a.fail(ctx, opts.human, err)
	}
	return ExitOK
}

func (a *App) fail(ctx context.Context, human bool, err error) int {
	return writeError(ctx, a.Stderr, human, err)
}

func (a *App) print(ctx context.Context, human bool, text string) int {
	if err := writeBytesContext(ctx, a.Stdout, []byte(text)); err != nil {
		return a.fail(ctx, human, err)
	}
	return ExitOK
}

func (a *App) runHelp(ctx context.Context, args []string) int {
	switch {
	case len(args) == 0:
		return a.print(ctx, false, usageText)
	case len(args) > 1:
		return a.fail(ctx, EffectiveHumanFlag(args), usagef("help accepts at most one command name"))
	}
	text, ok := helpTexts[args[0]]
	if !ok {
		return a.fail(ctx, EffectiveHumanFlag(args), usagef("unknown help topic %s", safe.QuoteInput(args[0])))
	}
	if args[0] == "transform" {
		text += "\nSupported EPSG codes:\n" + idee.CRSHelp()
	}
	return a.print(ctx, false, text)
}

func (a *App) runVersion(ctx context.Context, args []string) int {
	opts, err := parseOptions("version", args)
	if err != nil {
		return a.fail(ctx, EffectiveHumanFlag(args), err)
	}
	if opts.human {
		return a.print(ctx, true, "idee-cli "+safe.SanitizeText(a.Version)+"\n")
	}
	if err := writeJSON(ctx, a.Stdout, map[string]string{"name": "idee-cli", "version": a.Version}); err != nil {
		return a.fail(ctx, false, err)
	}
	return ExitOK
}

func (a *App) runMCP(ctx context.Context, args []string) int {
	if len(args) > 0 {
		return a.fail(ctx, EffectiveHumanFlag(args), usagef("mcp does not accept arguments"))
	}
	if a.RunMCP == nil {
		return a.fail(ctx, false, errors.New("MCP server runner is not configured"))
	}
	if err := a.RunMCP(ctx, a.Client, a.Stdin, a.Stdout); err != nil {
		return a.fail(ctx, false, err)
	}
	return ExitOK
}

// parsePoints parses "lat,lon;lat,lon".
func parsePoints(raw string) ([]idee.Point, error) {
	items := strings.Split(raw, ";")
	if len(items) > idee.MaxElevationPoints {
		return nil, usagef("--points accepts at most %d points", idee.MaxElevationPoints)
	}
	out := make([]idee.Point, 0, len(items))
	for i, it := range items {
		lat, lon, ok := strings.Cut(it, ",")
		if !ok {
			return nil, usagef("--points item %d must be lat,lon (separate points with ';')", i+1)
		}
		p, err := idee.ParsePoint(strings.TrimSpace(lat), strings.TrimSpace(lon))
		if err != nil {
			return nil, usagef("--points item %d: %s", i+1, err.Error())
		}
		out = append(out, p)
	}
	return out, nil
}

func buildElevation(o options) (request, error) {
	var points []idee.Point
	switch {
	case o.has("points") && (o.has("lat") || o.has("lon")):
		return nil, usagef("use either --points or --lat and --lon, not both")
	case o.has("points"):
		var err error
		if points, err = parsePoints(o.values["points"]); err != nil {
			return nil, err
		}
	case o.has("lat") && o.has("lon"):
		p, err := idee.ParsePoint(o.values["lat"], o.values["lon"])
		if err != nil {
			return nil, err
		}
		points = []idee.Point{p}
	default:
		return nil, usagef("elevation requires --lat and --lon, or --points")
	}
	if err := idee.ValidateElevationPoints(points); err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *idee.Client) (any, error) { return c.Elevation(ctx, points) }, nil
}

func buildProfile(o options) (request, error) {
	if !o.has("points") {
		return nil, usagef("profile requires --points \"lat,lon;lat,lon\"")
	}
	points, err := parsePoints(o.values["points"])
	if err != nil {
		return nil, err
	}
	interval, err := o.integer("interval", idee.DefaultProfileInterval)
	if err != nil {
		return nil, err
	}
	if err := idee.ValidateProfile(points, interval); err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *idee.Client) (any, error) { return c.Profile(ctx, points, interval) }, nil
}

func buildTransform(o options) (request, error) {
	for _, f := range []string{"x", "y", "from", "to"} {
		if !o.has(f) {
			return nil, usagef("transform requires --x, --y, --from, and --to")
		}
	}
	from, err := idee.ParseEPSG("--from", o.values["from"])
	if err != nil {
		return nil, err
	}
	to, err := idee.ParseEPSG("--to", o.values["to"])
	if err != nil {
		return nil, err
	}
	req, err := idee.NewTransformRequest(o.values["x"], o.values["y"], from, to)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, c *idee.Client) (any, error) { return c.Transform(ctx, req) }, nil
}

func buildInfra(o options) (request, error) {
	kind := o.values["kind"]
	switch kind {
	case idee.KindPorts, idee.KindAerodromes, idee.KindWetlands, idee.KindRoads:
		return buildSearch(kind)(o)
	}
	return nil, usagef("infra requires --kind ports, aerodromes, wetlands, or roads")
}

func buildSearch(kind string) func(o options) (request, error) {
	return func(o options) (request, error) {
		q := idee.SearchQuery{
			Kind: kind, Code: o.values["code"], IATA: o.values["iata"], ICAO: o.values["icao"],
			Network: o.values["network"], RouteID: o.values["route"],
		}
		if name, ok := o.values["name"]; ok {
			q.Name = &name
		}
		if o.has("km") {
			km, err := o.integer("km", 0)
			if err != nil {
				return nil, err
			}
			q.Km = &km
		}
		if o.has("lat") || o.has("lon") || o.has("radius") {
			if !o.has("lat") || !o.has("lon") || !o.has("radius") {
				return nil, usagef("--lat, --lon, and --radius must be given together")
			}
			p, err := idee.ParsePoint(o.values["lat"], o.values["lon"])
			if err != nil {
				return nil, err
			}
			if q.RadiusM, err = idee.ParseRadius(o.values["radius"]); err != nil {
				return nil, err
			}
			q.Center = &p
		}
		if raw, ok := o.values["bbox"]; ok {
			b, err := idee.ParseBBox(strings.Split(raw, ","))
			if err != nil {
				return nil, err
			}
			q.BBox = &b
		}
		var err error
		if q.Limit, err = o.integer("limit", idee.DefaultLimit); err != nil {
			return nil, err
		}
		if q.Offset, err = o.integer("offset", 0); err != nil {
			return nil, err
		}
		if err := idee.ValidateSearch(q); err != nil {
			return nil, err
		}
		return func(ctx context.Context, c *idee.Client) (any, error) { return c.Search(ctx, q) }, nil
	}
}

const usageText = `idee: Spanish Spatial Data Infrastructure (IGN / IDEE) CLI and read-only MCP server

Usage:
  idee <command> [flags]

Commands:
  elevation          Terrain elevation of one or more points (MDT05)
  profile            Terrain elevation profile along a line
  transform          Transform a coordinate pair between reference systems
  stations           Railway stations by name, code, bbox, or radius
  markerposts        Road and railway kilometre posts
  dams               Dams and weirs by name, bbox, or radius
  infra              Ports, aerodromes, wetlands, or road links (--kind)
  collections        List the exposed IDEE collections and processes, checked live
  mcp                Run the read-only MCP server over stdio
  version            Print the version
  help [command]     Show general or per-command help (also: idee <command> --help)

Common flags:
  --human            Terminal-safe text with source attribution (default: JSON)
  --timeout <dur>    Deadline for the whole command (default: 60s, maximum: 10m)

Environment:
  IDEE_PROCESSES_BASE_URL   Loopback-only overrides for local testing. Blank or
  IDEE_FEATURES_BASE_URL    non-loopback values are refused (exit code 2).

Attribution:
  IGN / IDEE, CC-BY 4.0
  https://www.ign.es/resources/licencia/Condiciones_licenciaUso_IGN.pdf

Exit codes:
  0  Success, including searches without matches
  1  Upstream, network, rate-limit, malformed response, timeout, or write error
  2  Invalid arguments or environment, or a query too broad to rank
  3  No elevation data at any requested position
`

const areaHelp = `
Area and paging:
  --lat, --lon <deg>        Centre of a radius search (WGS 84, needs --radius)
  --radius <metres>         Radius; results are ranked by distance
  --bbox <w,s,e,n>          minlon,minlat,maxlon,maxlat; not combinable with --radius
  --limit <n>               Features returned, 1..200 (default 20)
  --offset <n>              Features to skip (default 0; see next_offset)
`

const commonHelp = "\nAlso accepts --human and --timeout.\n"

var helpTexts = map[string]string{
	"elevation": `Usage: idee elevation --lat <deg> --lon <deg>
       idee elevation --points "<lat,lon>;<lat,lon>"
Terrain elevation in metres from MDT05, for up to 100 points.
Points offshore or outside Spanish coverage get status "no_data" and no elevation. If no
point has data the command exits with code 3. IDEE fills sea cells near the coast with 0 m
and status "ok", so a result of exactly 0 m may be sea; a note says so.

Example: idee elevation --lat 40.4168 --lon -3.7038
` + commonHelp,
	"profile": `Usage: idee profile --points "<lat,lon>;<lat,lon>" [--interval 100]
Terrain elevation profile along a line of 2 to 50 points.
  --interval <metres>       Approximate sample spacing, 5..20000 (default 100)
A profile is limited to 2000 samples. Ascent and descent are omitted when a sample has
no data. Samples of exactly 0 m may be sea, because IDEE fills coastal sea cells with 0.

IDEE's processing time grows with the area the line spans, not only with the number of
samples: a diagonal of several hundred kilometres can take over a minute. For long routes,
request shorter legs or raise --timeout.

Example: idee profile --points "40.4168,-3.7038;40.42,-3.70" --interval 50
` + commonHelp,
	"transform": `Usage: idee transform --x <num> --y <num> --from <epsg> --to <epsg>
Transform one coordinate pair in Spain.
  --x                       Longitude or easting
  --y                       Latitude or northing
  --from, --to              EPSG code, such as 4326 or EPSG:25830

Example: idee transform --x -3.7038 --y 40.4168 --from 4326 --to 25830
` + commonHelp,
	"stations": `Usage: idee stations [--name <text>] [--code <code>] [area flags]
Railway stations, halts, and depots.
  --name <text>             Name contains this text, ignoring case and accents
  --code <code>             Exact station code, such as 60000
` + areaHelp + `
Example: idee stations --lat 40.4168 --lon -3.7038 --radius 1000
` + commonHelp,
	"markerposts": `Usage: idee markerposts <area or --km or --route> [--network road|rail]
Kilometre posts of roads and railways. The collection holds over 200,000 posts, so a
bbox (up to 2 degrees per side), a radius (up to 50000 m), --km, or --route is required.
  --km <n>                  Exact kilometre number
  --network <road|rail>     Only road or only railway posts
  --route <id>              Exact IDEE route id, such as FFCC_LI11000000002
IDEE publishes route ids here, not road names such as A-4.
` + areaHelp + `
Example: idee markerposts --lat 40.4168 --lon -3.7038 --radius 5000 --network road
` + commonHelp,
	"dams": `Usage: idee dams [--name <text>] [area flags]
Dams and weirs. Most records have no name in IDEE: use an area to list all of them.
IDEE fills some unknown crest values with 0 or 99999; implausible ones are omitted with a note.
  --name <text>             Name contains this text, ignoring case and accents
` + areaHelp + `
Example: idee dams --name almendra
` + commonHelp,
	"infra": `Usage: idee infra --kind <ports|aerodromes|wetlands|roads> [filters] [area flags]
  --name <text>             Name contains this text (ports, aerodromes, wetlands)
  --iata, --icao <code>     Exact code (aerodromes)
Road links need a bbox (up to 0.1 degrees per side) or a radius (up to 2000 m).
` + areaHelp + `
Example: idee infra --kind aerodromes --iata MAD
` + commonHelp,
	"collections": "Usage: idee collections\nList the exposed IDEE collections and processes and check that they are still offered.\n" + commonHelp,
	"mcp":         "Usage: idee mcp\nRun the read-only JSON-RPC 2.0 MCP server over stdin/stdout (one message per line).\n",
	"version":     "Usage: idee version [--human]\nPrint the version.\n",
	"help":        "Usage: idee help [command]\nShow general or per-command help.\n",
}
