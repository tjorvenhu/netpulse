# Privacy aggregation of the public API

The public API (`/api/v1`) never describes a single measurement node. This document states what is
aggregated, how, and what is never published. The code is `backend/internal/publicapi/cells.go`
(the cell function, pure and unit tested) and `nodes.go` (the aggregation). A test walks every public
GET route and the stream events and fails if a private value of the fixture appears in any response
(`TestPublicAPI/PrivacyScan` in `privacy_test.go`).

## What is never published

No JSON, CSV, RSS or stream response contains, for any node:

- an IP address or the prefix the node is in,
- a hostname,
- the stored coordinates,
- the owner (user ID, e-mail address, organization),
- the internal name (`DE-FRA-RES-001`) or the name the operator chose,
- for community nodes: the UUID and the public ID.

Raw measurement rows are not readable through the public API at all. Public numbers come from the
rollups, whose finest dimensions are the country and the network (ASN) of the measuring nodes.

## What is aggregated

Every node that is not a platform anchor is treated as a community node, whatever its ownership.
Such nodes appear in public data only as counts:

- per grid cell (`ProbeCell`: `GET /probes`, `GET /globe?layers=nodes`, `GET /replay`, stream event
  `cell_activity`),
- per country (`CountryState`, `CountrySummary`),
- per network (`NetworkSummary`, `CountryProvider`),
- in platform totals (`Overview.stats`, `CoverageReport.totals`).

Nodes that are pending, revoked or retired are not counted anywhere.

## The grid and `cell_id`

The grid has two resolutions and one fallback:

| Level | Size | `cell_id` | Position published |
|---|---|---|---|
| fine | 1 degree | `g1-<n>`, `n = row * 360 + column` | centre of the cell |
| coarse | 5 degrees | `g5-<n>`, `n = row * 72 + column` | centre of the cell |
| country | whole country | `cc-<ISO code>` | fixed centre of the country (`countries.go`) |

Rows count from the south pole, columns from the date line eastwards. Row and column of a position
are `floor((lat + 90) / size)` and `floor((lon + 180) / size)`. The pole belongs to the last row.
Longitude 180 is the same meridian as -180 and falls into column 0. A cell id is stable: the same
position always gives the same id, and the id says nothing beyond the cell. `ProbeCell.id`, the
`cell_id` of the stream event `cell_activity` and `ProbeCell.lat` / `lon` are derived from the cell
only, never from a node position.

`CellIndex(lat, lon)` returns `n` of the fine cell as an unsigned integer (0 to 64799). It is the value
the coverage engine stores in `coverage_snapshots.cells`. The matching entry of `cell_counts` is the
number of online, visible nodes of that country and network type in the cell. `GET /replay` runs
these counts through the same merge steps before it publishes them.

## Merge steps

The threshold is the row `public.min_cell_nodes` of `system_settings` (a JSON number). Without the
row it is 3. A value below 2 is raised to 2, because a cell of one node is that node.

1. A node goes into its 1 degree cell if at least `min_cell_nodes` nodes are in that cell.
2. Each remaining node goes into its 5 degree cell if at least `min_cell_nodes` of the remaining
   nodes are in that cell.
3. Each node that is still left goes to the centre of its country.

Consequences:

- A node is in at most one cell. Counts of different cells never overlap, so one cell cannot be
  subtracted from another to isolate a node.
- A country cell can hold fewer than `min_cell_nodes` nodes. It reveals the country, which
  `CountryState.nodes_online` publishes anyway, and nothing about the place.
- A node without coordinates skips the grid and goes to its country.
- A node that is too isolated for the grid and has no known country is in no cell.
- Values that would describe a single node are withheld for small cells: `last_result_age_sec` is
  `null` for a cell with fewer than `min_cell_nodes` nodes, `median_latency_ms` is `null` for a cell
  with fewer than 3 nodes, and the stream event `cell_activity` only names cells with at least
  `min_cell_nodes` nodes.
- `loss_pct` of a cell is always `null`: no rollup carries packet loss below the country level.

## Hidden nodes

An owner can set `public_visibility = 'hidden'`. A hidden node

- is in no cell and does not count towards the threshold of any cell,
- counts in platform totals (`Overview.stats`, `CoverageReport.totals`) and in the country and
  network counts,
- contributes its measurements to the rollups like every other node.

## Platform anchors

Nodes with `ownership = 'platform'` and `role = 'anchor'` are infrastructure of the platform in
public data centers. They are published one by one (`GlobePoint` with `kind = "anchor"`:
`GET /anchors`, `GET /globe?layers=anchors`) with:

- the public ID of the node as `id` (not the UUID),
- the display name, or "Anchor" plus the city when no display name is set (never the internal name),
- coordinates rounded to one decimal (about 11 km), which names the city and not the building,
- the country and a state derived from the node status.

Addresses, prefixes and exact coordinates of anchors are not published. Anchors are not part of any
cell. Targets that point at an anchor (`targets.anchor_node_id` or `is_anchor`) are not served by the
public target routes, because their host is the address of a node.

## Countries and networks

Counts per country and per network are published as they are. Measured values follow the honesty
thresholds of `backend/internal/chq`: an aggregate that rests on fewer than 3 nodes or fewer than
2 networks has the state `insufficient_data` and its numbers are `null`. For an aggregate that is
scoped to one network the network threshold does not apply, the node threshold does. Regions of a
country (`CountryDetail.regions`) are listed only when at least `min_cell_nodes` nodes are in them.

Throughput (`GET /measurements`, metrics `throughput_mbps` and `throughput_upload_mbps`) is the
connection speed of the measuring node, so it says more about a household than a latency does. Its
value is the median Mbit/s of the successful throughput tests of the group and is judged on those
tests alone, per direction: fewer than 3 nodes or fewer than 2 networks with a test in that
direction, and the value is `null`, however many other measurements the group has. Over time the
whole series is judged, like the other values. Throughput endpoints are never public targets, so
there are no per-target throughput rows (`../architecture/throughput.md`).

## Incidents and targets

- Only incidents with `visibility = 'public'` are served. Timeline entries with `public = false`
  (operator notes) are not served. Evidence of the kinds `manual`, `diagnostic_result` and
  `node_dropout` is not served, and of the other kinds only scalar values of `data` are passed on.
- Only targets that are approved, enabled, not merged, not of category `test` or `throughput` and
  not an anchor are served.
- Routing events carry announced prefixes from public route collectors. They are not node data.
