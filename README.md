# idee-cli

`idee` is a command-line tool and read-only MCP server for Spain's Spatial Data
Infrastructure (IDEE), run by the Instituto Geográfico Nacional (IGN). It answers three
kinds of questions:

- **Terrain**: the elevation of a point, or an elevation profile along a line (MDT05).
- **Coordinates**: transformations between WGS 84, ETRS89, ED50, REGCAN95, and UTM.
- **Infrastructure**: railway stations, kilometre posts, ports, aerodromes, road links,
  dams, and wetlands, by name, bounding box, or distance.

It needs no API key, stores nothing, and has no dependencies outside the Go standard library.

## Install

```sh
go install github.com/AbrahamCete/idee-cli/cmd/idee@latest
```

Or build from a checkout (Go 1.24 or later):

```sh
CGO_ENABLED=0 go build -o idee ./cmd/idee
```

## Quick start

```sh
idee elevation --lat 40.4168 --lon -3.7038 --human
# 40.4168, -3.7038: 648.11 m

idee stations --lat 40.4168 --lon -3.7038 --radius 1000 --limit 5
idee dams --name almendra
idee profile --points "40.4168,-3.7038;40.42,-3.70" --interval 50
idee transform --x -3.7038 --y 40.4168 --from 4326 --to 25830
```

Output is JSON by default. Add `--human` for terminal-safe text.

## Commands

| Command | Purpose | Main flags |
|---|---|---|
| `elevation` | Elevation of 1 to 100 points | `--lat --lon`, or `--points "lat,lon;lat,lon"` |
| `profile` | Elevation profile, 2 to 50 vertices, up to 2000 samples | `--points`, `--interval` |
| `transform` | One coordinate pair between reference systems | `--x --y --from --to` |
| `stations` | Railway stations, halts, and depots | `--name`, `--code`, area |
| `markerposts` | Road and railway kilometre posts | `--km`, `--network`, `--route`, area |
| `dams` | Dams and weirs | `--name`, area |
| `infra` | Ports, aerodromes, wetlands, or road links | `--kind`, `--name`, `--iata`, `--icao`, area |
| `collections` | What is exposed, checked live | |
| `mcp` | Read-only MCP server over stdio | |
| `version`, `help` | Version and usage | |

Area flags are `--lat --lon --radius <metres>`, or `--bbox minlon,minlat,maxlon,maxlat`,
plus `--limit` (1 to 200) and `--offset`. Run `idee help <command>` or
`idee <command> --help` for details.

### Limits on large collections

IDEE holds over 200,000 kilometre posts and nearly 10 million road links. Unbounded
queries on them can take many seconds, so `idee` refuses them before contacting the service:

| Kind | Needs one of | Largest radius | Largest bbox side |
|---|---|---|---|
| `markerposts` | area, `--km`, `--route` | 50 km | 2° |
| `roads` | area | 2 km | 0.1° |
| others | nothing | 100 km | no limit |

A radius or name search reads every candidate before ranking. If there are too many, it
stops with exit code 2 instead of ranking an incomplete list.

### Long profiles

IDEE's processing time grows with the geographic extent of the line, not only with the
number of samples: Sevilla to Valencia takes about 40 seconds with only 109 samples, and
longer diagonals can exceed the default 60 seconds. For long diagonal routes, request
shorter legs, or raise `--timeout` (the MCP server always stops at 60 seconds).

## How to read the results

- **Missing is not zero.** Points offshore or outside Spanish coverage have
  `"status": "no_data"` and no `elevation_m`.
- **Zero may be sea.** IDEE's MDT05 fills sea cells near the coast with `0` m, which arrive
  with `"status": "ok"`. They cannot be told apart from land at sea level, so any result of
  exactly 0 m carries a note. In a profile they also count towards the minimum, ascent, and
  descent.
- **Totals are exact.** `number_matched` counts the matches after every filter, and
  `truncated` with `next_offset` tells you when more remain. `upstream` keeps the counts
  that IDEE itself declared.
- **Distances** are Haversine metres to the nearest part of the feature, and 0 inside a
  polygon. Profile lengths use the WGS 84 ellipsoid.
- **Lines and polygons** (dams, wetlands, roads) report `geometry_bbox` rather than an
  invented centre point.
- **Names** match without regard to case or accents. Most dams and wetlands have no name
  in IDEE, so search by area to list them all.
- **Kilometre posts** carry IDEE route ids, not road names such as A-4.
- **`altitude_as_published`** on aerodromes is copied unchanged, and some values are wrong:
  Madrid-Barajas appears as 6090.21 metres. Use `elevation` for terrain height.
- **Dam crests** outside a plausible range (elevation above 0 and up to 3,800 m, length above
  0 and up to 100 km) are omitted with a note: IDEE fills some unknown values with 0, 9999,
  or 99999.
- **Elevations are terrain heights** from a 5 m model, not surveyed or building heights.

## MCP server

`idee mcp` speaks newline-delimited JSON-RPC 2.0 over stdio. Client configuration:

```json
{
  "mcpServers": {
    "idee": { "command": "idee", "args": ["mcp"] }
  }
}
```

| Tool | Purpose |
|---|---|
| `idee_get_elevation` | Elevation of one or several points |
| `idee_elevation_profile` | Elevation profile along a line |
| `idee_transform_coords` | Coordinate transformation |
| `idee_search_transport` | Stations, kilometre posts, ports, aerodromes, roads |
| `idee_search_hydrography` | Dams and wetlands |

Every tool is annotated as read-only, non-destructive, idempotent, and open-world.
Arguments are validated before any network request.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, including searches without matches |
| 1 | Upstream, network, rate-limit, malformed response, timeout, or write error |
| 2 | Invalid arguments or environment, or a query too broad to rank |
| 3 | No elevation data at any requested position |

## Network behaviour

Requests go only to `https://api-processes.idee.es` and `https://api-features.idee.es`,
with an honest `User-Agent`. Redirects must keep the same origin, path, query, and method.
Only HTTP 503 is retried, once, and only when `Retry-After` is absent or at most 5 seconds.
Responses are capped at 16 MiB, and feature coordinates are accepted only when the
`Content-Crs` header declares CRS84.

IDEE's Features service sometimes accepts a connection and then sends nothing. `idee` gives
up after 20 seconds without response headers, exits with code 1, and does not retry; run the
command again later. The terrain and coordinate processes can legitimately stay silent for
longer, so only `--timeout` limits them.

`IDEE_PROCESSES_BASE_URL` and `IDEE_FEATURES_BASE_URL` redirect each service to a loopback
server for testing. Any other value, including a blank one, exits with code 2.

## What is not included

- **Addresses and geocoding**: use CartoCiudad.
- **Flood hazard**: use `inundabilidad-cli`.
- **Geodetic networks, tide gauges, and place names**: use `ign-geodesia-cli`.
- **Solar radiation**: IDEE's process returned a database error for a documented point
  query when this version was built.

## Development

```sh
go test -race -cover ./...                  # offline
IDEE_LIVE=1 go test -run TestLive ./...     # queries the real services
```

## Data licence

Data: **IGN / IDEE**, CC-BY 4.0
([terms](https://www.ign.es/resources/licencia/Condiciones_licenciaUso_IGN.pdf)). Keep this
attribution when you reuse results; every JSON and `--human` output includes it.

The software is released under the [MIT License](LICENSE). This is an independent project,
not affiliated with IGN.
