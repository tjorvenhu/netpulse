# Trust and data quality of nodes

Community nodes are run by people the platform does not know. This document defines how much the
platform relies on the data of each node, how that is computed, and what follows from it.

Status: implemented, with the deviations listed in "Implementation and deviations" at the end.
The engine is `backend/internal/trust`. It runs in the `intelligence` role every
`trust.interval_sec`, single-flight across processes (advisory lock `NP_TRS`, loop `trust` in
`intelligence_loop_state`). The schema has the columns (`nodes.trust_level`, `nodes.trust_score`,
the table `node_trust_scores`, `measurements.node_trust`, `measurements.quality`); migration
`0010_trust.sql` adds the state the rules carry between runs. Every threshold below is a default
of a setting under `trust.*` in `system_settings` ("Settings"). The shapes of the component
formulas (the 0.50 and 0.45 of `uptime` and so on) are part of the formulas and fixed in code.

## What a trust score is and is not

A trust score says how consistent a node's behaviour has been with what honest, working nodes do.
It is computed from behaviour only. It is not a guarantee.

- A node with a high score can start lying tomorrow. The score reacts within hours, not at once.
- A patient attacker can run honest nodes for weeks to earn trust. The score does not prevent
  that. What limits the damage is that conclusions need independent networks (distinct ASNs), not
  node counts.
- A low score does not mean a dishonest operator. Most low scores come from bad connectivity, a
  wrong clock or a wrong location estimate.

## Levels

`nodes.trust_level` has five values. The product description uses longer names for three of
them: pending validation is `pending`, quarantine is `quarantined`, revocation is `revoked`.

| Level | Meaning | Scheduling | Cap on `quality` | In public rollups | In incident detection | Counted publicly as a node |
|---|---|---|---|---|---|---|
| `pending` | new, under validation | reference tasks, plus plans whose `node_selector.min_trust` is `pending` | 40 | no | no | no |
| `trusted` | validated, behaves normally | everything | 100 | yes | yes, as a reliable node | yes |
| `reduced` | validated, currently below standard | everything, with half the selection weight | 70 | yes | yes, but not as a reliable node | yes |
| `quarantined` | data not credible or suspected abuse | reference tasks only | 20 | no | no | no |
| `revoked` | identity revoked | none. Requests are refused with `revoked` | not applicable | no | no | no |

Order for `min_trust` comparisons: `revoked` is lowest, then `quarantined`, `pending`, `reduced`,
`trusted`.

Rows with `quality` below 50 are stored but left out of the rollups `agg_1m` to `agg_1d` by the
materialized views. The caps 40 and 20 are below that line on purpose. The data of a pending or
quarantined node stays visible to the trust engine (raw table, `agg_node_1h`) and to the node's
owner, and to nobody else.

A node enrolled with an enrollment token whose `auto_approve` is true and whose `ownership` is
`platform` starts as `trusted`. It is scored like every other node and can be demoted. All other
nodes start as `pending`.

## Reference measurements

The score needs a ground truth. The platform has none, so it uses agreement between independent
nodes on targets that are known to be stable.

- Reference targets are approved targets with category `reference` or `anchor`, and all targets
  measured through plans with bucket `global_reference`.
- Every node gets reference tasks, at every trust level except `revoked`. A quarantined node gets
  nothing else. That is what makes recovery measurable.
- A comparison is made per reference target, measurement type, IP version and 5 minute window.

For one window:

1. Peers are all other nodes with `trust_level = 'trusted'` that measured the same target, type
   and IP version in the window.
2. The window is usable when there are at least 5 peers in at least 3 distinct ASNs. Otherwise it
   is skipped.
3. Let `p` be the share of successful peer results. If `p >= 0.9` the expected outcome is
   success. If `p <= 0.1` the expected outcome is failure. Otherwise the target is in an unclear
   state and the window is skipped.
4. The node agrees when the majority of its own results in the window has the expected outcome.
5. If the expected outcome is success and the node succeeded, its latency is checked against
   physics (next section). An impossible latency turns the agreement into a disagreement.

`agreement = agreeing windows / usable windows` over the last 7 days, or since `first_result_at`
for younger nodes.

### Latency floor

Light in fibre covers about 200 km per millisecond. A round trip over a distance of `d` km cannot
take less than `d / 100` ms.

A result is impossible when all of these hold:

- the target is not anycast and has coordinates,
- the node has coordinates,
- the great circle distance `d` between them is more than 500 km,
- `latency_ms < 0.7 * d / 100`.

The factor 0.7 and the 500 km minimum absorb the error of IP-based location. An impossible
result means that the node is not where the platform thinks it is, or that the value is made up.
Both make the data wrong for its place. The first response is therefore a location warning to
the operator, not an accusation.

### Bootstrapping

With fewer than 5 trusted nodes in 3 ASNs no window is usable. Then `agreement` is unknown for
every node, and no node can be promoted automatically. An operator promotes the first nodes by
hand (node action `approve`) or enrolls platform nodes with a token. This is intended: a network
cannot vouch for itself before it exists.

## The score

`trust_score` is a number from 0 to 100, stored with one decimal.

```
score = sum over components of weight * value
```

Each component has a value from 0 to 1. A component that lacks the data it needs is unknown. An
unknown component enters the sum with 0.5 and is left out of the stored `components` object.
`clamp(x)` limits `x` to the range 0 to 1.

| Key | Weight | Window | Needs | Value |
|---|---|---|---|---|
| `uptime` | 15 | 7 days | 24 hours of age | `clamp((u - 0.50) / 0.45)` |
| `reference_agreement` | 30 | 7 days | 50 usable windows | `clamp((a - 0.80) / 0.18)` |
| `clock` | 10 | 24 hours | 10 heartbeats with an offset | `clamp((2000 - m) / 1900)` |
| `error_rate` | 15 | 24 hours | 100 results | `1 - clamp(e / 0.20)` |
| `network_stability` | 10 | 7 days and 24 hours | 24 hours of age | `1 - clamp(s)` |
| `version` | 5 | now | one release on the node's channel | 1, 0.5 or 0 |
| `distribution` | 10 | 24 hours | 100 results | `1 - clamp(d)` |
| `perspective` | 5 | now | a known ASN | `1 / sqrt(n)` |

The weights add up to 100.

### `uptime`

`u = heartbeats received / heartbeats expected`, from the rows in `node_metrics`. Expected is the
window length divided by the heartbeat interval. Time in which the node was paused by its
operator or in `maintenance` is taken out of the window. `u` is capped at 1.

The value is 0 at 50 percent uptime and 1 at 95 percent or more. A home connection that is
offline one hour per day still gets the full value.

### `reference_agreement`

`a` is the agreement defined above. The value is 0 at 80 percent and 1 at 98 percent or more.
This is the heaviest component, because it is the only one that compares the node's data with
other nodes' data.

### `clock`

`m` is the median of the absolute `clock_offset_ms` over the last 24 hours, in milliseconds. The
value is 1 up to 100 ms and 0 from 2,000 ms.

The ingest worker corrects `started_at` by the known offset. A large offset still matters: it
shifts results into the wrong bucket when the offset itself is unstable.

### `error_rate`

Compare the node with trusted peers on the same targets.

- `f_node` is the share of the node's results in the last 24 hours with `success = 0`. Results
  with the error classes `blocked_by_policy`, `local_limit`, `unsupported`, `expired` and
  `invalid_params` are left out. They say nothing about the network.
- `f_peer` is the failure share of trusted peers on the same targets, weighted by how often the
  node measured each target.
- `e = max(0, f_node - f_peer)`.

The value is 1 when the node fails no more often than its peers and 0 when it fails 20
percentage points more often. A node inside a network that really has an outage fails more than
distant peers. That lowers its score for a while and is accepted: the score recovers, and one
day of 15 weight points cannot push a healthy node below a threshold by itself.

### `network_stability`

```
s = 0.30 * asn_changes_7d
  + 0.03 * max(0, address_changes_7d - 7)
  + 2.0  * local_network_share_24h
```

- `asn_changes_7d`: how often the node's ASN changed, from `node_networks`.
- `address_changes_7d`: rows in `node_networks` for the node's main address family. One change
  per day is normal for residential lines and is free. For nodes with `network_type = 'MOB'`
  this term is zero.
- `local_network_share_24h`: share of results with error class `local_network` (the node itself
  had no connectivity).

### `version`

| Situation | Value |
|---|---|
| The node runs the newest available release of its channel, or the one before it | 1 |
| Older, the installed release is not withdrawn, and the protocol version is still supported | 0.5 |
| The installed release is withdrawn, or the newest release of the channel is more than 180 days newer | 0 |

### `distribution`

Signs of fabricated or broken data in the last 24 hours. `d` is the sum of the penalties.

| Signal | Penalty |
|---|---|
| Impossible latency (see "Latency floor"), on any target, not only reference targets | 0.1 per result |
| Repeated values: more than half of the ping results for one target repeat the minimum, mean and maximum of the previous result exactly, with at least 50 results | 0.5 |
| No variance: the standard deviation of latency over at least 50 results to a target more than 500 km away is below 0.01 ms | 0.5 |
| Rejected uploads: `r` is the share of the node's uploaded results that the API rejected as `schema`, `timestamp` or `not_assigned` | `5 * max(0, r - 0.02)` |

Only authenticated behaviour counts. Requests that fail signature verification are never
attributed to a node. Anyone can send a bad signature with someone else's node ID in the header,
and that must not be a way to damage a node's score.

### `perspective`

`n` is the number of online nodes with level `trusted` or `pending` that share this node's ASN
and country, the node included. The value is `1 / sqrt(n)`: 1 for the only node of a network in
a country, 0.5 for one of four, 0.1 for one of a hundred.

This component says nothing about honesty. It is in the score because the scheduler uses the
score to choose between otherwise equal nodes, and a rare vantage point should win that choice.
With 5 of 100 points it cannot lift a failing node over a threshold.

## Level transitions

The engine evaluates every node every 15 minutes (`trust.interval_sec = 900`).

| From | To | Condition |
|---|---|---|
| `pending` | `trusted` | all of: at least 72 hours since `first_result_at`. At least 200 usable reference windows with agreement of at least 0.95. Median absolute clock offset of at most 500 ms. Score of at least 70. No Sybil flag. Status is not `quarantined` |
| `pending` | `trusted` | node action `approve` by an operator |
| `trusted` | `reduced` | any of: score below 55 in two consecutive runs. Agreement below 0.90 with at least 100 usable windows. Median absolute clock offset above 2,000 ms over the last hour. Member of a soft-flagged Sybil group of 3 or more |
| `reduced` | `trusted` | for 24 hours without interruption: score of at least 70, agreement of at least 0.95, clock within 500 ms, no Sybil flag |
| `pending`, `trusted`, `reduced` | `quarantined` | any of: score below 30 in two consecutive runs. Agreement below 0.70 with at least 100 usable windows. 10 or more impossible results in 24 hours. Hard Sybil flag. More than 5 percent of uploaded results in one hour were for tasks never assigned to the node. Node action `quarantine` |
| `quarantined` | `pending` | node action `release_quarantine` only. The 72 hour clock restarts at the release |
| any | `revoked` | node action `revoke` only. Final |

```mermaid
stateDiagram-v2
  [*] --> pending: enrollment without trusted token
  [*] --> trusted: platform token with auto approve
  pending --> trusted: validation passed or operator approves
  trusted --> reduced: below standard
  reduced --> trusted: 24 hours within standard
  pending --> quarantined: not credible or flagged
  trusted --> quarantined: not credible or flagged
  reduced --> quarantined: not credible or flagged
  quarantined --> pending: operator releases
  pending --> revoked: operator revokes
  trusted --> revoked: operator revokes
  reduced --> revoked: operator revokes
  quarantined --> revoked: operator revokes
  revoked --> [*]
```

Thresholds in one place:

| Setting | Default |
|---|---|
| `trust.promote_score` | 70 |
| `trust.demote_score` | 55 |
| `trust.quarantine_score` | 30 |
| `trust.validation_hours` | 72 |
| `trust.validation_min_windows` | 200 |
| `trust.promote_agreement` | 0.95 |
| `trust.demote_agreement` | 0.9 |
| `trust.quarantine_agreement` | 0.7 |
| `trust.promote_clock_ms` | 500 |
| `trust.demote_clock_ms` | 2000 |
| `trust.impossible_results_24h` | 10 |
| `trust.unassigned_share` | 0.05 |
| `trust.max_auto_quarantine_share` | 0.1 |
| `trust.max_auto_quarantine_nodes` | 3 |
| `trust.recovery_hours` | 24 |

The gap between 55 and 70 is hysteresis. A node whose score moves around 60 does not change
level every run. "Two consecutive runs" is counted in `node_trust_state.below_demote_runs` and
`below_quarantine_runs`, "24 hours without interruption" in `node_trust_state.standard_since`.
`trust.unassigned_share` is registered but not evaluated (see the deviations).

### Settings

The other settings of the engine. A stored value that cannot be decoded keeps the default and
is logged. Weights that do not add up to 100 are scaled so that they do.

| Setting | Default | Meaning |
|---|---|---|
| `trust.interval_sec` | 900 | cadence of the engine |
| `trust.weight_uptime` | 15 | weight of `uptime` |
| `trust.weight_reference_agreement` | 30 | weight of `reference_agreement` |
| `trust.weight_clock` | 10 | weight of `clock` |
| `trust.weight_error_rate` | 15 | weight of `error_rate` |
| `trust.weight_network_stability` | 10 | weight of `network_stability` |
| `trust.weight_version` | 5 | weight of `version` |
| `trust.weight_distribution` | 10 | weight of `distribution` |
| `trust.weight_perspective` | 5 | weight of `perspective` |
| `trust.agreement_days` | 7 | days of reference comparisons that make up the agreement |
| `trust.reference_window_sec` | 300 | length of one comparison window |
| `trust.min_peers` | 5 | trusted peers a usable window needs |
| `trust.min_peer_asns` | 3 | distinct ASNs among them |
| `trust.expect_success_share` | 0.9 | peer success share from which success is expected |
| `trust.expect_failure_share` | 0.1 | peer success share up to which failure is expected |
| `trust.agreement_min_windows` | 50 | usable windows the component `reference_agreement` needs |
| `trust.decision_min_windows` | 100 | usable windows the demotion and quarantine rules on agreement need |
| `trust.floor_factor` | 0.7 | share of the physical latency floor below which a result is impossible |
| `trust.floor_min_distance_km` | 500 | distance from which the latency floor is checked |
| `trust.shared_prefix_min_nodes` | 4 | nodes in one /24 or /48 that fire I1 |
| `trust.burst_min_nodes` | 5 | enrollments in one ASN within 24 hours that I2 always tolerates |
| `trust.burst_share` | 0.2 | share of the nodes already in the ASN that I2 tolerates |
| `trust.sync_window_sec` | 600 | window of synchronized enrollments (I3) |
| `trust.sync_asn_min_nodes` | 5 | enrollments of one ASN within the window that fire I3 |
| `trust.sync_any_min_nodes` | 10 | enrollments with one fingerprint within the window that fire I3 |
| `trust.sybil_memory_days` | 7 | days an enrollment indicator keeps firing |
| `trust.sybil_soft` | 1.5 | group score of the soft flag |
| `trust.sybil_hard` | 3 | group score of the hard flag |
| `trust.correlated_days` | 7 | days of offline periods and agent starts that I5 compares |
| `trust.offline_gap_sec` | 300 | heartbeat gap from which a node counts as offline for I5 |
| `trust.offline_jaccard` | 0.8 | Jaccard similarity of the offline minutes of two nodes that fires I5 |
| `trust.offline_min_periods` | 3 | separate periods two nodes must have been offline together for I5 |
| `trust.correlated_platform_share` | 0.5 | share of nodes offline in one minute above which the minute is a platform gap and left out of I5 |
| `trust.start_sync_sec` | 5 | distance of two agent starts that counts as one occasion for I5 |
| `trust.start_sync_min_occasions` | 3 | occasions of synchronized agent starts that fire I5 |
| `trust.history_days` | 90 | days hourly rows of `node_trust_scores` are kept |
| `trust.level_change_days` | 400 | days level changes in `node_trust_scores` are kept |

The minimum data of the components (24 hours of age, 10 heartbeats with an offset, 100 results,
50 results per target for the repetition and variance signals, 5 heartbeats with an offset in
the last hour for the clock rule) are constants of the formulas, not settings.

`trust.validation_hours` must stay below the raw data retention (`retention.raw_days`, default 7
days), because validation reads raw rows.

### Safeguards against the engine itself

- **Mass demotion stop.** If the automatic rules would quarantine more than 10 percent of the
  trusted nodes, or more than 3 nodes when the network is small, within one hour, the engine
  quarantines none of them, raises a platform alert and waits for an operator. Many nodes
  failing the same check at once points at a reference target or at the platform, not at the
  nodes.
- **Platform incidents pause the engine.** While an incident of category
  `measurement_infrastructure` is open, no level changes automatically.
- **No silent recovery from quarantine.** Only a person releases a node.
- **No automatic revocation.** Revocation destroys an identity. A person decides it.

## Sybil indicators

One operator can run many nodes and present them as many independent observers. The platform
cannot prove who runs a node. It can notice when nodes are not independent.

### Perspective groups

Nodes that share a /24 (IPv4) or a /48 (IPv6) form one perspective group, whoever owns them.
That is not an accusation: three nodes in one home are three nodes at one vantage point. A group
counts once wherever independence matters, and only its highest-scoring member gets
non-reference work from plans that ask for distinct perspectives.

### Indicators

| ID | Indicator | Fires when | Weight |
|---|---|---|---|
| I1 | Shared prefix | 4 or more nodes share a /24 or a /48 | 1 |
| I2 | ASN burst | new enrollments in one ASN within 24 hours exceed the larger of 5 and 20 percent of the nodes already in that ASN. Applies to the new nodes | 1 |
| I3 | Synchronized enrollment | 5 or more nodes of one ASN registered within 10 minutes, or 10 or more nodes from anywhere within 10 minutes with the same capability fingerprint | 1 |
| I4 | Identical capability fingerprint | all members of a group formed by another indicator have the same fingerprint. Never fires alone: every Raspberry Pi with the same image looks the same | 0.5 |
| I5 | Correlated behaviour | two nodes whose offline minutes over 7 days overlap with a Jaccard similarity of at least 0.8 over at least 3 separate offline periods, or whose agent start times fall within 5 seconds of each other on at least 3 occasions. Pairs are joined into groups | 1.5 |

The capability fingerprint is the SHA-256 of: `os`, `os_family`, `os_version`, `arch`, `runtime`,
`cpu_cores`, `memory_mb` rounded to 256, the sorted list of measurement types, and the agent
version. It is computed on the server from `nodes.capabilities` and the agent columns.

### What they trigger

The weights of all indicators that fire for a group are added.

| Group score | Flag | Effect |
|---|---|---|
| below 1.5 | none | the group counts as one perspective. Nothing else |
| 1.5 to below 3 | soft | `health = 'suspicious'` for the members. A `node_events` row of kind `security` with the indicators and the group members. No member is promoted to `trusted`. If the group has 3 or more trusted members, they become `reduced`. The group is listed in the operations center (`GET /api/admin/v1/trust`) |
| 3 or more | hard | all members except platform nodes are quarantined. An event on `np.events.node.status` and a notification to operators |

A single indicator other than I5 never reaches the soft threshold. Honest nodes share prefixes
(carrier-grade NAT, a university, a hosting company) and honest communities enroll in bursts
(after a talk or a blog post).

A flag is cleared when no indicator has fired for the group for 7 days, or by an operator. Flags
are not stored in a table of their own. The engine recomputes the groups in every run from
`nodes` and `node_networks`. What persists is `nodes.health`, the `node_events` rows and the
level changes.

### What the indicators miss

An attacker who spreads nodes over many networks, enrolls them weeks apart and lets them fail at
different times passes all five. That attacker has paid for presence in many networks, which is
exactly what the platform measures. The remaining defence is the independence rule of incident
detection and the reference agreement of each single node.

## How trust reaches the data

### The `quality` column

The ingest worker writes two things into every measurement row:

- `node_trust`: the node's level at processing time.
- `quality = min(cap of the level, 100 - penalties)`.

The cap is the one in the level table: 100, 70, 40 or 20. The penalties (clock drift, late
arrival and others) are defined in `architecture/data-quality.md`. Trust never raises quality. It
only limits it.

Consequences:

- A result of a pending or quarantined node never enters a public rollup, whatever else is true
  about it.
- A result of a reduced node enters the rollups unless another penalty takes it below 50.
- The decision is made at insert time. Quarantining a node today does not remove what it
  contributed yesterday. Removing it needs a rebuild of the affected rollup partitions from raw
  data, which is possible within the raw retention only. The operations center should offer
  that rebuild for confirmed fabrication (planned, phase 4).

### Incident confidence

`architecture/incidents.md` owns the confidence formula. Trust supplies three inputs to it:

1. **Who is visible at all.** Detection reads the rollups. Pending and quarantined nodes are not
   in them.
2. **Who is a reliable node.** A reliable node is one whose rows carry `node_trust = 'trusted'`.
   Only reliable nodes count toward the number of independent affected ASNs. A reduced node can
   be affected, and is shown as affected, but cannot be the reason an incident is confirmed.
3. **What is independent.** One perspective group counts once. Independence is counted in ASNs,
   so a farm inside one network is one voice however many nodes it has.

The share of reliable nodes among the affected nodes also enters the coverage and quality term
of the confidence.

### Scheduling

The scheduler prefers higher scores between otherwise equal candidates, halves the selection
weight of reduced nodes, and gives quarantined nodes reference tasks only. Details:
`architecture/scheduler.md`.

### Contribution score

The community contribution score uses the trust level as a multiplier and ignores nodes that
are pending or quarantined (`community/contribution-score.md`). Trust is computed first and
knows nothing about contributor accounts or rankings.

## Storage and interfaces

| What | Where |
|---|---|
| Current level and score | `nodes.trust_level`, `nodes.trust_score` |
| History | `node_trust_scores`: one row per node and hour, and one row for every level change. `components` holds the values of the known components by key, each 0 to 1. A level change has `previous_level` and `rule` set (migration `0010_trust.sql`); hourly rows leave both empty |
| State between runs | `node_trust_state`: consecutive runs below a threshold, `standard_since`, time of the last hourly row, Sybil flag, and in `inputs` the raw figures of the last run (agreement, usable windows, clock medians, impossible results, the weakest component, the Sybil group with its evidence per indicator) |
| Agent starts (I5) | `node_agent_starts` (migration `0022_trust_agent_starts.sql`): one row per observed start of a node's agent, with the agent version and whether the version changed. Kept for `trust.correlated_days`, the newest row of a node always |
| Level changes | `node_events` with kind `status_change` (details `from`, `to`, `rule`, `reason`, `score`, `components`) or `security` (Sybil flag set or cleared), published on `np.events.node.status`. An automatic quarantine also sets `nodes.status = 'quarantined'`, so its event carries the status in `from` and `to` and the levels in `trust_from` and `trust_to`; the notification engine reports it as `node.quarantined` |
| Engine decisions | `audit_logs` with `actor_type = 'system'`, action `node.trust_level` per level change, `platform.trust_mass_quarantine_stop` when the mass demotion stop holds back quarantines |
| Operator decisions | `audit_logs` (`node.approve`, `node.quarantine`, `node.release_quarantine`, `node.revoke`) |
| Per result | `measurements.node_trust`, `measurements.quality` |
| Operations center | `AdminNodeDetail.trust`, `GET /api/admin/v1/trust` (score distribution, suspicious clusters, `sybil_groups`: the soft and hard flagged groups of the last run with members and evidence), node actions `approve`, `quarantine`, `release_quarantine`, `revoke`, and `POST /nodes/bulk` with `quarantine` for the members of a group |
| Owner | `ContributorNode.trust_level`, `trust_score`, and the reason when the node is not counted |

Example of `node_trust_scores.components`:

```json
{
  "uptime": 0.97,
  "reference_agreement": 1.0,
  "clock": 1.0,
  "error_rate": 0.92,
  "network_stability": 1.0,
  "version": 1.0,
  "distribution": 1.0,
  "perspective": 0.71
}
```

Score of this example: `15*0.97 + 30*1 + 10*1 + 15*0.92 + 10*1 + 5*1 + 10*1 + 5*0.71 = 96.9`.

## One run, step by step

```
if a platform incident is open: stop

for each node that is not revoked or retired:
    load windows: reference comparisons 7 d, node_metrics 7 d and 24 h,
                  agg_node_1h 24 h, node_networks 7 d, raw results 24 h where needed
    compute each component, or mark it unknown
    score = sum(weight * (value if known else 0.5))

build perspective groups from /24 and /48
evaluate indicators I1 to I5, add weights per group, derive soft and hard flags

for each node:
    target level = apply the transition table to (current level, score, inputs, flags)

if automatic quarantines in this run and the last hour exceed the mass demotion limit:
    drop all automatic quarantines of this run, raise a platform alert

in one transaction per node whose level or score changed:
    update nodes.trust_level, nodes.trust_score, nodes.health
    insert node_trust_scores (hourly, and on every level change)
    insert node_events for a level change or a new flag
    if the level changed: bump nodes.plan_version
```

The plan version must change with the level, because the level decides which tasks the node
gets.

## What the operator of a node sees

Trust must not be a black box for the person who runs the node. The contributor dashboard shows
the level, the score, and one plain sentence for the weakest component, for example "Clock is
1.4 seconds off. Check time synchronization on the host." It never shows how to pass the Sybil
indicators, and it does not show the thresholds of the `distribution` component.

## Limits

- The score rests on agreement with trusted peers. If most trusted nodes are wrong in the same
  way, the honest minority looks wrong. The mass demotion stop limits the damage, it does not
  remove the weakness.
- IP-based location is an estimate. The latency floor catches gross errors only.
- Reference targets are few and stable by choice. Agreement on them says little about how a
  node behaves on the targets that matter during an incident.
- 72 hours of validation delay every honest new node. That is the price of not publishing
  unvalidated data.
- The numbers in this document were chosen by reasoning, not from data. They must be revisited
  once the network has run for a few weeks and the distribution of real scores is known.

## Implementation and deviations

The engine in `backend/internal/trust` follows this document. Where the data or the rest of the
platform does not give what a rule needs, it does the nearest honest thing. These are the
differences.

### Operator decisions

- **Approve and release lead to `reduced`, not to `trusted` or `pending`.** The node actions of
  the admin API (`adminapi/node_actions.go`) set `trust_level = 'reduced'` on `approve` (from
  `pending`) and on `release_quarantine`. The engine then promotes the node with the rule from
  `reduced` to `trusted`: `trust.recovery_hours` within standard without interruption. That is
  stricter than "approve makes the node trusted" and takes the place of "the 72 hour clock
  restarts at the release".
- **Bootstrapping.** While fewer than `trust.min_peers` online trusted nodes in
  `trust.min_peer_asns` ASNs exist, no window is usable and agreement is unknown for every node.
  Then an unknown agreement does not block the way from `reduced` to `trusted`; otherwise the
  first approved nodes could never become trusted. As soon as the network can vouch, a reduced
  node needs at least `trust.agreement_min_windows` usable windows with agreement of at least
  `trust.promote_agreement`. From `pending` to `trusted` always needs the full validation.
- **Evidence before a decision does not count.** After an `approve` or `release_quarantine`
  (read from `audit_logs`), the node's own reference windows and impossible results count from
  the time of the decision on, and the counters of consecutive runs below a threshold restart.
  Without this, a released node would be quarantined again in the next run by the data that
  led to the quarantine.
- **A decision made during a run wins.** The engine locks the node row before it writes and
  changes the level only if level and status are still what it read.
- **An automatic quarantine sets the status too** (`nodectl.SetStatus`), like the operator's
  action. The agent gets a plan with reference tasks only (see "Scheduling of pending and
  quarantined nodes" below), the operator's `release_quarantine` applies, and the notification
  engine sends `node.quarantined`.

### Scheduling of pending and quarantined nodes

- **Reference work** is an assignment of a plan with bucket `global_reference` or one on a target
  with category `reference` or `anchor` (`scheduler.trustAllows`). Every level except `revoked`
  gets it, whatever the plan's `min_trust` says.
- **`pending`** gets reference work and the plans whose `node_selector.min_trust` is `pending`. A
  plan without `min_trust` admits `trusted` and `reduced` nodes only, no longer pending ones.
- **`quarantined`** gets reference work only from the scheduler. The plan the agent fetches
  (`agentapi/plan.go`) holds the same reference tasks and no one-off jobs, which would not be
  believed. Status `quarantined` alone has the same effect as the level.
- **Still stopped:** the global emergency stop, a paused node, status `revoked` or `retired` and
  level `revoked`.
- **Liveness.** The node monitor does not move a node out of status `pending` or `quarantined`, so
  the scheduler judges such nodes by `last_heartbeat_at`. Without a heartbeat a node gets nothing.
  After 5 minutes of silence it keeps its assignments for the offline grace period, then loses
  them. The 5 minutes are a fixed value in the scheduler (`silentAfter`), not a setting.

### Data the platform does not have

- **Rejected uploads** (`distribution`) and **uploads for tasks never assigned** (quarantine rule,
  `trust.unassigned_share`): the agent API counts rejections only in Prometheus, not per node.
  Both signals are left out. The setting is registered so that a stored value is not reported
  as unknown.
- **I5 (correlated behaviour)** is evaluated from two sources, both over `trust.correlated_days`:
  - *Offline minutes.* A node is offline where `node_metrics.heartbeat_gap_ms` is longer than
    `trust.offline_gap_sec`, and since its last heartbeat when that is longer ago. A node without
    any heartbeat in the period is offline throughout. Minutes in which more than
    `trust.correlated_platform_share` of the nodes registered at that time were offline are a
    platform gap (the controller, its database or the network in front of it) and are left out
    for everybody; otherwise an outage of the platform would tie all nodes together. A gap that
    cuts an offline period in two leaves two periods. A minute counts when the gap covers it
    completely.
  - *Agent starts.* The agent reports no start time, but every heartbeat carries `uptime_sec`.
    At every run the engine takes the last heartbeat of each node, computes received time minus
    uptime and stores the start in `node_agent_starts` when it differs from the newest stored
    start of the node by more than 10 seconds. A start whose agent version differs from that of
    the start before it is marked `after_update` and does not count: a release restarts agents
    of many operators within seconds. The engine runs every 15 minutes, so two restarts of one
    node within one interval are one start. An occasion is a start of one node within
    `trust.start_sync_sec` of a start of the other, counted in both directions, and the smaller
    count must reach `trust.start_sync_min_occasions`.

  Pairs that fire are joined into groups like the other indicators, and I4 applies to such a
  group as to any other. The comparison of offline minutes only looks at nodes with at least
  `trust.offline_min_periods` offline periods and at pairs whose offline time differs by less
  than the Jaccard threshold allows.
- **The capability fingerprint** has no `os_version`: the agent reports it, but `nodes` does not
  store it. A node that reported no capabilities and no agent version has no fingerprint, so
  that such nodes do not all look alike.
- **Pause time in `uptime`.** `u` is the share of five minute slots with at least one heartbeat,
  not heartbeats divided by expected heartbeats, so that a changed heartbeat interval does not
  distort it. Slots whose heartbeat reported `maintenance` are taken out. Time in which an
  operator paused the node is not taken out: there is no history of it.

### Details this document left open

- **Peers** are rows written with `node_trust = 'trusted'`, the level of the node when the row
  was processed, not the current level.
- **Reference windows** leave out results with the error classes that say nothing about the
  network (the same five as `error_rate`).
- **The latency floor of a window** is checked with the node's fastest successful result in the
  window. The pairs of node and target whose fastest result over the agreement period is below
  the floor are found first; only those are counted in detail.
- **`error_rate`** compares per target and measurement type. Targets that no trusted peer measured
  in the 24 hours are left out of both shares.
- **`distribution`**: "repeated values" and "no variance" each cost 0.5 once, however many
  targets show them.
- **`perspective`** counts nodes with status `online` or `degraded` as online.
- **`version`**: a build that is not in `agent_releases` (a development build) is rated 1 when
  its version number is at least the second newest release of its channel.
- **Sybil groups.** Indicator groups that share a node are joined into one group, and the
  weights of the distinct indicators that fired in it are added. Enrollment indicators (I2, I3)
  look at every 24 hour and 10 minute window that ends within `trust.sybil_memory_days`. That
  gives the 7 days after which a flag clears, without storing flags. A hard-flagged platform
  node is treated like a soft-flagged one. A security event is written when a node gets a flag
  or loses it.
- **A platform incident** (open `measurement_infrastructure`) skips the whole run: no score, no
  history, no level change.
- **The mass demotion stop** holds when the automatic quarantines of the run plus those of the
  last hour (from `node_trust_scores`) exceed the larger of `trust.max_auto_quarantine_nodes`
  and `trust.max_auto_quarantine_share` of the trusted nodes. None of them is quarantined. A
  trusted node among them becomes `reduced` with the quarantine rule as reason, so that it no
  longer confirms incidents; a pending or reduced node keeps its level and is not promoted. The
  platform alert is an audit row `platform.trust_mass_quarantine_stop`, an error in the log, the
  health component `trust` in state degraded, and a message on `np.events.platform.trust_mass_stop`
  that the notification engine sends to platform channels as `platform.problem`
  (`architecture/notifications.md`). The stop is a row of `platform_problems` and is announced once
  while it lasts; later runs that hold quarantines back update it. The first complete run that
  stays within the limit ends it: audit row `platform.trust_mass_quarantine_stop.resolved` and a
  message on `np.events.platform.trust_mass_stop_resolved`, sent as `platform.problem.resolved`.

### Open

- The contributor dashboard does not yet show the sentence for the weakest component. It can read
  `node_trust_state.inputs`.
