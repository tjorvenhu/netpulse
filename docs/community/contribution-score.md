# Contribution score

Code: `backend/internal/community/score.go` (pure functions), `recompute.go` (inputs and storage).
Tests: `score_test.go`. The formula below is the one the code computes. Change both in the same commit.

## What the score is

A number from 0 to 1000 per operator account. It is the sum of five components:

| Key | Maximum | Measures |
|---|---|---|
| `reliability` | 300 | uptime and heartbeat regularity |
| `data_quality` | 250 | trust score, agreement with other nodes, clock |
| `coverage` | 200 | how scarce the node's country and region are in the network |
| `network_diversity` | 150 | how scarce the node's network is, access type, IPv6 |
| `longevity` | 100 | length of unbroken contribution |

Each component has a value from 0 to 1. Points are `maximum * value`, rounded to 0.1. The score is the
sum of the rounded points.

The number of measurements and the traffic of a node are not inputs. `public_visibility` (hidden or
not) is not an input either. Both are covered by tests (`TestVolumeIsNotAnInput`,
`TestHiddenNodesScoreTheSame`).

## Which nodes count

A node counts when all of this holds. Otherwise the owner sees the reason.

| Code | Condition |
|---|---|
| `node_pending` | status `pending` |
| `node_quarantined` | status or trust level `quarantined` |
| `node_revoked` | status or trust level `revoked` |
| `node_retired` | status `retired` |
| `trust_pending` | trust level `pending` |
| `never_online` | no heartbeat yet |
| `too_young` | registered fewer than `min_node_age_days` days ago (default 7) |

A node at trust level `reduced` counts with half weight: all five of its values are multiplied by 0.5.
A node at `trusted` counts in full.

## Values of one node

All values are between 0 and 1.

### Reliability

```
curve(u) = 0                              for u <= 0.90
         = 0.7 * (u - 0.90) / 0.09        for 0.90 < u < 0.99
         = 0.7 + 0.3 * (u - 0.99) / 0.009 for 0.99 <= u < 0.999
         = 1                              for u >= 0.999

reliability = 0.45 * curve(uptime_30d)
            + 0.25 * curve(uptime_90d)
            + 0.20 * heartbeat_stability
            + 0.10 * (1 - min(interruptions_30d, 10) / 10)
```

Without heartbeat history the value is 0. If the 90-day uptime is unknown, the 30-day uptime is used
in its place. If heartbeat stability or interruptions are unknown, that part is left out and the
remaining weights are scaled to add up to 1.

How the inputs are measured:

- Uptime is the share of 5-minute intervals with at least one heartbeat in status `online`,
  `degraded` or `updating`. The running interval and the interval in which the node registered are
  not counted. A day on which no node at all sent a heartbeat is treated as a gap in the data, not
  as downtime.
- Heartbeat stability is the share of heartbeats that arrived at most 150 seconds after the previous
  one, over 30 days.
- An interruption is a gap of more than 10 minutes between two heartbeats, counted over 30 days.

The heartbeat history is copied from ClickHouse (`node_metrics`, kept 30 days) into the PostgreSQL
table `node_uptime_daily`, so that 90 days are available. Without ClickHouse no new history arrives.

### Data quality

```
clock     = clamp(1 - (|clock_offset_ms| - 50) / 950, 0, 1)
agreement = clamp(1 - (expected - own - 0.02) / 0.10, 0, 1)

data_quality = 0.50 * trust_score / 100
             + 0.30 * agreement
             + 0.20 * clock
```

`own` is the success rate of the node over the last 24 hours. `expected` is the success rate that
all nodes together reach on the same targets. Only targets measured by at least 3 nodes and only
results with quality 50 or higher enter. A node with fewer than 30 such results has no agreement
value. The value is refreshed at most once per hour and is unknown when older than 3 hours.

Unknown parts are left out and the remaining weights are scaled to add up to 1.

### Coverage

The population is all validated nodes with a heartbeat in the last 7 days, of every operator and of
the platform.

```
scarcity(n, k) = k / (k + n - 1)

coverage = 0.60 * scarcity(N_country, T_country)
         + 0.25 * region_term
         + 0.15 * need_bonus
```

- `N_country` is the number of population nodes in the node's country, this node included.
- `T_country` is the number of nodes wanted there: `ceil(1.5 * sqrt(population in millions))`, at
  least 2 and at most 40. Countries below 500,000 inhabitants want 1. See `coverage-needs.md`.
- `region_term` is `scarcity(N_region, 2)` for a node with a known subdivision in a country for which
  subdivisions are tracked (US, CA, BR, AU, CN, IN, ID, RU, ZA). Otherwise it equals the country term.
- `need_bonus` is 1 when the node closed at least one coverage need in the last 180 days, else 0.

A node without a known country has coverage 0.

### Network diversity

```
access = 1 for RES and MOB, 0.5 for ENT and EDU, 0.15 for DC, 0 for unknown
ipv6   = 0                                   without working IPv6
       = 0.5 + 0.5 * (1 - (V + 1) / (O + 2)) with working IPv6

network_diversity = 0.45 * scarcity(N_asn, 2) + 0.30 * access + 0.25 * ipv6
```

`N_asn` is the number of population nodes in the node's ASN, this node included. A node without a
known ASN gets 0 for that term. `O` is the number of other population nodes in the country, `V` how
many of them have working IPv6.

### Longevity

```
longevity = min(days_of_unbroken_contribution / 730.5, 1)
```

The period starts when the recomputation first sees the node counting and active. It ends, and
starts again from zero, when the node stops counting or has sent no heartbeat for more than 7 days.

## From nodes to the operator score

Adding nodes at the same vantage point must not multiply the score. The aggregation has three steps.

1. **Perspectives.** Two counted nodes of one operator belong to the same perspective when they share
   the same ASN, country and city, or the same IPv4 /24, or the same IPv6 /48. The relation is
   transitive. Inside a perspective the strongest node counts in full. The next node adds 5 % of its
   own values, the one after 2.5 %, then 1.25 %, and so on. All further nodes together add less
   than 10 %.
2. **Same network.** Perspectives in the same ASN are ordered by what they are worth. The r-th one is
   divided by r.
3. **Weights.** All perspectives are ordered by what they are worth after step 2. The j-th one has
   the weight `0.6 * 0.4^(j-1)`: 0.6, 0.24, 0.096, 0.0384 and so on. The weights of infinitely many
   perspectives add up to 1. Each component value of the operator is the weighted sum, capped at 1.

Consequences: one perfect perspective can reach 600 points, two independent ones 840, three 936.
Adding a counted node never lowers the score (`TestAddingANodeNeverLowersTheScore`), and every
further node at the same place adds less than the one before (`TestConcaveInNodeCount`).

## Worked example

These numbers are produced by `TestTenDataCenterNodesBelowThreeResidentialNodes`.

**Operator A** runs ten nodes at one hosting provider in Germany, in ten cities, all in the same ASN.
Each has 99.95 % uptime, trust score 95, working IPv6, clock offset 0 and 730.5 days of contribution.
The rest of the network has 40 data center nodes in Germany in 8 ASNs, half of them with IPv6.

**Operator B** runs three residential nodes in Mongolia, Kyrgyzstan and Tajikistan. Uptime is 99.5 %
over 30 days and 99.3 % over 90 days, trust score 90, two interruptions each, working IPv6, clock
offset 0 and 730.5 days of contribution. Each node is the only one in its country and its network.

| Component | A value | A points | B value | B points |
|---|---|---|---|---|
| Reliability | 0.7662 | 229.9 | 0.8143 | 244.3 |
| Data quality | 0.7389 | 184.7 | 0.8691 | 217.3 |
| Coverage | 0.1447 | 28.9 | 0.7956 | 159.1 |
| Network diversity | 0.2324 | 34.9 | 0.8775 | 131.6 |
| Longevity | 0.7662 | 76.6 | 0.9360 | 93.6 |
| **Score** | | **555.0** | | **845.9** |

A has 10 perspectives, B has 3. A's ten perspectives are in one ASN, so step 2 divides them by 1, 2,
3 and so on. If A's ten nodes stand in one city, they form 1 perspective and the score is 444.9.

A single node computed by hand (`TestScoreSingleNodeByHand`): residential, the only node in Mongolia
and in its ASN, working IPv6, perfect uptime, trust score 100, 730.5 days. Node values are
1, 1, 0.85, 0.9375 and 1. With the weight 0.6 of the first perspective the component values are
0.6, 0.6, 0.51, 0.5625 and 0.6. Points: 180 + 150 + 102 + 84.4 + 60 = 576.4.

## Rankings and eligibility

A contributor can be ranked when the account is not hidden by an administrator, at least one node
counts, and the account is at least `min_account_age_days` old (default 14). The owner sees the
reason otherwise: `hidden_by_admin`, `no_counted_node`, `account_too_young`.

A contributor is listed only with a public profile, the switch `on_leaderboard`, and no exclusion by
an administrator. Ranks are assigned among the listed only. Ties are broken by the earlier first
node, then the lower member number, then the user id, so the order is the same on every run.

| Board | Order |
|---|---|
| `overall` | score |
| `reliability` | value of the reliability component |
| `coverage` | points for coverage plus network diversity |
| `newcomers` | score, among contributors whose first node was validated in the last 90 days |

With `period=30d` the boards are ordered by the last 30 days: points gained (`overall`), mean uptime
(`reliability`), points gained for coverage and network diversity (`coverage`), first node validated
in the last 30 days (`newcomers`). Every board states how many contributors take part without being
listed.

## Against gaming

| Measure | Where |
|---|---|
| Nodes at the same place form one perspective, further nodes there add almost nothing | step 1 above |
| Perspectives in one ASN are divided by their rank, all perspectives are weighted concavely | steps 2 and 3 |
| A node counts only after `min_node_age_days` and after validation | "Which nodes count" |
| Measurement count and traffic are not inputs | `TestVolumeIsNotAnInput` |
| Trust multiplies: `reduced` halves all values, `quarantined` and `pending` count nothing | "Which nodes count" |
| Every component has a fixed maximum, the score cannot pass 1000 | table at the top |
| Ranks exist only for public profiles with `on_leaderboard` | "Rankings and eligibility" |
| Rarity is recomputed on every run and falls when a region fills up | "Coverage" |
| Suspicious patterns become flags for administrators, never an automatic penalty | below |

## Signals for administrators

Flags are shown in the admin views only. They never change a score.

| Code | Raised when |
|---|---|
| `prefix_cluster` | 4 or more nodes of the account share one /24 or /48 |
| `enrollment_burst` | 4 or more nodes were registered within 10 minutes |
| `identical_capabilities` | 5 or more nodes report an identical capability set |
| `score_jump` | the score is at least 200 and rose by 150 or more since the previous day |

## Recomputation

`Recompute` loads all nodes that are not retired, computes everything with the pure functions and
writes the result in batches inside one transaction. A PostgreSQL advisory lock makes it
single-flight across processes. A second caller gets `ErrAlreadyRunning`. `Run` repeats it every
`recompute_interval_sec` seconds (default 900).

Without ClickHouse, measurement counts, traffic, success rate and agreement are unknown and are
reported as `null`, never as 0.

## Known limits

- The bonus for a closed need enters the score with the run after the one that closed the need.
- When two perspectives of an operator are worth almost the same, a very small change of an input can
  swap their order. The score stays the same within rounding, but points move between components by
  a few points. Seen in `TestRecomputeAtModerateScale`.
- `validated_at`, `contributing_since` and `trusted_since` start when the recomputation first
  observes the state. A node that was validated before this package ran starts at the first run.
