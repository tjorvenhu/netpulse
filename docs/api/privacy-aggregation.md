# Privacy aggregation of the public API

The public API (`/api/v1`) never describes a single measurement node. This document states what is
aggregated, how, and what is never published. The code is `backend/internal/privacy` (the minimum
group, pure and unit tested), `backend/internal/publicapi/cells.go` (the cell function, pure and unit
tested) and `nodes.go` (the aggregation). Two tests walk every public GET route and the stream
events: `TestPublicAPI/PrivacyScan` (`privacy_test.go`) fails if a private value of the fixture
appears in any response, `TestPublicAPI/SmallGroups` (`groups_test.go`) fails if any response
describes a group below the minimum with a number.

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

## The minimum group

Every public breakdown by country, region, continent, network (ASN), network type or a
combination of them follows one rule (`privacy.Gate`, threat B8-1):

> A group is described only if it has no community nodes, or at least `k` community nodes run by
> at least `k` distinct operators.

`k` is `NETPULSE_PRIVACY_MIN_GROUP`, 2 to 50, default 3. A value out of range stops the server
instead of being corrected, because a privacy setting that silently means something else is worse
than a failed start.

Why 3 by default: with 2, each of the two operators of a group can subtract their own nodes and
read the other one's. With 3, any single operator still sees at least two others mixed together.
The grid uses 3 for the same reason (`min_cell_nodes`), and the honesty thresholds of
`backend/internal/chq` already withhold measured values below 3 nodes. A larger `k` hides more
of the early network, where coverage is thin, and buys little: the operator count is the hard
part of the rule, not the node count.

Terms:

- **Community node**: every node not owned by the platform (`ownership <> 'platform'`). Platform
  nodes are exempt. They are infrastructure, published one by one where they are anchors, and
  they do not lift a group: a country with one platform anchor and one home node is a group of one
  community node.
- **Operator**: the organization of the node, else its owner account, else (for an unclaimed node)
  a hash of its /24 (IPv4) or /48 (IPv6) prefix, else the node itself. Two unclaimed nodes in one
  /24 are likely one household. The value never leaves the server process
  (`privacy.OperatorSQL`).
- **Member**: a node counts towards its groups when it is accepted (not pending, quarantined,
  revoked or retired) and online, degraded or reporting within the last 30 days
  (`privacy.MemberWindow`). Hidden nodes are members: hiding a node takes it off the map, it does
  not make its group look bigger or smaller.
- **Unknown group**: a group without members is not small, it is empty. Registry entries such as a
  network without nodes are listed with their registry data.

Measured values need more: a value that rests on fewer than `k` nodes is withheld even in a group
that passes, unless all nodes of the group belong to the platform (`Gate.AllowsMeasured`). This
covers rows of a breakdown that the group rule alone does not see, for example Explore grouped by
country and IP version.

What happens to a group below the minimum:

| Where | What happens |
|---|---|
| lists (`/countries`, globe countries, Explore rows, latency matrix rows, `TargetDetail.by_region`, providers, regions, DNS per country, globe links, coverage gaps) | the entry is left out |
| entities that exist on their own (`/countries/{code}`, `/networks`, `/networks/{asn}`, replay countries) | listed with `suppressed: true`, counts 0 and every measured value `null`. The 0 means withheld, never "no nodes" |
| a whole answer scoped to the group (`/timeseries/*?country=`, Explore with a filter, incident charts) | every value and every count is withheld |
| grid cells | the merge steps below also need the group rule. Nodes of a cell that fails go on to the next step. Nodes that fit nowhere are in no cell |

Every answer that leaves something out says so: `meta.privacy = {min_group, suppressed}`, where
`suppressed` counts the withheld groups of this answer. It is absent when nothing was withheld.

The network list sorts by a privacy-aware node count, so the order of the list does not reveal the
size of a withheld network either (`onlineOrderSQL` in `networks.go`).

Not covered by the rule:

- Incidents. They have their own thresholds of independent nodes and networks
  (`backend/internal/incidents`), and a published incident is a public statement on purpose.
- Platform totals (`Overview.stats`, `CoverageReport.totals`): they are not a breakdown.
- Public contributor profiles. What a profile lists is published by its owner. The website warns
  before a profile lists a country or a network in which its owner is the only operator (threat
  C-5, `exposure` in `GET /api/v1/me/contributor`).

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

## History (replay)

`GET /replay` judges the groups of the past by the snapshot of that time, not by the fleet of
today (threat B8-2). Since ClickHouse migration 0011 every row of `coverage_snapshots` also holds
its community nodes and the tokens of their operators, per row and per cell (`community_nodes`,
`operators`, `cell_community`, `cell_operators`, `privacy_version = 1`). A token is the first
8 bytes of an HMAC-SHA256 of the operator under a key drawn at random for each snapshot and never
stored. Tokens link the cells of one operator within one snapshot, which the rule needs, and
nothing across snapshots, so the table does not become a history of operators.

Rows written before the migration (`privacy_version = 0`) cannot tell operators apart. Replay
publishes no cells and no node counts per country from them. Measured values of the past need `k`
nodes behind them whether or not a snapshot exists.

## Merge steps

The threshold is the row `public.min_cell_nodes` of `system_settings` (a JSON number). Without the
row it is 3. A value below 2 is raised to 2, because a cell of one node is that node. On top of it,
a cell with community nodes needs the minimum group: at least `k` of them, of at least `k`
operators.

1. A node goes into its 1 degree cell if at least `min_cell_nodes` nodes are in that cell and the
   cell passes the minimum group.
2. Each remaining node goes into its 5 degree cell if at least `min_cell_nodes` of the remaining
   nodes are in that cell and they pass the minimum group.
3. Each node that is still left goes to the centre of its country if the nodes left in that
   country pass the minimum group. `min_cell_nodes` does not apply here: the country names no
   place.
4. Nodes that fit nowhere are in no cell. `meta.privacy` counts one withheld group per country
   with such nodes.

Consequences:

- A node is in at most one cell. Counts of different cells never overlap, so one cell cannot be
  subtracted from another to isolate a node.
- A country cell can hold fewer than `min_cell_nodes` nodes, but never a group below the minimum.
  It reveals the country and nothing about the place.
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

Counts per country and per network are published when the group passes the minimum group (see
above). Measured values also follow the honesty thresholds of `backend/internal/chq`: an aggregate
that rests on fewer than 3 nodes or fewer than 2 networks has the state `insufficient_data` and its
numbers are `null`. For an aggregate that is scoped to one network the network threshold does not
apply, the node threshold does. Regions of a country (`CountryDetail.regions`) are listed only when
at least `min_cell_nodes` nodes are in them and the region passes the minimum group.

## Community pages

The community routes (`/api/v1/community/*`) apply the same gate (`backend/internal/community`):

- the coverage map marks a country below the minimum with `suppressed: true` and zero counts, and
  leaves out network types per country that are below it,
- a need whose scope is below the minimum has `suppressed: true` and `nodes_current: 0`,
- a feed event about a country ("first node in X", "need closed") without a name is shown only
  while the country passes. With a name, the owner chose to show the country.

The demo transport (`packages/api-client/src/demo/privacy.ts`) applies the rule with the default
`k` to its countries, networks, regions and cells.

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
