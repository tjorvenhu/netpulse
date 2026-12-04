# Coverage score

The coverage score says how well the online nodes cover the Internet. It is a number from 0 to 100,
built from five components. Every component has a formula on this page, and the report shows the
value and one sentence of explanation for each.

The score is a planning aid. It answers "where should the next node go". It is not a measure of the
quality of the measurements.

Code: `backend/internal/coverage` (`Compute`), country table and grid: `backend/internal/geo`.

## Which nodes count

The fleet is every node that was accepted and not taken out: nodes with status `pending`,
`quarantined`, `revoked` or `retired` are left out everywhere. A node is online while its status is
`online` or `degraded`. Only online nodes count for the score.

## Formula

```
score = 0.30 × geographic_breadth
      + 0.25 × network_diversity
      + 0.20 × access_mix
      + 0.10 × ipv6
      + 0.15 × target_observation
```

Every component is between 0 and 100. Component values and the score are rounded to one decimal.

### Geographic breadth (weight 0.30)

How much of the world's Internet users have enough nodes near them.

For every country with a population, the number of nodes it wants is

```
wanted = max(1, round( sqrt(internet_users / 1,000,000) + sqrt(area_km2 / 1,000,000) ))
```

The square roots make the need grow slowly: a hundred times the users want ten times the nodes.
The area term gives large countries more than one place to measure from. With the country table of
this version, 246 countries want 846 nodes in total, the most in China (39).

```
geographic_breadth = 100 × Σ over countries ( users_of_country / users_of_world × min(1, nodes / wanted) )
```

A country with all wanted nodes contributes its full share of the world's Internet users. More
nodes than wanted add nothing here. A node whose country is unknown does not count.

### Network diversity (weight 0.25)

How many independent networks the nodes are in, and whether a few networks hold most of them.

```
breadth   = min(1, distinct_networks / 100)
effective = 1 / Σ over networks (share_of_nodes²)
evenness  = min(1, effective / (nodes_with_known_network / 2))
network_diversity = 100 × breadth × (0.5 + 0.5 × evenness)
```

`effective` is the number of equally large networks that would be as concentrated as the real
distribution. Evenness is full when the nodes are spread as if no network had more than two. One
hosting network with half of all nodes halves the component even with a hundred networks: 200
nodes, 100 of them in one network and 100 in a network each, give 52.0.

### Access networks (weight 0.20)

Problems of access networks are only visible from inside them. A fleet of data center nodes sees
the Internet from the wrong side.

```
access_mix = 100 × ( 0.7 × min(1, residential_share / 0.40) + 0.3 × min(1, mobile_share / 0.10) )
```

The shares are shares of all online nodes. The network type of a node comes from its autonomous
system (`RES`, `MOB`).

### IPv6 (weight 0.10)

```
ipv6 = 100 × min(1, share_of_online_nodes_with_IPv6 / 0.50)
```

### Target observation (weight 0.15)

Whether the fleet can do the job it has today.

```
target_observation = 100 × targets_with_enough_observers / measurable_targets
```

A target is measurable when it is approved, enabled, does not fail validation and was not merged.
It has enough observers when at least `min_nodes` online nodes hold an active assignment for it.
Without any measurable target the component is 0.

## Worked example

A world of four countries with 30 million Internet users, seven online nodes.

| Country | Users | Area km² | Wanted | Online nodes | Contribution |
|---|---|---|---|---|---|
| AA | 4 million | 1,000,000 | 2 + 1 = 3 | 3 | 4/30 × 1 = 0.1333 |
| BB | 1 million | 0 | 1 + 0 = 1 | 0 | 0 |
| CC | 16 million | 4,000,000 | 4 + 2 = 6 | 2 | 16/30 × 2/6 = 0.1778 |
| DD | 9 million | 250,000 | 3 + 0.5 = 3.5, rounded 4 | 2 | 9/30 × 2/4 = 0.15 |

- Geographic breadth: 0.4611, so 46.1.
- Network diversity: six nodes have a known network, three of them in one hosting network, three
  in a network each. Shares 1/2, 1/6, 1/6, 1/6. Sum of squares 1/3, effective 3, evenness
  min(1, 3 / 3) = 1, breadth 4/100. Component 100 × 0.04 × 1 = 4.0.
- Access networks: 2 of 7 residential, 1 of 7 mobile. 0.7 × 0.714 + 0.3 × 1 = 0.8, so 80.0.
- IPv6: 3 of 7. 0.4286 / 0.50 = 0.857, so 85.7.
- Target observation: 2 of 4 targets have their observers, so 50.0.

Score: 0.30 × 46.11 + 0.25 × 4 + 0.20 × 80 + 0.10 × 85.71 + 0.15 × 50 = 46.9.

This example is the test `TestComputeHandWorld`.

## Gaps

The report lists what is behind the score.

| List | Rule |
|---|---|
| `countries_without_nodes` | Countries with a population and no online node. Ordered by Internet users, largest first. |
| `underrepresented_countries` | Countries with at least one online node and fewer than half the wanted number. Largest shortfall first. |
| `overrepresented_asns` | Data center networks with more than 10 % of the online nodes and at least 3 nodes |
| `missing_network_types` | For every country with online nodes: `RES` and `MOB` if no node of that type is online there |
| `targets_under_observed` | Measurable targets with fewer online observers than `min_nodes`. At most 100, largest shortfall first. |
| `underrepresented_regions` | Countries of at least 1,000,000 km² with at least 4 located nodes, where one 8° cell of the grid holds more than 60 % of them |
| `missing_eyeball_asns` | For every country with online nodes: those of its 5 largest residential and mobile networks (by announced IPv4 prefixes in `autonomous_systems`) that have no node. At most 100. |
| `countries_without_ipv6` | Countries with at least 2 online nodes, none of them with IPv6 |

The last three lists are additions to the API contract.

## Country table

`backend/internal/geo/countries.csv`, generated by `gen_countries.go` from:

- GeoNames country info (CC BY 4.0): name, continent, area.
- World Bank Open Data (CC BY 4.0): population (`SP.POP.TOTL`) and individuals using the Internet
  in percent of the population (`IT.NET.USER.ZS`), the most recent published value per country.

Internet users of a country are population times the published share. The World Bank publishes no
share for 36 of the 250 entries: small territories, and Taiwan. For these the share of all other
countries together (weighted by population) is used. That is an estimate, and
`Country.InternetUsers` says so in its second result. Entries without a population, such as
Antarctica, are not part of the score. Two states that no longer exist and that GeoNames still
lists (Serbia and Montenegro, Netherlands Antilles) are left out by the generator, because their
people are counted in the successor states.

To update the table, download the three files as described at the top of `gen_countries.go`, run
it, and review the difference. The downloads do not belong in the repository.

## Map cells and k-anonymity

Positions of nodes are never published. The public map shows cells. The cells the public API
publishes are its own (1 degree, then 5 degrees, then the country, rules in
`api/privacy-aggregation.md`). `coverage.Service.Map` and `geo.Grid.Anonymize` are a second,
coarser grid for the admin view and for analyses:

- The grid has cells of 2° of latitude at its finest level, about 220 km. Three coarser levels
  double the size each time: 4°, 8°, 16°.
- Cells are wider toward the poles, where a degree of longitude is short: twice as wide from 60°,
  four times from 75°, eight times from 82°.
- A cell is only shown with at least 3 nodes (`geo.DefaultK`). Nodes in a smaller cell move to the
  next coarser level and are grouped again. What is left after the coarsest level is grouped by
  country (cell `cc-DE`). Nodes that are still fewer than 3 in their country are in no cell. They
  count in totals only.
- Hidden nodes (`public_visibility = 'hidden'`) and platform anchors are in no cell and do not
  count towards any. Anchors are published one by one by the public API.
- A cell carries its centre, the number of nodes, how many are online, how many have IPv6, and the
  count per network type. Node IDs stay on the server (`MapCell.NodeIDs` is not part of the JSON
  form). They are there so that the API can attach measurement results to a cell.

`geo.Grid.Anonymize` guarantees, and its tests check for random fleets, that no group is smaller
than k and that every node is in exactly one group or in none.

## Snapshots

Every 5 minutes `Service.Run` writes the fleet to the ClickHouse table `coverage_snapshots`: one
row per country and network type with the nodes online, nodes in total, online nodes with IPv6 and
distinct networks. All nodes of the fleet count here, hidden ones included.

`cells` and `cell_counts` say where the online nodes of the row are: `cells` holds 1 degree cell
numbers from `geo.CellIndex` (row from the south pole times 360 plus column from the date line,
0 to 64799, the same function as `publicapi.CellIndex`), `cell_counts` the number of online nodes
of the row in each cell. The counts are raw: no merge, no minimum. Hidden nodes, platform anchors
and nodes without a position are in no cell. The table is input for the public API, which runs the
counts through its privacy merge before it publishes anything (`GET /replay`). Without ClickHouse
no snapshot is written and everything else works.

## Limits

- The score counts nodes, not what they can do. A node that only offers ping counts like a full
  node.
- The network type comes from the autonomous system. A residential line in a network classified
  as data center counts as data center.
- Wanted nodes per country follow users and area. They do not know where in a country people live.
  `underrepresented_regions` is a coarse substitute.
- The targets of the weights and thresholds (100 networks, 40 % residential, 10 % mobile, 50 %
  IPv6) are choices, not measurements. They are constants at the top of
  `backend/internal/coverage/coverage.go`.
