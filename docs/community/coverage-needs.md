# Coverage needs

Code: `backend/internal/community/needs.go` (pure functions), `countries.go`, `countries_data.go`
(generated), `recompute.go` (storage). Tests: `needs_test.go`, `needs_integration_test.go`.
Change the rules here and in the code in the same commit.

## What a need is

A need says where the measurement network is missing a vantage point. Needs are computed on every
recomputation from the validated nodes with a heartbeat in the last 7 days, of all operators and of
the platform. Each need has a stable `scope_key`. The row keeps its id for life: it is updated in
place, closed, and reopened under the same id.

## Country data

Countries, populations, centroids, continents and subdivisions come from Natural Earth, 1:50m
cultural vectors, Admin 0 (countries) and Admin 1 (states and provinces). Natural Earth is in the
public domain: https://www.naturalearthdata.com/about/terms-of-use/

The table is compiled into the binary (`countries_data.go`): 231 countries and 47 populous
subdivisions of US, CA, BR, AU, CN, IN, ID, RU and ZA. Population is the Natural Earth estimate
(`POP_EST`). The subdivision list is an editorial selection in `gen_countries.go`.

To regenerate, download both GeoJSON files from https://github.com/nvkelso/natural-earth-vector
(directory `geojson/`) and run in `backend/internal/community`:

```bash
go run gen_countries.go ne_50m_admin_0_countries.geojson ne_50m_admin_1_states_provinces.geojson countries_data.go
```

## Nodes wanted per country

```
wanted = ceil(1.5 * sqrt(population in millions)), at least 2, at most 40
wanted = 1 below 500,000 inhabitants
```

Examples from the table: Germany 14, Kyrgyzstan 4, Mongolia 3.

## Needs that are computed

`N` is the number of active nodes in the country, `T` the number wanted.

| Scope key | Scope | Reason | Condition | Severity |
|---|---|---|---|---|
| `country:CC` | country | `no_nodes` | N = 0 | 1.0 |
| `country:CC:density` | country | `too_few_nodes` | 0 < N < T | 0.3 + 0.5 * (1 - N / T) |
| `country:CC:networks` | country | `single_network` | N >= 2 and all in one ASN | 0.55 |
| `access_type:CC:RES` | access_type | `no_residential` | N > 0, no residential node | 0.6 |
| `access_type:CC:MOB` | access_type | `no_mobile` | N > 0, no mobile node | 0.45 |
| `ipv6:CC` | ipv6 | `no_ipv6` | N > 0, no node with working IPv6 | 0.5 |
| `region:CC-RR` | region | `no_nodes` | N >= 3, see below | 0.55, 0.50, 0.45 |
| `asn:CC:ASN` | asn | `major_network_missing` | N >= 3, see below | 0.50, 0.45, 0.40 |

A country without any node has only the need `country:CC`. The finer needs appear once the first
node is there.

**Region needs.** Only for countries with tracked subdivisions, and only when every active node has
a known subdivision and all of them are in the same one. Up to 3 of the listed subdivisions without
a node are named.

**Network needs.** Residential and mobile networks registered in the country (`autonomous_systems`)
without an active node, largest first by announced prefixes, up to 3.

## Priority and level

```
weight   = 0.35 + 0.65 * min(1, log10(1 + population in millions) / log10(1401))
priority = round(100 * weight * severity), from 0 to 100
```

| Priority | Level |
|---|---|
| 75 and above | `critical` |
| 55 to 74 | `high` |
| 35 to 54 | `medium` |
| below 35 | `low` |

Hand-checked in `needs_test.go`: Germany has weight 0.7477, so a Germany without nodes has priority
75. With 2 of 14 nodes the density need has priority 54. Mongolia has weight 0.4793 and priority 48
without nodes.

## Hints from the coverage engine

`Deps.CoverageGaps` is optional. Its hints use the same scope keys. A hint for a need that is already
computed raises the priority if the hint's priority is higher. A hint for another scope adds a need
with origin `coverage_engine`. Hints with an unknown country, scope type or reason code are ignored.
Region and network hints pass the same gate of 3 active nodes. If `Gaps` returns an error, the run
continues without hints.

## Closing, attribution, reopening

- When the condition of an open need no longer holds, the need is marked as cleared. It stays open.
- When the condition has been gone for 24 hours (`Options.NeedCloseHysteresis`), the need is closed.
  If the condition returns within that time, the mark is removed and nothing else happens.
- The closing node is the latest arrival in the scope of the need after the need was opened. Arrival
  is the validation of the node, or its first working IPv6 for an IPv6 need. Nodes that were there
  before the need opened are never credited. If the credited node is no longer active when the need
  closes, the need closes without a node.
- A need closed by a node writes a `need_closed` event, counts for Gap Closer and gives the node the
  need bonus of the score for 180 days.
- When the condition returns after closing, the need is reopened under the same id. Awards and
  fulfilled pledges stay.

## Pledges

A signed-in operator can pledge to work on an open need.

- At most 20 open pledges per account. One pledge per account and need.
- A pledge is fulfilled when a node of the pledger arrives in the scope of the need after the pledge
  was made, or when a node of the pledger closes the need.
- A pledge expires when somebody else closes the need, or after 90 days.
- A pledge can be withdrawn and made again.
- Public responses show the number of pledges per need, never who pledged.

## Suggestions

The dashboard suggests up to 8 open needs: first those in the countries of the operator's own nodes,
then needs within 3,000 km of those countries, nearest first in steps of 250 km, then the highest
priorities worldwide.

## Privacy decisions

- A need never names a place finer than a subdivision, and a subdivision or a network is only named
  from 3 active nodes in the country. Below that, the list of what is missing would tell where the
  one or two existing nodes are.
- The coordinates of a need are the centroid of the country or subdivision from the table, never
  the position of a node.
- The coverage map contains counts per country and needs. Needs carry ids of their own. No node id,
  node name, address, prefix or city appears.
- The map shows the 200 needs with the highest priority, plus the needs the caller pledged for.

## Known limits

- Counts per country on the map include nodes whose owner set them to hidden. A hidden node is not
  named anywhere, but it is counted.
- A new node in a country without nodes closes only `country:CC`. The finer needs for that country
  open in the same run and can be closed by later nodes.
- Population figures are the estimates shipped with Natural Earth and are not updated at runtime.
