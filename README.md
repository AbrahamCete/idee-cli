# idee-cli

`idee` is a command-line tool and read-only MCP server for the transport and hydrography
data of Spain's Spatial Data Infrastructure (IDEE), run by the Instituto Geográfico
Nacional (IGN):

- **Transport**: railway stations, road and railway kilometre posts, ports, aerodromes, and
  road links.
- **Hydrography**: dams, weirs, and wetlands.

You can search by name, code, bounding box, or distance. For terrain elevation, elevation
profiles, and coordinate transformations, use `ign-cli`.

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
idee stations --lat 40.4168 --lon -3.7038 --radius 1000 --limit 5
idee dams --name almendra
idee markerposts --lat 40.4168 --lon -3.7038 --radius 5000 --network road
idee infra --kind aerodromes --iata MAD --human
```

Output is JSON by default. Add `--human` for terminal-safe text.

## Commands

| Command | Purpose | Main flags |
|---|---|---|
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

## How to read the results

- **Missing is not zero.** Values that IDEE leaves empty or fills with a sentinel are omitted,
  and a feature without a usable position says so in `geometry_status`.
- **Totals are exact.** `number_matched` counts the matches after every filter, and
  `truncated` with `next_offset` tells you when more remain. `upstream` keeps the counts
  that IDEE itself declared.
- **Distances** are Haversine metres to the nearest part of the feature, and 0 inside a
  polygon.
- **Lines and polygons** (dams, wetlands, roads) report `geometry_bbox` rather than an
  invented centre point.
- **Names** are compared with the ones IDEE publishes, without regard to case, accents,
  punctuation, or spacing. Up to three other words may stand between two of yours, so
  `Madrid Atocha` finds `Madrid-P. de Atocha Almudena Grandes`.
- **Co-official place names** are searched together with the Spanish ones for a built-in list
  of common places, such as Alicante/Alacant and Orense/Ourense.
- **Dams**: `Embalse de X`, `Pantano de X`, and `Presa de X` are treated as the same name.
- **Unnamed records**: most dams and wetlands have no name in IDEE, so search by area to list
  them all. A name search without matches says so in `notes`.
- **Station codes** work with or without zero-padding: `--code 2000` finds `02000`.
- **Kilometre posts** carry IDEE route ids, not road names such as A-4.
- **`altitude_as_published`** on aerodromes is copied unchanged, and some values are wrong:
  Madrid-Barajas appears as 6090.21 metres. Use `ign-cli` for terrain height.
- **Dam crests** outside a plausible range (elevation above 0 and up to 3,800 m, length above
  0 and up to 100 km) are omitted with a note: IDEE fills some unknown values with 0, 9999,
  or 99999.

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
| `idee_search_transport` | Stations, kilometre posts, ports, aerodromes, roads |
| `idee_search_hydrography` | Dams and wetlands |

Both tools are annotated as read-only, non-destructive, idempotent, and open-world.
Arguments are validated before any network request.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | Success, including searches without matches |
| 1 | Upstream, network, rate-limit, malformed response, timeout, or write error |
| 2 | Invalid arguments or environment, or a query too broad to rank |

## Network behaviour

Requests go only to `https://api-features.idee.es`, always as `GET`, with an honest
`User-Agent`. Redirects must keep the same origin, path, and query.
Only HTTP 503 is retried, once, and only when `Retry-After` is absent or at most 5 seconds.
Responses are capped at 16 MiB, and feature coordinates are accepted only when the
`Content-Crs` header declares CRS84.

IDEE's Features service sometimes accepts a connection and then sends nothing. `idee` gives
up after 20 seconds without response headers, exits with code 1, and does not retry; run the
command again later.

`IDEE_FEATURES_BASE_URL` redirects requests to a loopback server for testing. Any other
value, including a blank one, exits with code 2.

## What is not included

- **Terrain elevation, elevation profiles, and coordinate transformations**: use `ign-cli`.
  This tool never contacts `api-processes.idee.es`.
- **Addresses and geocoding**: use CartoCiudad.
- **Flood hazard**: use `inundabilidad-cli`.
- **Geodetic networks, tide gauges, and place names**: use `ign-geodesia-cli`.

## Development

```sh
go test -race -cover ./...                  # offline
IDEE_LIVE=1 go test -run TestLive ./...     # queries the real service
```

## Data licence

Data: **IGN / IDEE**, CC-BY 4.0
([terms](https://www.ign.es/resources/licencia/Condiciones_licenciaUso_IGN.pdf)). Keep this
attribution when you reuse results; every JSON and `--human` output includes it.

The software is released under the [MIT License](LICENSE). This is an independent project,
not affiliated with IGN.
