# Data quality

How a result gets from an agent into ClickHouse, what is refused on the way, how timestamps are
corrected, how duplicates are kept out and how the `quality` column is computed. The code is the
reference: `backend/internal/agentapi/results.go` (acceptance), `backend/internal/ingest`
(enrichment, quality, storage). `ingest.Quality` and this document must stay in step; the table
in `backend/internal/ingest/quality_test.go` pins every rule below.

## Path of a result

1. The agent uploads a batch to `POST /agent/v1/results` (signed, usually gzip).
2. The API checks every result (next section). Accepted results are published to the JetStream
   stream `NP_RESULTS`, one message per result, with the result ID as message ID. The API
   acknowledges the batch only after JetStream confirmed every message.
3. The ingest worker reads the stream in batches, enriches each result with node and target
   dimensions, corrects its timestamps, scores its quality and inserts it into `measurements`
   (and `traceroutes` for path details). It acknowledges a message only after its row is stored.
4. Materialized views feed the rollups from `measurements`.

When step 2 fails (NATS unreachable, stream full), the API answers `503 unavailable` with
`retry_after` and acknowledges nothing. The agent keeps its buffer and sends the batch again.

## Acceptance at the API

A result is rejected, with the reason reported in `ResultAck.rejected`, when:

| Reason | Condition |
|---|---|
| `schema` | ID or target ID is not a UUID. Unknown measurement type. `ip_version` other than 0, 4, 6. `resolved_ip` is not an IP address. A number is NaN, infinite, negative where it cannot be, or beyond 1e9. More than one typed detail is set, or the detail does not match the type. A successful result without its detail. Detail values outside their bounds (for example ping `received > sent`, more than 64 traceroute hops, a hop address that is not an IP address). |
| `unknown_task` | The result names neither a task nor a job, or a task or job that does not belong to the node. |
| `not_assigned` | The task or job belongs to the node, but target or type differ from the assignment. Also a job that was never delivered to the node in a plan. |
| `expired` | `started_at` (after clock correction) is older than `ingest.max_result_age_sec` (default 86400). Also a result for a job that expired or was cancelled. |
| `timestamp` | `started_at` is missing, or lies more than `ingest.max_future_sec` (default 120) in the future after clock correction. |

Rejected results are final: the agent drops them. Free-text fields are trimmed to their documented
lengths before they are stored (`error_detail` 200 characters, DNS answers 16 entries, and so on).

Whole requests are refused before any result is looked at when the signature, timestamp or nonce
is wrong, the body exceeds 4 MiB (compressed or decompressed, so a gzip bomb costs at most 4 MiB),
a batch holds more than 2000 results, the batch names another node, or the node sends more results
than its plan justifies (three times the rate of its assignments plus 120 per minute, with a burst
of ten minutes of budget and at least one full batch).

## Clocks and timestamps

| Column | Meaning | Clock |
|---|---|---|
| `scheduled_at` | when the run was due | agent, corrected |
| `started_at` | when the measurement started | agent, corrected |
| `received_at` | when the API accepted the batch | controller |
| `processed_at` | when the row was written | ClickHouse server |

The clock offset of a node is **agent clock minus controller clock**, in milliseconds, measured by
the controller on every heartbeat: the timestamp the agent signed minus the time the controller
received the request. It is stored in `nodes.clock_offset_ms` and in `node_metrics`. The value
includes the one-way network delay and the time the agent needed to send the request, so it is
biased towards negative values by that amount (typically well below a second). The offset an
agent reports about itself in its metrics is not used: a node must not be able to shift its own
timestamps.

Correction: when the absolute offset is one second or more, `started_at` and `scheduled_at` are
shifted by the offset (corrected = agent time minus offset). Below one second nothing is
changed, because the value is then dominated by network delay and a correction would add error.
The same corrected time is used for the age and future checks at the API.

Requests whose timestamp is more than 90 seconds from controller time are refused with
`clock_skew` and the controller time in the answer, so the stored offset of a working node is
always within 90 seconds. An agent with a wrong clock corrects itself from `server_time`.

The offset used for a batch is the one known when the batch arrived, from the last heartbeat. A
clock that jumps between a heartbeat and an upload is corrected with the old value until the next
heartbeat (30 seconds by default).

## Duplicates

Uploads are idempotent by result ID. Three layers keep a result from being stored twice:

1. Inside one batch, a repeated result ID is counted as a duplicate and dropped.
2. JetStream refuses a message whose ID it has seen within the duplicate window of the stream
   (`NETPULSE_INGEST_DEDUP_WINDOW`, default 10 minutes). This covers the normal case: the
   acknowledgement of an upload got lost and the agent sends the batch again. The message ID is
   `<node id>/<result id>` (`bus.ResultMsgID`): the result ID is chosen by the node, and the
   window spans all nodes, so a node must not be able to suppress another node's result by
   sending its ID first.
3. The worker remembers the results it stored during the last 10 to 20 minutes, by node and
   result ID, and skips a message that is delivered again after its rows were written but its
   acknowledgement got lost.

Limits, stated plainly:

- A result that is sent again later than the duplicate window after its first upload is stored a
  second time. Agents resend within seconds to minutes, so this needs an agent that was cut off
  between upload and acknowledgement for longer than the window and kept the batch.
- The worker's memory of stored IDs is per process. After a worker restart, or with several
  ingest processes, a message that is redelivered because its acknowledgement was lost can be
  stored twice. The window for this is the time between the insert and the acknowledgement of one
  batch.
- `measurements` is a plain MergeTree table. There is no deduplication at read time.
- The message ID got the node prefix in December 2026. A batch uploaded by a server before that
  update and sent again by the agent after it carries a new message ID, and the worker's memory
  starts empty after the restart. Such a batch is stored twice. This is a one-time effect of
  the update, limited to batches whose acknowledgement was lost in the minutes before it.
- Two nodes may send results with the same result ID. Both are stored. `result_id` in
  ClickHouse is therefore unique per node, not across nodes.

Inserts write traceroute details first and the measurement rows last. The rollups are fed by the
measurement rows, so a retry after a failure in between can repeat a detail row but never counts
a measurement twice.

## Messages that cannot be processed

A message is retried when the failure is not its own fault (ClickHouse or PostgreSQL unreachable):
it stays in the stream, nothing is lost and nothing counts against it. When a batch insert fails
while ClickHouse answers, the messages are inserted one by one so that only the bad one fails.

A message that fails on its own (payload cannot be decoded, node does not exist, row rejected by
ClickHouse) is retried `NETPULSE_INGEST_MAX_DELIVER` times (default 5) and then copied to the
stream `NP_DLQ` (subject `np.dlq.results`, kept 14 days) with the reason in the header
`Np-Dlq-Reason`, and removed from the result stream. If the copy fails, the message stays where it
is.

A result whose target was deleted after acceptance is stored with empty target dimensions.

## Enrichment

Copied onto every row from PostgreSQL at processing time: node country, continent, region, ASN,
network type, ownership and trust level, target category, provider slug and country, and the
scheduler bucket of the task (`diagnostic` for one-off jobs). The worker caches nodes and targets
and reloads them every 60 seconds, so a change (a node moved, a trust level changed) shows up in
new rows up to 60 seconds later. Rows already written keep the dimensions they were written with.

Traceroute hops get the origin AS of their address from the local GeoIP databases
(`geoip.Service.LookupASN`, wired into `ingest.Deps.ASNLookup` by the server). Every process
starts the GeoIP service, so the ingest role has it in any role split. The lookup is synchronous
and cached per address (`geoip.ASNCache`: 65,536 addresses, 6 hours for a known ASN, 30 minutes
for an address no database knows). It never asks the online routing source (RIPEstat): a remote
call of up to 20 seconds per hop would stall the worker, and an answer that depends on the
remaining daily request budget would give the same route different AS paths. While a database is
still downloading the answer is not cached and the hop stays 0.

Hops without a known AS (the home router, addresses in private or shared space, addresses no
database knows) keep ASN 0 in `hops.asn`, but they are left out of `as_path`. The schema comment
of `traceroutes.as_path` in `0001_init.sql` says "0 for an unmapped hop"; this was changed so
that a hop that answers only sometimes cannot make two traceroutes of the same route look like a
path change. Consecutive hops in the same AS collapse into one entry, also across an unknown hop
between them. `as_path_hash` is empty when no hop has a known AS. The `path_change` detector
reads only rows with a non-empty hash; the `path_changed` diagnosis of an incident compares the
`as_path` of diagnostic traceroutes with the one before the incident.

## latency_ms and loss_pct

| Type | `latency_ms` | `loss_pct` |
|---|---|---|
| ping | average RTT, when at least one reply came back | share of lost probes in percent, when at least one probe was sent |
| dns | resolve time | not set |
| http | total time | not set |
| tcp | connect time | not set |
| tls | handshake time | not set |
| quic | handshake time | not set |
| ntp | round-trip delay | not set |
| traceroute, throughput | not set | not set |

Except for ping, `latency_ms` is set for successful measurements only. The time until a failure
(a timeout after 5 seconds, for example) says nothing about how fast the target is and would
distort every percentile. A value of zero or below is stored as not set. Not set is NULL in
ClickHouse, and the rollup states skip NULL, so a failed measurement never counts as 0 ms.

## Quality score

`quality` is a number from 0 to 100. It starts at 100 and deductions are added up. The floor is 0.

| Rule | Deduction |
|---|---|
| Node trust level `quarantined` or `revoked`, or node status `quarantined` or `revoked` | quality is 0, nothing else is looked at |
| Trust level `pending` | 20 |
| Trust level `reduced` | 40 |
| Absolute clock offset of at least 2 s | 10 |
| Absolute clock offset of at least 10 s | 25 (instead of 10) |
| Absolute clock offset of at least 60 s | 50 (instead of 25) |
| Arrived at least 10 min after it started (`received_at` minus corrected `started_at`) | 5 |
| Arrived at least 1 h after it started | 15 (instead of 5) |
| Arrived at least 6 h after it started | 30 (instead of 15) |
| Node health `suspicious` | 60 |
| Node health `measurements_failing` | 30 |
| Node health `overloaded` | 15 |
| Node health `stale_config` | 10 |

Trust level, status and health are the node's values when the row is written, with the cache
delay described above.

Examples: a trusted, healthy node with a correct clock scores 100. A new community node that is
still `pending` scores 80. A trusted node whose clock is 30 seconds off scores 75. A `pending`
node with `measurements_failing` scores 50. A `suspicious` node scores at most 40.

**Rows with a quality below 50 are stored in `measurements` but left out of the target rollups**
(`agg_1m`, `agg_5m`, `agg_1h`, `agg_1d` filter on `quality >= 50`). These are the tables that
status, latency and availability of a target are read from. The rows stay available for
inspection of the node that produced them.

Three rollups count all rows, whatever their quality, because their question is about the nodes
or the platform and not about a target: `agg_node_1h` (per-node statistics, input of trust
scoring), `agg_global_1m` (throughput of the platform) and `agg_node_target_1m` (read by the node
state machine to find nodes whose measurements fail where other nodes succeed).

What the score does not cover: whether a result is plausible compared with other nodes (outlier
and consistency checks belong to trust scoring, which sets the trust level and the health value
`suspicious` that feed into this score).

## Backpressure

The API watches the number of results waiting in the stream. Above
`NETPULSE_INGEST_BACKPRESSURE_PENDING` (default 200000) every acknowledgement carries
`backoff_ms`: 5 seconds times backlog divided by threshold, at most 2 minutes. Agents wait that
long before the next upload and keep measuring into their local buffer. The stream itself is
bounded (`NETPULSE_RESULTS_STREAM_MAX_MB`, default 2048 MiB, 72 hours) and refuses new messages
when it is full, instead of dropping results that wait for the worker.

## Where to look

| Question | Place |
|---|---|
| How many results are accepted, duplicate, rejected, and why | metrics `netpulse_results_received_total`, `netpulse_results_rejected_total` |
| What the worker did | `netpulse_ingest_results_total{outcome=stored,duplicate,retried,dead_lettered}`, `netpulse_ingest_lag_seconds`, `netpulse_ingest_backlog` |
| Is the pipeline healthy | health registry entries `agent_api` and `ingest` |
| What was dead-lettered | stream `NP_DLQ` |
