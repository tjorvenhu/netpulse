# ADR 0003: NATS JetStream as event bus

Status: accepted

## Context

Results arrive at the agent API in bursts and must end up in ClickHouse in large batches.
Between the two there has to be a buffer, for three reasons:

- The API must acknowledge an upload quickly, and only after the results are safe. An agent
  deletes what was acknowledged.
- ClickHouse wants few large inserts, and it can be slow or down for a while.
- Other parts react to the same data and to each other: intelligence to results, notifications
  to incidents, the event stream for browsers to all of it.

The roles of the server may run in different processes (ADR 0001), so the buffer cannot be
process memory.

## Decision

NATS with JetStream. Three streams (`../architecture/components.md`):

| Stream | Content | Limits |
|---|---|---|
| `NP_RESULTS` | one message per result on `np.results.<node_id>`, with the result ID as `Nats-Msg-Id` | 72 hours, size limit, new messages are refused when full |
| `NP_EVENTS` | node, incident, anomaly, routing and measurement events | 24 hours |
| `NP_DLQ` | results that failed processing repeatedly | 14 days |

The ingest worker reads `NP_RESULTS` through one durable consumer and acknowledges a message
after its row is written.

## Alternatives considered

**Queues in process memory (Go channels).** No extra service. Rejected: results acknowledged to
an agent would be lost on every restart, and the API and the worker could never run in
different processes.

**Apache Kafka.** The usual choice for a durable log with consumer groups, and it scales far
beyond what this project needs. Since version 4.0 it runs without ZooKeeper. It is still a JVM
service with its own storage layout, tuning and operational knowledge. Rejected as too heavy
for a single-server deployment that a volunteer maintains.

**Redis Streams.** Consumer groups, acknowledgements and a list of pending entries exist. Message
safety depends on how persistence and replication of the Redis instance are configured, and the
data set lives in memory. Rejected: it would be a second in-memory store whose durability
depends on settings a self-hoster may not check, used for the one path where loss is not
acceptable.

**A queue table in PostgreSQL.** No new component, and transactional with the control data.
Rejected: at 833 results per second (stage 2 in `../architecture/scalability.md`) every result
would be an insert and a delete in the database that also holds node identities. That is write
ahead log volume and vacuum work on the most valuable database, for data that only passes
through. Fan-out to several consumers would have to be built by hand.

## Consequences

Good:

- The API acknowledges after a durable publish. A crash of the worker or of ClickHouse loses
  nothing that was acknowledged.
- A resent batch is filtered inside the deduplication window by message ID, before it reaches
  the worker.
- Backpressure has a defined shape: when the stream is full, publishes fail, the API answers
  with a backoff, and agents keep results in their own buffer.
- Several workers can share one consumer, so ingestion scales by adding processes.
- One small server binary, one container.

Costs and risks:

- A third stateful service to run, watch and upgrade.
- A NATS server without an authorization block accepts every client, and its monitoring port
  has no authentication. Anyone who can reach it can publish results that bypass signature
  checks. It must stay on the internal network (`../security/threat-model.md`, B5-1).
- One message per result makes the bus the first CPU cost at scale
  (`../architecture/scalability.md`, bottleneck 3). Batching messages
  is the answer if a load test shows the need. It is not built.
- The deduplication window is bounded (`NETPULSE_INGEST_DEDUP_WINDOW`, default 10 minutes,
  at most 24 hours). An agent that resends after a longer outage is not caught by the bus. The
  worker's own set of recent result IDs (`ingest/worker.go`, `recentIDs`) also spans only
  10 to 20 minutes. Such a duplicate is stored twice.
- The stream has a size limit. If the worker is down for long enough, uploads are refused and
  the agents' buffers fill. After that, results are lost at the edge. This is the intended order
  of failure, and it must be visible in monitoring.
- The stream is not in the backup. A restore loses what was in flight
  (`../operations/backup-restore.md`).
- Delivery to the worker is at least once. The worker must be idempotent.

## When to revisit

If the platform needs replay of months of raw events, or stream processing with joins, a log
system such as Kafka becomes the better tool. Nothing in the current design needs either:
history lives in ClickHouse.
