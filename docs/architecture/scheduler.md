# Measurement scheduler

The scheduler decides which node measures which target, with which plan, how often. Its output is
the table `measurement_assignments`. The agent API turns the active rows of a node into the tasks of
its plan.

Code: `backend/internal/scheduler`. The planner is a pure function (`Plan(Input) Output`), the
service around it reads the input from PostgreSQL, writes the difference and keeps the run history.

## What goes in

| Input | Source |
|---|---|
| Nodes | `nodes`, without retired and revoked ones. Capabilities, local limits, profile, position, ASN, network type, trust, status. |
| Node policies | `node_policies` with `node_groups` and `node_group_members` |
| Targets | `targets`, without merged ones |
| Blocklist | `target_blocklist`, entries that have not expired |
| Plans | `measurement_plans`, without archived ones |
| Current assignments | `measurement_assignments` where `active` |
| Open incidents | `incidents` and `incident_entities`: targets that are part of an open incident |
| Latency per network | ClickHouse `agg_1h`, last 24 hours, ping and TCP, at least 20 samples. Optional. |
| Settings | `system_settings`, keys below |

A target is planned only if it is approved, enabled, does not fail validation and is not covered by
the blocklist. A plan is planned only if it is active.

## Rules, in the order they apply

### 1. Who may measure what (hard rules)

A node is a candidate for a plan and a target only if all of this holds. Each rule has a verdict
code that `Explain` reports.

| Rule | Verdict code |
|---|---|
| The node is online or degraded, or pending or quarantined with a heartbeat in the last 5 minutes. It is not paused, its health is not suspicious or overloaded, and its trust level is not `revoked` | `node_not_eligible` |
| The node offers the measurement type with the params (ICMP, traceroute method, DoT, DoH, QUIC) | `unsupported_type` |
| The operator allows the type and the bucket (local limits on the host, node policy) | `operator_disallows` |
| The operator does not exclude the target's category | `operator_disallows` |
| The node matches the plan's node selector: groups, countries, network types, IPv6 | `node_selector` |
| The trust level allows the work (below) | `trust_too_low` |
| The node has the address family the target needs | `no_address_family` |
| The target is not the node's own anchor endpoint | `self_measurement` |
| With a distance limit on the plan: the node is inside it | `too_far` |

Trust levels (`../trust.md`, "Levels"). Reference work is a plan with bucket `global_reference`,
or a target with category `reference` or `anchor` in any plan. Every level except `revoked` gets
reference work, whatever the plan's `min_trust` says. Beyond it, `trusted` and `reduced` nodes
get every plan whose `min_trust` they reach (none set: every plan), a `pending` node only plans
whose `min_trust` is `pending`, and a `quarantined` node nothing. Pending and quarantined nodes
take no part in diagnostic campaigns, which ask for at least `reduced`. The node monitor does not
switch these two statuses to offline, so the scheduler reads `last_heartbeat_at` itself: silent
for more than 5 minutes, the node keeps its assignments for `scheduler.offline_grace_sec`, then
loses them.

Throughput measurements need three things at once: the setting `scheduler.allow_throughput`, the
operator's permission on the host, and an anchor as target. The built-in plans contain none. On
top of that (`throughput.md`):

- the interval is at least 21,600 seconds (`params.ThroughputMinIntervalSec`), a shorter one is
  raised, and the port is always 443,
- a node gets at most `scheduler.throughput_per_node` throughput assignments over all plans,
- a node on a mobile network (`network_type` `MOB`) gets none,
- a node whose reported daily throughput budget (`local_limits.throughput_mb_day`) is smaller
  than one run of the plan (`max_bytes`, default 25 MiB) gets none. An agent that reports no
  budget has no throughput module and gets none either.

A node that is offline, in maintenance, updating or paused keeps its assignments and gets no new
ones. After `scheduler.offline_grace_sec` (default 30 minutes) offline its targets go to other
nodes. That keeps a short outage from reshuffling the plan.

### 2. Budgets (hard rules)

No assignment is made that would exceed a budget. Three budgets apply.

**Per node.** The budget of the node's profile, lowered by node policies and by the limits the
operator set on the host. The controller can lower a budget, it can never raise what the operator
set. Dimensions: number of assignments, requests per minute, bytes per day.

| Profile | Assignments | Requests per minute | Traffic per day |
|---|---|---|---|
| minimal | 40 | 20 | 50 MiB |
| balanced, custom | 120 | 60 | 250 MiB |
| high_performance | 300 | 180 | 1 GiB |
| anchor | 500 | 300 | 4 GiB |

**Per node and bucket.** A node's budget is split between five buckets, so that one kind of work
cannot crowd out the others:

| Bucket | Share | Meaning |
|---|---|---|
| `regional` | 40 % | targets near the node |
| `global_reference` | 25 % | reference targets every region should see |
| `supra_regional` | 20 % | targets on the same continent |
| `diagnostic` | 10 % | reserved for one-off jobs, never used by recurring plans |
| `node_to_node` | 5 % | anchors |

Planning runs in two passes. In the first pass every bucket stays inside its share. In the second
pass plans that still lack observers may use what other buckets left over. The diagnostic share is
never lent.

**Per target.** `max_requests_per_min` across all nodes and plans, and `max_nodes` distinct
observers. A tenth of the request budget (`scheduler.target_diagnostic_reserve`) is held back for
diagnostic jobs. When the budget is too small for the observers a plan wants at its interval, the
planner first stretches the interval (doubling, at most `scheduler.max_stretch_factor` times the
plan interval, default 4) and only then takes fewer observers. A stretched interval carries the
reason `interval_stretched`.

### 3. How many observers, and at what interval

A plan wants `nodes_per_target` observers per target, in at least `min_distinct_asns` networks.
The interval is the plan's `interval_sec`. A target can only make it slower
(`measurement_config.<type>.interval_sec`), a node policy can make it slower for its nodes
(`min_interval_sec`). Nothing is ever planned faster than the protocol allows: 30 seconds, 300
seconds for traceroute.

### 4. Which nodes (score)

Among the candidates the planner picks one after the other. Each pick takes the node with the best
score given the observers chosen so far, so diversity counts for what is still missing.

| Term | Weight | Meaning |
|---|---|---|
| Geography | 0.30 | Regional targets: proximity inside the coverage area. Global and anycast targets: spread, a new continent counts most, then a new country. |
| Diversity | 0.25 | Half for a network (ASN) that does not observe the target yet, 0.3 for a new country, 0.2 for a new network type |
| Reliability | 0.15 | 0.5 × trust score + 0.3 × (1 - error rate) + 0.2 × uptime |
| Headroom | 0.10 | Budget the node has left |
| Stability | 0.10 | The node already measures this target with this plan. Doubled while the target is part of an open incident. |
| IPv6 | 0.05 | The target wants IPv6 observers and the node has IPv6 |
| Priority | 0.05 | Target priority |

Penalties: 0.40 for a second observer in the same ASN, 0.20 for one in the same /24. Such a node is
only taken when no independent one is left. The assignment then carries the reason `same_network`.

The coverage area of a regional target is the plan's `max_distance_km`. Without it the scope of the
target decides: 500 km for local, 2,500 km for regional, 6,000 km for continental targets. A node
without a position counts as near when it is in the target's country.

Where ClickHouse has latency for a network and a target, it takes 30 % of the proximity term
(0 ms is best, 150 ms and more counts nothing). It is a refinement. Without ClickHouse the planner
works the same and the term is geographic only.

Ties are broken by a hash of node and target. The result does not depend on the order of the input.

### 5. Stability

A run with the same input writes nothing. An assignment keeps its ID (the task ID of the agent) as
long as node, target, plan and address family stay the same, also when it was removed and comes
back. A row is rewritten, and the node gets a new plan version, when type, interval, params, port,
timeout, priority or bucket change. A score that moved by 0.05 or more refreshes the stored score
and reasons without a new plan version, because the task of the agent is the same.

### 6. Very large fleets

A target that wants a global spread could be observed by every node. From 4,096 eligible nodes on,
the planner looks at a fixed sample of 384 nodes per continent for such a pair instead of all
nodes. The sample is drawn by a hash of node, plan and target, so it is the same on every run.
Nodes that already observe the target are always considered. `Explain` reports `not_in_sample` for
a node outside the sample.

## Cost estimates

Budgets are checked against an estimate per run. The agent corrects its own counters with real
numbers. The planner only needs the estimate.

| Type | Requests per run | Bytes per run |
|---|---|---|
| ping | 1 per 5 echo packets | packets × (payload + 28) × 2. Default 5 × 84 × 2 = 840 |
| dns over UDP | 1 | 300 |
| dns over TCP | 1 | 900 |
| dns over TLS, QUIC | 1 | 5,800 |
| dns over HTTPS | 1 | 6,800 |
| http (https) | 1 | 5,500 + 1,500 + body limit (default 65,536). HEAD: no body. |
| http (plain) | 1 | 300 + 1,500 + body limit |
| tcp | 1 | 300 |
| tls | 1 | 5,500 |
| traceroute | 1 | TTL limit × probes per hop × 90. Default 30 × 2 × 90 = 5,400 |
| ntp | 1 per sample | 180 per sample |
| quic | 1 | 8,000, plus 67,036 with an HTTP/3 request |
| throughput | 1 | `max_bytes`, default 25,000,000 |

The constants are in `backend/internal/scheduler/cost.go` and must change together with this table.

## Ports

The scheduler decides the destination port of every assignment and stores it in
`measurement_assignments.port` (0 for ICMP). It comes from the measurement type, the merged params
and the target's approved ports (`params.PortFor`). A port must be on the target's list and, unless
the target is an anchor, on `protocol.AllowedPorts` for the type. A target that lacks the port a
plan needs (DNS over TLS against a resolver without port 853) is skipped for that plan without a
warning.

The agent API puts this port into the task (`protocol.Target.Port`). Its order: a top-level `port`
in the params, then the column `port` of the assignment or job, then the first port of the target
that the type may use. The scheduler never writes `port` into the params: the agent modules decode
params strictly and would reject the task.

Params are the plan's params with the target's `measurement_config.<type>.params` laid over them.
The target wins, because it carries what only the target knows: the TLS server name, the DoH path,
the zone to ask an authoritative server for.

## Settings

All in `system_settings`. A missing or invalid value falls back to the default and the run records
a warning.

| Key | Default | Meaning |
|---|---|---|
| `scheduler.enabled` | `true` | `false`: the loop does nothing, assignments stay as they are |
| `scheduler.emergency_stop` | `false` | `true`: runs keep the assignments unchanged and create no diagnostic job. The agent API serves every node a stopped plan at once, and the admin API queues the command `emergency_stop` for every node. Lifting the stop sends `resume` (or `pause` to nodes an operator paused), so measuring restarts without a new planning run |
| `scheduler.interval_sec` | `300` | time between runs, at least 30 |
| `scheduler.bucket_shares` | see above | object with the five bucket names, scaled to sum to 1 |
| `scheduler.profile_budgets` | see above | object by profile: `max_assignments`, `max_requests_per_min`, `max_bytes_per_day` |
| `scheduler.offline_grace_sec` | `1800` | how long an offline node keeps its assignments |
| `scheduler.allow_throughput` | `false` | global switch for throughput plans |
| `scheduler.throughput_per_node` | `1` | most throughput assignments of one node over all plans, `0` gives none |
| `scheduler.target_diagnostic_reserve` | `0.10` | share of a target's request budget kept for diagnostic jobs |
| `scheduler.max_stretch_factor` | `4` | how far an interval may be stretched |

## Node policies

`node_policies.settings` is JSON. Policies of a node's groups apply in ascending priority, the
highest priority wins per setting. A policy can only restrict.

```json
{
  "limits": {"max_assignments": 60, "max_requests_per_min": 30, "max_bytes_per_day": 104857600},
  "allowed_types": ["ping", "dns", "tcp"],
  "denied_categories": ["cdn"],
  "bucket_shares": {"regional": 0.6, "global_reference": 0.2, "supra_regional": 0.1, "diagnostic": 0.1, "node_to_node": 0},
  "min_interval_sec": 120
}
```

## Run loop

`Service.Run` plans at start, every `scheduler.interval_sec`, and two seconds after `Trigger` was
called (several triggers in that time become one run). Callers trigger after a change to nodes,
targets, plans or incidents. A run at start or after the interval also serves the triggers that
came before it and names them in `scheduler_runs.trigger` (`interval,plan_change`); no second run
follows for them.

In the server (`cmd/netpulse-server/modules.go`, role `scheduler`):

- The registry calls `Trigger` after every change to targets, plans and the blocklist
  (`registry.Deps.OnPlanChange`).
- The node events `status`, `registered`, `network_change`, `location_change`,
  `capabilities_change`, `version_change` and `retired` on the bus trigger `node_change`.
  `version_change` is published by the agent API when a heartbeat reports another agent version
  than before; it has no `node_events` row.
- Every run starts with `Deps.Prepare`, which the server sets to rewrite the members of every
  dynamic node group (`rules.RematerializeAll`, one transaction per group). It runs while the run
  holds the advisory lock, so one controller does it at a time, and the run plans with the groups
  as they are now. A node event therefore moves a node into or out of a dynamic group within
  seconds; changes without an event (trust level) follow at the next interval run. A group whose
  rules no longer compile is skipped and named in the warnings of the run, the other groups and
  the run go on. Admin actions on a node (tags, role, location, trust level) still rewrite that
  node's memberships at once, in their own transaction.
- The built-in catalog is loaded before the first run. A catalog that fails to load is logged and
  the scheduler plans with what the database holds.
- `registry.Service.Run` revalidates all targets every six hours with the system resolver and
  removes expired blocklist entries. `coverage.Service.Run` writes a snapshot every five minutes.

One run is one transaction: take the advisory lock, read the input, plan, write the difference.
Only one controller plans at a time. The loop skips its turn when another instance holds the lock,
`RunOnce` waits for it.

Writing the difference:

- New and changed rows are inserted or updated. The insert joins `nodes`, `targets` and
  `measurement_plans` again, so a target that was disabled while the planner was thinking gets no
  row.
- Rows that are no longer wanted are set to `active = false`. They are deleted after 30 days.
- Every node whose set of active rows changed gets a new `plan_version` (UUIDv7) in the same
  transaction. No other node is touched.

Every run writes a row to `scheduler_runs` with counters, warnings, timings and the load of the 100
busiest nodes. `Status` reads the last 20 runs.

`Housekeeping` expires jobs past their deadline, starts and closes campaigns, deletes inactive
assignments older than 30 days and closes run rows that stayed `running` for more than an hour.

## Simulation

`Simulate` plans the current state with one draft plan added (or replacing the plan with the same
ID) and writes nothing. It returns the number of targets, nodes and assignments of the draft, its
requests per minute and bytes per day, the targets and nodes whose budget it would exceed, a sample
of 20 assignments and warnings. An emergency stop is lifted for the simulation and noted in the
warnings.

## Explanations

Every assignment stores why it was made: an ordered list of reasons with code, sentence and weight
(`regional_coverage`, `global_spread`, `independent_network`, `network_type_mix`, `country_mix`,
`ipv6_capable`, `reliable_node`, `budget_headroom`, `target_priority`, `stability`, `low_latency`,
`same_network`, `same_subnet`, `interval_stretched`, `carried`).

`Explain(node, target)` answers the opposite question as well: why a node does not measure a
target. It plans the current state with a trace on that pair and returns one verdict per plan, with
the codes of the tables above and `target_budget_exhausted`, `node_budget_exhausted`,
`same_network_already_observing`, `better_perspectives`, `plan_does_not_select_target`,
`plan_not_active`, `target_not_measurable`, `emergency_stop`. The admin API serves it as
`GET /api/admin/v1/nodes/{id}/explain?target=` (permission `nodes.read`, like the assignments of
a node). It answers 404 for a node or target that does not exist.

## Diagnostic campaigns

`RequestDiagnostics` is called when an incident needs more evidence about a target. It creates one
campaign per measurement type with one-off jobs.

- Nodes: at most 20 (default 8), each in a different ASN, spread over countries, trust at least
  `reduced`. Half inside the affected countries and networks, half outside, so that the result
  shows whether the problem is local.
- A node takes a job only from its diagnostic share, and holds at most 4 open jobs.
- The target's diagnostic reserve limits the request rate. When it is too small the planner first
  lowers the repetitions, then the number of nodes.
- Limits: 3 types per request, 10 repetitions (default 3), 30 minutes (default 10), 3 campaigns
  per incident, target and type.
- The same request again returns the open campaign. Jobs carry an idempotency key.
- Nothing is created while the scheduler is disabled or stopped, or for a target that is not
  measurable.
- Nodes with new jobs get a new `plan_version`.

## Views for the admin API

- `ListAssignments(ctx, AssignmentFilter{NodeID, TargetID, PlanID, Limit})` returns active
  assignments as `NodeAssignment`, highest priority first, with stored score, distance and reasons.
  With ClickHouse it adds `last_result` (newest result of the task within 24 hours) and
  `success_rate_1h`. Without data both are `null`.
- `PlansLive(ctx)` returns the `live` block of `MeasurementPlan` per plan ID: targets, nodes and
  assignments of the active rows, and their requests per minute by the same cost model as the
  planner.
- `Status`, `Simulate`, `Explain`, `RunOnce` and `RequestDiagnostics` are described above.

The server connects them in `cmd/netpulse-server/planner_seams.go`: the admin API's `Simulator`,
`SchedulerRunner`, `CoverageScorer`, `TargetValidator` and `Explainer`, and the incident engine's `Diagnostics`
(one scheduler request per target, affected targets first, comparison targets after, until
`MaxJobs` is used up). A process without the scheduler role builds the services for these calls
without starting the loop.

## Performance

Measured with `go test -bench` on an 8-core desktop CPU, 10,000 nodes, 2,000 targets, 13 plans:
between 2 and 3 seconds for a first run and for a run on an unchanged world (the spread is the
machine's load), 47,000 assignments, about 180 MB allocated per run. The standard test world (500 nodes, 300 targets) takes
23 ms.

## Limits of this version

- The error rate of a node is cumulative since the agent started, not a moving window.
- Latency is read per network (ASN), not per node.
- A blocklist entry by address range covers targets that are IP literals. For hostnames the range
  is enforced by the registry's revalidation and by every agent at connect time.
- The busiest-nodes list of `Status` comes from the last successful run, not from a live query.
