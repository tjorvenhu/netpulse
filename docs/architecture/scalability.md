# Scalability

How the platform grows from a handful of nodes to a global network, what has to change at each
stage, and where the current design will hurt first.

**Every number in this document is a design target or plain arithmetic. None is a measured
capacity.** No load test has been run. The section "Load tests" describes the method and ends
with a results table that is empty on purpose. The one exception is the cost of the durable
deduplication in bottleneck 5: a micro measurement on a developer machine, with its conditions.

## The three stages

| | Stage 1: initial | Stage 2: growth | Stage 3: global |
|---|---|---|---|
| Nodes | 5 to 20 | 100 to 1,000 | 10,000 and more |
| Server | one process, all roles | several processes, roles split | several hosts, regional ingest |
| PostgreSQL | one instance | one primary, one replica for reads | primary, replicas, connection pooler |
| ClickHouse | one instance | one shard, two replicas | several shards, two replicas each |
| NATS | one instance | three node cluster | three or five node cluster, regional leaf nodes |
| Deployment | Docker Compose or Coolify on one server | several servers, same images | several regions |
| Status | implemented (phases 1 to 4), not load tested | not tried, the design allows it | planned (phase 5), not started by design |

## Load arithmetic

Results per second follow from three numbers: nodes `N`, mean tasks per node `A`, mean interval
`I` in seconds.

```
results per second    = N * A / I
heartbeats per second = N / heartbeat_interval
uploads per second    = N / result_flush_interval
```

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Assumed `N` | 20 | 1,000 | 10,000 |
| Assumed `A` | 60 | 100 | 100 |
| Assumed `I` | 120 s | 120 s | 120 s |
| Results per second | 10 | 833 | 8,333 |
| Results per day | 864,000 | 72 million | 720 million |
| Heartbeats per second (45 s interval) | 0.4 | 22 | 222 |
| Uploads per second (30 s flush, assumed) | 0.7 | 33 | 333 |
| Signed requests per second in total | about 1 | about 55 | about 555 |

The protocol sets a hard ceiling per node: at most 500 tasks per plan
(`protocol.MaxPlanTasks`) with an interval of at least 30 seconds
(`protocol.MinTaskIntervalSec`), which is 16.7 results per second and node. For 10,000 nodes
that is 166,667 results per second. The scheduler's budgets keep real load far below the
ceiling. The ceiling is what an ingest path must survive without falling over, not what it must
process in time.

One upload carries at most 2,000 results and 4 MiB after decompression
(`protocol.MaxResultsPerBatch`, `protocol.MaxRequestBytes`).

## What changes at each stage

### Stage 1: one server

Everything runs in one `netpulse-server` process with all roles, next to PostgreSQL, ClickHouse
and NATS on the same host. This is the deployment described in `../operations/deployment.md`.

What already matters at this stage:

- The roles talk through the databases and NATS only. Splitting them later needs no code change.
- The ingest worker inserts in batches (default 5,000 rows or 1 second, whichever comes first).
  ClickHouse must never see one insert per result.
- The agent API answers quickly and leaves the slow work to the worker. An agent is never kept
  waiting for ClickHouse.

### Stage 2: 100 to 1,000 nodes

| Change | Why | How |
|---|---|---|
| Split roles into processes | the API must stay responsive while the scheduler or the correlator is busy | `NETPULSE_ROLES=api` on two or more processes behind the reverse proxy. One process each for `scheduler`, `intelligence`, `routing,discovery,notify` |
| More ingest workers | 833 results per second is still modest, but one worker is a single point of delay | two or more processes with `NETPULSE_ROLES=ingest`. They share the durable consumer `ingest` on `NP_RESULTS` |
| NATS cluster | the buffer between API and ClickHouse must survive a host failure | three nodes, streams with three replicas |
| ClickHouse replication | a single instance is a single copy of two years of rollups | two replicas with ClickHouse Keeper. See "ClickHouse replication and sharding" |
| PostgreSQL replica | read load of the public API and the operations center, and a warm standby | streaming replica. Read-only queries of `publicapi` go to the replica |
| API traffic bypasses Next.js | every SSE client would hold two connections in the Node process | the reverse proxy routes `/api/*` and `/agent/*` straight to the server. Same origin, so cookies keep working |
| Caching | public pages are read far more often than they change | the reverse proxy or a CDN honors `Cache-Control` and `ETag`, which every public GET already sends |
| Shared state | signed requests of one node and the requests of one client reach different API processes | `NETPULSE_SHARED_STATE=nats` on every process. Nonces and rate limits then live in NATS (bottlenecks 4 and 12) |

### Stage 3: 10,000 nodes and more

| Change | Why | How |
|---|---|---|
| Regional ingest endpoints | agents far from the controller pay latency on every upload, and one region must not be a single point of failure | `api` processes in several regions. Each publishes to a regional NATS server that forwards to the central cluster (for example as a leaf node). Agents get a regional `NETPULSE_AGENT_URL` |
| ClickHouse sharding | 720 million rows per day and the merge work of six materialized views exceed one host | see below |
| Scheduler partitioning | a full run over all nodes and targets no longer fits the run interval | incremental runs by trigger, and one scheduler partition per continent |
| Coarser rollups | the per-ASN rollups stop reducing data (bottleneck 7) | additional rollups without `node_asn`, shorter retention of `agg_1m` |
| Connection pooling | hundreds of server processes times a pool each | PgBouncer in transaction mode in front of PostgreSQL |
| Result transport | JSON and one NATS message per result cost CPU | revisit the encoding (ADR 0006) and batch messages on the bus |

Stage 3 is phase 5 of the roadmap and is not started by design.

### ClickHouse replication and sharding

The 0001 schema creates plain `MergeTree` and `AggregatingMergeTree` tables. That is right for
one instance and wrong for a cluster. Moving to replication is a real migration, not a setting:

1. Create `Replicated*MergeTree` tables with the same columns under new names.
2. Point the materialized views at the new targets.
3. Copy the rollups (`INSERT INTO ... SELECT`, part by part). Raw data can simply expire.
4. Swap names.

This needs a planned maintenance window and a new migration file. It is cheaper to do before the
tables are large. If a deployment is expected to reach stage 2 within months, start with
replicated tables on a single replica.

Sharding key (proposed): `cityHash64(target_id)`.

| Reason | Detail |
|---|---|
| The sort key of every rollup starts with `target_id` | all rows of one target land on one shard. A target page reads one shard |
| Rollup states merge across shards | `countMerge`, `uniqMerge` and the quantile states combine correctly in a distributed query |
| Even spread | targets are many and none dominates, because every target has a request budget |

The price: queries by country or network touch every shard. The alternative, sharding by
`node_id`, would spread every target over all shards and make the most common query the most
expensive one.

## Known bottlenecks in the current design

Ordered by when they are expected to hurt.

### 1. The `nodes` row is updated on every heartbeat

`nodes` is wide (71 columns from migration 0001, three more from 0002) and has nine secondary
indexes next to its unique ones (seven from 0001, `nodes_registered_idx` from 0004,
`nodes_retired_idx` from 0011). One of them is on `last_heartbeat_at`.
Every heartbeat changes that column, so every heartbeat is an update that touches indexes.
At 222 heartbeats per second that is constant churn and table bloat on the most important table.

Mitigations, in order of effort:

- Coalesce heartbeat writes in memory and flush them every few seconds in one statement. A
  heartbeat that changes nothing but the timestamp does not need its own transaction.
- Move the volatile columns (`last_heartbeat_at`, `last_metrics`, `agent_state`,
  `plan_version_reported`, `clock_offset_ms`) into a narrow side table with one index. This is
  an additive migration.
- Lower the fill factor of the table so that updates find room on the same page.

### 2. Plan refresh storms

Any blocklist change bumps the plan version of every node. All nodes then fetch a plan within
one heartbeat interval. Each plan is built from up to 500 assignments and signed.

Mitigations: cache the signed plan per node and version. Spread heartbeats with jitter (the agent
already adds jitter to tasks). Longer term, ship the blocklist as its own versioned and signed
object so that a blocklist change does not rebuild task lists. That would be an additive protocol
change.

### 3. One NATS message per result

The API publishes each result as its own JetStream message so that the result ID can be the
deduplication ID. At 8,333 results per second that is 8,333 stored and acknowledged messages per
second. The API publishes the messages of one upload asynchronously and waits for all
acknowledgements together, but the per-message overhead remains.

Mitigation: keep the design through stage 2, measure it in the load test, and move to one message
per upload batch with deduplication in the worker if the numbers require it.

### 4. The replay cache is per process (solved by configuration)

The agent API remembers the nonces of accepted requests for the replay window. By default
(`NETPULSE_SHARED_STATE=memory`) it keeps them in process memory, and with several `api`
processes a captured request could be replayed once against each process within the window.

With `NETPULSE_SHARED_STATE=nats` every process also claims each nonce in the JetStream
key-value bucket `NP_NONCES` (`backend/internal/bus/kv.go`, `agentapi/nonces.go`). The claim is
an atomic create: of two processes that see the same nonce, exactly one wins. Keys expire with
the bucket TTL (`agentapi.NonceTTL`, twice the allowed clock skew plus 10 s). The local cache
stays in front and answers repeats inside one process without a round trip. Tested with two
controllers on one bucket (`agentapi/nonces_test.go`).

Why NATS and not PostgreSQL: every signed request (about 555 per second at stage 3) would be a
row insert and later a delete on the database that is already bottleneck 1. JetStream has what
the job needs built in: a TTL per bucket enforced by the server, an atomic create, and a size
bound. It is a dependency the platform already runs. The bucket uses file storage, so a NATS
restart inside the window does not open a replay gap. Rate limit counters (bottleneck 12) use
memory storage: losing them on a restart costs one fresh window.

When NATS is unreachable, the claim times out after 500 ms and the process falls back to its
local cache and logs a warning once a minute (fail open). The residual risk is then the same as
with `memory`: result uploads are idempotent by result ID, heartbeats are harmless to repeat.
It is listed in `../security/threat-model.md`.

### 5. Deduplication across long gaps

JetStream rejects a second message with the same ID only within its duplicate window
(`NETPULSE_INGEST_DEDUP_WINDOW`, default 10 minutes). An agent that resends a batch after an
hour of outage passes the window, and `MergeTree` does not remove duplicates. The worker's
memory of stored IDs (`recentIDs`, 10 to 20 minutes, per process) does not cover that either.

What the worker does (`backend/internal/ingest/dedup.go`): a resend outside the window is
always old, because its first copy was published at or after the result started. So only
"suspects" are checked: results older than half the window, and every result of a redelivered
message. Fresh results, the normal case, cost nothing extra. For the suspects of a batch:

1. One ClickHouse lookup per 2,000 IDs, bounded to the partitions between the oldest and the
   newest suspect and filtered by the bloom filter index `idx_result`. Rows found are dropped.
2. A claim per remaining result in the JetStream bucket `NP_RESULTS_SEEN`, keyed by node and
   result ID, holding the stream sequence of the message, 64 claims in flight. Two copies that
   two workers process at the same moment, so that neither finds the other in ClickHouse,
   cannot both win. The redelivery of the same message has the same sequence and keeps its
   claim. Keys live 25 hours (`ingest.SeenTTL`: the default maximum result age of 24 h, the
   accepted clock lead and one hour), file storage, bucket bound 1 GiB.

Failures: a failed lookup sends the messages of the suspects back for a retry, which does not
count toward dead-lettering. A failed claim lets the result through after the lookup (fail
open, `netpulse_ingest_late_results_total{outcome="unchecked"}`). A full bucket refuses new keys
and has the same effect. Tested in `ingest/dedup_internal_test.go` and with two workers racing
on interleaved copies in `ingest/dedup_test.go`. Without the seen-set the same test stored 74 to
80 rows for 40 results, with it exactly 40.

Measured cost (`TestMeasureDedupCost`, run with `NETPULSE_TEST_MEASURE=1`; 2026-12-04, AMD Ryzen 7
3700X, 32 GB, Windows 11 with Docker Desktop 29.9, ClickHouse 26.8.54 and NATS 2.15.3 in
containers, other test suites running on the same servers at the time, so the numbers are
noisy):

| Step | Setting | Result |
|---|---|---|
| ClickHouse lookup of 2,000 IDs (half stored) | 5 million rows over 22 hours, merged | 98 ms median when the suspects span one hour, 148 ms when they span 20 hours |
| Claim in `NP_RESULTS_SEEN`, one after the other | 5,000 new keys | 3.3 ms each (1.0 to 1.1 ms on the same machine when idle) |
| Whole check of a batch of 2,000 suspects | lookup and 1,000 claims, 64 in flight | 73 ms (one hour), 98 ms (20 hours) |
| Storage per key in the bucket | file storage | 152 bytes |

Consequences: the check adds about 0.1 s to a batch that consists of late results, and nothing
to the others. A worker that drains a backlog of resends handles about 20,000 late results per
second in the check before the insert. The bucket holds about 7 million keys in 1 GiB, which
are the late results of 25 hours; a reconnect storm at stage 3 (bottleneck 3, scenario S3) can
fill it, and further claims then fail open. The lookup reads one partition per day spanned,
so its cost grows with the age spread of a batch, not with the table size beyond the
partition.

What is not covered: the agent API refuses results older than the maximum result age
(`ingest.max_result_age_sec`, default 24 hours), so a later resend never reaches the worker.
An operator who raises that setting above 24 hours outruns the seen-set TTL: a racing copy
older than 25 hours is then caught only by the lookup. A result whose claim was taken by a message that then went to the dead
letter stream is dropped as a duplicate when a later copy arrives within 25 hours.

### 6. Eight materialized views per insert

Every insert into `measurements` feeds `agg_1m`, `agg_5m`, `agg_1h`, `agg_1d`, `agg_node_1h`,
`agg_global_1m` (ClickHouse migration 0001), `agg_node_target_1m` (0002) and
`agg_perspective_1m` (0005). Insert cost is roughly nine times that of a plain table, and each
view creates its own parts.

Mitigations: large batches (already the default), and, at stage 3, building coarser rollups from
finer ones on a schedule instead of from raw rows.

### 7. Rollups keyed by ASN do not shrink sparse data

A rollup series is one combination of target, type, IP version, node country and node ASN. In a
spread-out network almost every node is alone in its combination. Then the number of series is
close to the number of assignments, and `agg_1m` has almost as many rows as `measurements`
(worked example in `data-retention.md`). At stage 3 that means hundreds of millions of rollup
rows per day.

Mitigations: shorten `retention.agg_1m_days`. Add rollups keyed by target and country without
ASN for the public pages (additive migration). Keep the per-ASN rollup only at 5 minutes and
coarser.

### 8. Queries by country or network scan every target

The rollup sort key starts with `target_id`. "All measurements from Germany" or "everything from
AS3320" is not a key prefix.

Mitigation: a projection or a second set of rollups ordered by `(node_country, node_asn, bucket)`.
Additive, and only worth it once the country pages are slow.

### 9. Scheduler runs are global

A scheduler run considers nodes times targets. 10,000 nodes and 5,000 targets are 50 million
pairs. A full run on every node change does not scale.

Mitigations: incremental runs (a node change only reconsiders that node, a target change only
that target), a geographic prefilter before scoring, and partitioning by continent at stage 3.
Details belong to `scheduler.md`.

### 10. Single-instance roles

`scheduler`, `intelligence`, `routing`, `discovery` and `notify` were designed with exactly one
active instance in mind. Two schedulers would fight over assignments. Two RIS Live clients would
store every routing event twice.

What the code does: every pass of a periodic job takes a PostgreSQL advisory lock and skips the
pass when another process holds it. That covers the scheduler run (`scheduler/service.go`),
the detectors, the correlator, trust and cleanup (`intelligence/loop`), each discovery connector
(`discovery/runner.go`), the notification workers (`notify/poll.go`, `notify/worker.go`) and
the community recompute (`community/recompute.go`). Two processes with these roles therefore
take turns instead of doing the same pass twice.

The `routing` role holds a session lock instead (`routing/leader.go`): one process observes,
every further process with `routing` stands by and checks the lock every 15 s. When the observing
process stops, a standby one takes over and opens its own RIS Live connection. A process that
lost its lock connection takes the lock again on a new one, or stops observing when another
process has taken over. The unique index on open incidents (`incidents_open_key_idx`) and the
unique delivery key of notifications limit the damage elsewhere.

### 11. Server-sent events

Each open browser tab holds one connection for `/api/v1/stream`. In Go that is cheap. Through
the Next.js proxy it is two connections and a Node process in between. With a few thousand
visitors the Node process becomes the limit long before the Go server does. Mitigation: route
`/api/*` at the reverse proxy directly to the server from stage 2 on.

The broker in `backend/internal/sse` is attached to the bus in every `api` process
(`cmd/netpulse-server/api.go`). Bus messages are triggers only: the payload is still built by
the same queries as before, so the privacy rules of the public API stay in one place.

| Stream | Trigger | Fallback while the bus is up | Without the bus |
|---|---|---|---|
| public incidents | `np.events.incident.>` | every 1 min | every 5 s |
| public routing | `np.events.routing`, 2 s debounce (the routing sink publishes before it writes) | every 1 min | every 10 s |
| public stats, cell activity | none: one process per 5 s interval wins a claim in `NP_TICKS`, computes, publishes on `np.live.<name>`, every process delivers | the process computes itself when the claim fails | every 5 s in each process |
| admin nodes | `np.events.node.>` | every 15 s | every 3 s |
| admin measurements | sampled results on `np.events.measurement` (their IDs, read back from ClickHouse) | none | every 5 s |

Subscriptions on core NATS reach every process, so several `api` processes each deliver every
event. The database load no longer grows with the number of `api` processes for the shared
ticks, and for the other streams it grows with the rate of changes instead of with time.

Memory per client is bounded (`sse.Options.ClientBytes`, default 1 MiB queued, 256 KiB per
event). A client that falls behind is dropped with a `retry:` hint (default 15 s), so a slow
reader cannot hold memory or make the others wait. Event IDs are per process. `Last-Event-ID`
resumes only against the same process. The contract does not promise more.

Open: heartbeats publish no message, so the admin node list follows a heartbeat only through the
15 s reconciliation.

### 12. In-process rate limiters (solved by configuration, except the agent API)

By default rate limits are counted in process memory. With `k` API processes an attacker gets
`k` times the budget.

With `NETPULSE_SHARED_STATE=nats` the limiter of accounts, the public, the admin and the
community routes (`httpx.Limiter`) counts in the JetStream stream `NP_LIMITS`, using the
server-side counters of NATS 2.12 and later: one subject per key and window, incremented
atomically, read back in the same acknowledgement. Windows are fixed and aligned to multiples of
their length, so every process counts into the same window. A request over the limit takes its
increment back. Under heavy contention between processes a few requests near the limit can be
refused that a single counter would have allowed, never more allowed than the limit. Tested
with two processes (`httpx/ratelimit_test.go`, `bus/kv_test.go`). When NATS does not answer
within 300 ms, the limiter falls back to its in-memory count (fail open, logged once a minute).

The agent API uses the same limiter (`agentapi/shared_limits.go`): enrollment requests per
address, new nodes per address, network and hour, and results per node. Results count in fixed
windows of 10 minutes holding the burst of the in-memory token bucket, so the average rate stays
the same. New nodes are checked and then counted in two steps: concurrent enrollments in several
processes can pass a limit by up to the number of processes, and a count is not given back when
the enrollment fails afterwards. Tested in `agentapi/shared_limits_test.go`.

## Load tests

### Status

Not run. No load generator exists in the repository: `scripts/` holds only `backup.sh` and
`restore.sh`. The end-to-end test in `tests/e2e` checks the whole chain on a small stack and says
nothing about capacity.

### Tools (proposed)

| Purpose | Tool | Why |
|---|---|---|
| Agent side | a Go program in `scripts/loadtest` that imports `protocol/` | requests must carry valid Ed25519 signatures over the exact body, with a fresh nonce each. A generic HTTP load tool cannot produce them. The program simulates `N` agents: enroll with a token, heartbeat, fetch and verify the plan, upload generated results for the tasks in the plan |
| Public API | any HTTP load tool that supports long-lived connections | anonymous GET requests and SSE streams need no special client |
| Observation | the platform's own Prometheus metrics and `system.parts`, `system.query_log` in ClickHouse | the same signals an operator has in production (`../operations/monitoring.md`) |

The simulated agents do not measure anything. They generate plausible results. A load test
therefore says nothing about the agent's own resource use. That is measured separately on real
hardware, per profile.

### Scenarios

| ID | Scenario | Question |
|---|---|---|
| S1 | Steady state at the load of each stage for 1 hour | does ingest lag stay flat, what does each process cost |
| S2 | Ramp: double the node count every 10 minutes until lag grows | where is the knee of one server |
| S3 | Reconnect storm: stop the API for 30 minutes, start it again | do the buffered uploads of all agents drain, does backpressure (`backoff_ms`) work, is anything lost |
| S4 | Plan storm: add a blocklist entry while all nodes are online | how long until every node runs the new plan, how high is the API latency meanwhile |
| S5 | ClickHouse outage of 10 minutes under steady load | does `NP_RESULTS` buffer, do the workers resume, is every result stored exactly once |
| S6 | Ingest worker killed in the middle of a batch | redelivery without loss and without duplicates |
| S7 | Enrollment burst from few addresses | do the limits hold, does legitimate enrollment still work |
| S8 | Public read load: overview, globe, time series, 5,000 open SSE streams | cache hit rate, query time, memory per connection |
| S9 | Expensive public queries at the caps (20 series, 500 points, 90 days) | do the query limits (10 s, 1 GB) hold, does the API stay responsive |
| S10 | Protocol ceiling: every simulated node uploads 16.7 results per second | does the server refuse cleanly instead of falling over |

### Metrics to record

| Metric | Source |
|---|---|
| Results accepted per second, rejected per second, duplicates | agent API metrics |
| Latency of heartbeat, plan and results requests: median, 95th and 99th percentile | HTTP metrics |
| Backlog of `NP_RESULTS` in messages and bytes | NATS, backlog gauge |
| Ingest lag: `processed_at - received_at`, median and 95th percentile | ClickHouse |
| Results sent by the generator versus rows in `measurements` | generator and ClickHouse |
| ClickHouse: rows inserted per second, active parts per table, merge backlog, CPU, disk writes | `system.parts`, `system.merges`, host |
| PostgreSQL: transactions per second, connections, time of the heartbeat update, dead tuples in `nodes` | `pg_stat_database`, `pg_stat_user_tables` |
| CPU and memory per server process and role | host or container metrics |
| Time until all nodes run a new plan | `nodes.plan_version_reported` |
| Public API: requests per second, latency percentiles, cache hit rate, open SSE connections | HTTP metrics, reverse proxy |

### Results

To be filled with measured values. Hardware, versions and the exact scenario parameters must be
recorded with every row. A row without them is not a result.

| Date | Scenario | Hardware and versions | Nodes simulated | Results per second sustained | API latency p95 | Ingest lag p95 | Loss | Limiting component | Notes |
|---|---|---|---|---|---|---|---|---|---|
| not measured | S1 stage 1 | | | | | | | | |
| not measured | S1 stage 2 | | | | | | | | |
| not measured | S2 | | | | | | | | |
| not measured | S3 | | | | | | | | |
| not measured | S4 | | | | | | | | |
| not measured | S5 | | | | | | | | |
| not measured | S6 | | | | | | | | |
| not measured | S7 | | | | | | | | |
| not measured | S8 | | | | | | | | |
| not measured | S9 | | | | | | | | |
| not measured | S10 | | | | | | | | |

Until this table has values, the sizing guidance in `../operations/deployment.md` is an estimate
and says so.
