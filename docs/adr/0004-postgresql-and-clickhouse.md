# ADR 0004: PostgreSQL for control data, ClickHouse for measurements

Status: accepted

## Context

NetPulse stores two kinds of data that behave differently.

| | Control data | Measurement data |
|---|---|---|
| Examples | nodes, identities, names, targets, plans, assignments, incidents, users, audit log | results, traceroutes, node metrics, rollups |
| Size | thousands to millions of rows | 864,000 rows per day with 20 nodes, 720 million per day with 10,000 |
| Writes | single rows, must be transactional (a node name is allocated exactly once) | append only, in batches |
| Reads | by key and by relation | aggregates over time by target, type, country and network |
| Changes | frequent updates | never updated, expires by age |

## Decision

Two databases.

- **PostgreSQL** holds the control plane. Transactions carry the invariants: atomic name
  sequences, enrollment, plan version tokens, the outbox of pending commands, and the audit
  entry in the same transaction as the change.
- **ClickHouse** holds measurements: one wide `measurements` table, `traceroutes`,
  `node_metrics`, and rollups maintained by materialized views at 1 minute, 5 minutes, 1 hour
  and 1 day, each with its own TTL.

The ingest worker copies the attributes a query needs (node country, ASN, network type, trust
level, target category) into each measurement row, so that ClickHouse queries need no join to
PostgreSQL.

## Alternatives considered

**PostgreSQL only**, with time partitioning or a time-series extension. One database to run and
back up. Rejected: the dominant queries are aggregations over many millions of rows by several
dimensions, with percentiles. A column store with pre-aggregated states answers them from a
small fraction of the data. In PostgreSQL the same result needs hand-built rollup tables and
jobs, and expiry by partition management. The heavy insert load would also share a database
with node identities.

**ClickHouse only.** One database as well. Rejected: the control plane needs what ClickHouse is
not built for. Updates and deletes are asynchronous mutations that rewrite data parts. There is
no transaction that allocates a name, inserts a node and writes an audit entry atomically.
Foreign keys and unique constraints do not exist.

**A metrics database** in the style of Prometheus. Rejected: the data is not a set of numeric
series with labels. A result is a wide record with typed details, and the number of
combinations of node, target and type is large and grows with every node.

## Consequences

Good:

- Each store does what it is good at. Public queries read rollups and stay fast as raw data
  grows.
- Retention is a table property in ClickHouse and needs no job.
- The two can be scaled, moved and upgraded separately.

Costs and risks:

- Two databases to run, monitor, upgrade and back up, with two different backup methods
  (`../operations/backup-restore.md`).
- No join and no transaction across them. A node renamed in PostgreSQL is not renamed in old
  measurement rows. That is intended: a row keeps the facts of its time. It also means a wrong
  enrichment cannot be corrected afterwards without rewriting data.
- Consistency is eventual. An incident in PostgreSQL can refer to measurements that have
  already expired in ClickHouse.
- Deleting one node's data needs two procedures, and the rollups per target cannot forget a
  single node at all (`../privacy.md`, limits).
- Aggregate states have sharp edges. A percentile state can only be merged with the same
  parameter list it was created with (`../architecture/data-model.md`, pitfalls). Every
  engineer who writes a query must know this.
- The 0001 ClickHouse schema uses plain `MergeTree` tables. Moving to replication later is a
  migration, not a setting (`../architecture/scalability.md`).
- Rollups multiply the write work: every insert into `measurements` feeds several materialized
  views.

## When to revisit

If an installation is meant to stay tiny forever (a handful of nodes, no public site), a
PostgreSQL-only mode would lower the entry cost. It is not planned. The query layer
(`backend/internal/chq`, shared by the public and the admin API) is the seam where it would attach.
