# Scalability

How the platform grows from a handful of nodes to a global network, what has to change at each
stage, and where the current design will hurt first.

**Every number in this document is a design target or plain arithmetic. None is a measured
capacity.** No load test has been run. The section "Load tests" describes the method and ends
with a results table that is empty on purpose.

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
| Shared replay cache | signed requests of one node can reach different API processes | see bottleneck 4 |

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

### 4. The replay cache is per process

The agent API remembers the nonces of accepted requests for the replay window. The current
implementation keeps them in process memory. With several `api` processes, a captured request
could be replayed once against each process within 90 seconds.

Mitigations: route a node to a fixed process by hashing `X-NP-Node` at the reverse proxy, or keep
the nonces in a shared store (a NATS key-value bucket with a time to live). The damage of the gap
is small: result uploads are idempotent by result ID, heartbeats are harmless to repeat. It is
listed in `../security/threat-model.md` as a residual risk.

### 5. Deduplication across long gaps

JetStream rejects a second message with the same ID only within its duplicate window
(`NETPULSE_INGEST_DEDUP_WINDOW`, default 10 minutes). An agent that resends a batch after an
hour of outage passes the window. `MergeTree` does not remove duplicates. The worker keeps an
in-memory set of the result IDs it stored in the last 10 to 20 minutes (`recentIDs` in
`backend/internal/ingest/worker.go`). That set catches a redelivery after a lost
acknowledgement, not a late resend. The worker does not look up older result IDs in ClickHouse.

Mitigations: look up result IDs, which the bloom filter index `idx_result` supports, but only
for batches whose `sent_at` is far from the results' `started_at` (the mark of a resend). Accept
that a duplicate that slips through changes a count by one and nothing else.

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
visitors the Node process becomes the limit long before the Go server does.

The broker in `backend/internal/sse` does not read the bus. Its events come from pollers that
query PostgreSQL and ClickHouse while at least one client is connected: public stats, cell
activity and incidents every 5 seconds, routing every 10 seconds (`publicapi/stream.go`), admin
nodes every 3 seconds and measurements every 5 seconds (`adminapi/stream.go`). The broker has an
`Attach` method for a NATS source, but nothing calls it. Each `api` process polls on its own, so
the database load grows with the number of `api` processes, not with the number of clients.

Mitigation: route `/api/*` at the reverse proxy directly to the server from stage 2 on. Feed the
broker from the `NP_EVENTS` stream instead of polling when several `api` processes run.

### 12. In-process rate limiters

Rate limits for enrollment and for the public API are counted in process memory. With `k` API
processes an attacker gets `k` times the budget.

Mitigation: divide the configured limits by the number of API processes, or move the counters to
a shared store. Acceptable at stage 1.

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
