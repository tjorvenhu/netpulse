# Data retention

What is kept, for how long, how to change it, and how much disk it needs.

Two kinds of values appear below. Values marked "schema" are set in
`backend/migrations/clickhouse/0001_init.sql` and are in effect on a fresh installation. ClickHouse
expires them by TTL. Values marked "cleanup job" are PostgreSQL rows that the cleanup job
(`backend/internal/cleanup`) deletes.

## Principles

1. Raw data is short lived. Aggregates live long. The longer the retention, the coarser the data.
2. A rollup cannot be rebuilt once the raw rows behind it are gone. Retention must therefore be
   ordered: raw is shorter than or equal to 1 minute, which is shorter than or equal to 5
   minutes, and so on.
3. Personal data is kept for the shortest time that the purpose allows (`../privacy.md`).
4. Evidence stays. Incidents, their timeline and notable routing events are the archive of the
   platform and are not expired.

## ClickHouse

| Table | Content | Default | Source | Setting key |
|---|---|---|---|---|
| `measurements` | raw results | 7 days | schema | `retention.raw_days` |
| `traceroutes` | paths with hops | 30 days | schema | `retention.traceroute_days` |
| `node_metrics` | one row per heartbeat | 30 days | schema | `retention.node_metrics_days` |
| `agg_1m` | rollup per minute | 30 days | schema | `retention.agg_1m_days` |
| `agg_5m` | rollup per 5 minutes | 90 days | schema | `retention.agg_5m_days` |
| `agg_1h` | rollup per hour | 2 years (730 days) | schema | `retention.agg_1h_days` |
| `agg_1d` | rollup per day | unlimited | schema | `retention.agg_1d_days`, 0 means unlimited |
| `agg_node_1h` | per node and hour | 2 years (730 days) | schema | `retention.agg_node_1h_days` |
| `agg_global_1m` | platform throughput | 400 days | schema | none, fixed |
| `routing_events` | raw BGP updates | 7 days | schema | `retention.routing_raw_days` |
| `routing_stats_1m` | announcements and withdrawals per minute | 2 years (730 days) | schema | none, fixed |
| `routing_notable` | notable routing events | unlimited | schema | none |
| `coverage_snapshots` | state of the measurement network | 5 years (1825 days) | schema | none, fixed |
| `incident_snapshots` | incident state over time | unlimited | schema | none |
| `agg_node_target_1m` | success per node and target, for the node state machine | 2 days | schema (0002) | none, fixed |
| `agg_perspective_1m` | per node perspective, for the detectors | 3 days | schema (0005) | none, fixed |
| `throughputs` | one row per throughput test, with node ID | 400 days | schema (0007) | none, fixed |

These are the final keys. `PATCH /api/admin/v1/storage/retention` accepts all of them (see the
limits below). Tables with "none" in the last column keep the TTL of the schema.

## PostgreSQL

PostgreSQL has no TTL. The rows below are removed by the cleanup job (`backend/internal/cleanup`).
It runs in the `scheduler` role once an hour, in one process at a time behind an advisory lock
(`intelligence_loop_state`, loop `cleanup`). Each rule deletes in batches of 5,000 rows and at most
200 batches per run, the rest follows an hour later. Each run logs the rows per table and counts
them in `netpulse_cleanup_rows_total{table}`. `netpulse_cleanup_last_duration_seconds` holds the
duration of the last run. Migration `0011_cleanup.sql` adds the indexes the rules need.

Only `retention.audit_log_days` can be changed. The other values are constants in the package.

| Table | Default | Status | Reason |
|---|---|---|---|
| `incidents`, `incident_events`, `incident_evidence`, `incident_entities` | unlimited | by design | the public record of what happened |
| `anomalies` linked to an incident | unlimited | by design | evidence |
| `anomalies` without an incident | 400 days after detection, if not open and not evidence of an incident | cleanup job | useful for tuning thresholds over one year of seasons, no use after that |
| `audit_logs` | 400 days, `retention.audit_log_days` | cleanup job | see below |
| `node_events` | 400 days | cleanup job | same horizon as the audit log, they are read together |
| `node_networks` (address history) | 90 days | cleanup job | personal data. Needed for Sybil analysis and abuse handling, not longer |
| `node_locations` | 400 days, the newest row of each node is always kept | cleanup job | relocation history explains renames |
| `measurement_erasures` | open requests until they finish; finished and failed ones 400 days after `finished_at` | cleanup job | proof of what was deleted and when. Holds no measurement data |
| `node_name_history` | as long as the node row exists | by design | old names must stay resolvable in incidents and logs |
| `node_trust_scores` | 90 days, level changes 400 days | trust engine: deletes in every run (`trust.history_days`, `trust.level_change_days`), not the cleanup job | the current value is in `nodes`. History is for the operator's chart |
| `node_trust_state` | as long as the node row exists | by design | one row per node, overwritten in every run of the trust engine |
| `node_claims` | 30 days after expiry or use | cleanup job | only a hash, but no purpose after that |
| `sessions` | 30 days after expiry or revocation | cleanup job | holds address and user agent |
| `user_tokens` | 7 days after expiry or use | cleanup job | |
| `scheduler_runs`, `source_sync_runs`, `community_runs` | 90 days after the start, finished runs only | cleanup job | diagnostics |
| `measurement_jobs` | 90 days after completion (or after `not_after` for expired jobs) | cleanup job | results live in ClickHouse |
| `notification_deliveries` | 90 days, pending deliveries stay | cleanup job | payload can contain recipient details |
| `external_status_events` | unlimited | by design | public information, evidence for incidents |
| `external_signals` | 90 days after the signal ended (`retention_days` per source) | the connector deletes its own ended rows | evidence for incidents. Licence and attribution are kept per row |
| `node_agent_starts` | `trust.correlated_days`, the newest row of each node is kept | trust engine | trust indicator I5. Deleted with the node's history |
| `node_key_rotations` | as long as the node row exists | by design | key fingerprints, no address. Security history of the node |
| `abuse_reports` | 2 years after resolution (`resolved` or `rejected`, counted from `updated_at`) | cleanup job | holds the contact of the reporter. Long enough to recognize a repeated complaint |
| `target_blocklist` | until removed or `expires_at` | by design | an opt-out must keep working. `requested_by` can be cleared when the report expires |
| `contributor_stats_daily`, `contributor_scores`, `node_contributions` | as long as the account or node exists | by design (`ON DELETE CASCADE`) | |
| `community_events` | unlimited, `user_id` is set to NULL when the account is deleted | by design | network milestones |
| `nodes` of retired or revoked nodes | row kept, personal fields cleared 30 days after retirement | cleanup job | see "Personal data" |

### Audit log: why 400 days

The audit log answers "who changed this, and when". The default is 400 days.

- Reviews and investigations often start late. A wrong target approval or a quiet change of a
  retention setting may be noticed months afterwards. One year covers a full cycle of everything
  that happens once a year. The extra 35 days cover the time between "we should look at last
  year" and somebody doing it.
- The log holds personal data: the address of the actor and a label. Keeping it forever would
  conflict with storage limitation. A fixed horizon is easier to defend than "until somebody
  cleans up".
- It is the same order of magnitude as the node event log, so a node's history and the actions
  on it expire together.

An operator who needs a longer period (for example for a contractual obligation) sets
`retention.audit_log_days` (90 to 3650 days) through `PATCH /api/admin/v1/storage/retention`. The
change is written to `system_settings` and the audit log. No table is altered: the cleanup job
reads the value at its next run. A stored value outside the bounds is clamped to them. Entries about security actions (key rotation, emergency stop, role
changes) can be exported before they expire with `GET /api/admin/v1/audit-logs`.

## NATS

| Stream | Retention | Note |
|---|---|---|
| `NP_RESULTS` | 72 hours and a size limit (`NETPULSE_RESULTS_STREAM_MAX_MB`, default 2048) | a buffer, not a store. Normally empty within seconds |
| `NP_EVENTS` | 24 hours, 256 MiB | fan-out between roles: scheduler triggers, notification hints and change notices for the SSE streams |
| `NP_DLQ` | 14 days, 512 MiB | results the ingest worker could not process |
| `NP_NONCES` (key-value) | 190 seconds per key (twice the allowed clock skew plus 10 s), 256 MiB | nonces of agent requests, only with `NETPULSE_SHARED_STATE=nats` |
| `NP_LIMITS` (counters) | 2 hours per counter, 128 MiB, in memory | rate limit counters, only with `NETPULSE_SHARED_STATE=nats` |
| `NP_RESULTS_SEEN` (key-value) | 25 hours per key, 1 GiB | IDs of stored results for late duplicates (`data-quality.md`) |
| `NP_TICKS` (key-value) | seconds, in memory | which process computes the next live tick |

The ages and the sizes of `NP_EVENTS` and `NP_DLQ` are constants in `bus.EnsureStreams`
(`backend/internal/bus/bus.go`).

## Logs

The server writes JSON logs to standard output. They contain client addresses and, for agent
requests, node IDs. How long they live is decided by the log system of the deployment. Recommended:
30 days.

## Changing retention at runtime

### Through the admin API

The operations center has no storage page. Retention is read and changed through the admin API
with a session of an administrator.

1. `GET /api/admin/v1/storage` returns the size and row count of every table and, per setting,
   the stored value (`days`) and the TTL in effect in ClickHouse (`applied_days`).
2. `PATCH /api/admin/v1/storage/retention` with the keys to change.
3. The server validates the value (see limits below), stores it in `system_settings`, writes an
   audit log entry, and runs the matching statement
   (`backend/internal/adminapi/intel/storage.go`):

```sql
ALTER TABLE measurements MODIFY TTL toDateTime(started_at) + INTERVAL 14 DAY
```

4. ClickHouse applies the new rule. With the default setting `materialize_ttl_after_modify = 1`
   it also applies it to data that already exists, as a background mutation. On a large table
   that mutation takes time and I/O.

Shortening a retention deletes data. That cannot be undone. Lengthening a retention does not
bring back what already expired. The API asks for no confirmation. The answer lists every
altered table with `from_days` and `to_days`.

### Limits the server enforces

| Rule | Reason |
|---|---|
| `retention.raw_days` 1 to 90, `retention.agg_1m_days` 1 to 365, `retention.agg_5m_days` 1 to 1095, `retention.agg_1h_days` 30 to 3650, `retention.agg_1d_days` 0 to 36500, 0 means unlimited | more than 90 days of raw data is an archive, not a buffer |
| raw is at most 1 minute, which is at most 5 minutes, which is at most 1 hour, which is at most 1 day (unless 1 day is unlimited) | a finer rollup must not outlive the coarser one, otherwise long ranges have holes |
| `retention.traceroute_days` 1 to 365, `retention.node_metrics_days` 1 to 365, `retention.agg_node_1h_days` 30 to 3650, `retention.routing_raw_days` 1 to 90 | outside the chain, each stands alone |
| `retention.audit_log_days` 90 to 3650 | an attacker with an administrator session must not be able to erase fresh traces by setting it to 1 |

Deviation from the first proposal: the lower bounds of raw (3 days) and of the rollups (2, 8 and
91 days) are not enforced. The server accepts 1 day. An operator who shortens raw data below 72
hours also shortens the validation of new nodes (`trust.validation_hours`, `../trust.md`).

### By hand

The statements the retention manager runs can also be run by an operator. They were checked
against ClickHouse 26.8.

```sql
-- change
ALTER TABLE agg_1m MODIFY TTL bucket + INTERVAL 45 DAY

-- remove the expiry
ALTER TABLE agg_1h REMOVE TTL

-- see what is in effect
SELECT name, extract(engine_full, 'TTL [^S]+') AS ttl
FROM system.tables
WHERE database = currentDatabase() AND engine LIKE '%MergeTree'
```

A value changed by hand is not written to `system_settings`. `GET /api/admin/v1/storage` then
shows a `days` that differs from `applied_days`. Nothing reconciles the two by itself: the next
`PATCH` of that key sets the TTL again. Prefer the API.

### Dropping whole parts

Tables partitioned by day with a TTL in days expire part by part. The table setting
`ttl_only_drop_parts = 1` makes ClickHouse drop such parts instead of rewriting them. It is not
part of 0001. Recommended as an additive migration for `measurements`, `traceroutes`,
`node_metrics`, `agg_1m` and `routing_events`.

## Storage estimate

### Read this first

The bytes per row below are assumptions, not measurements of a real installation. Nobody has
run this system with real nodes yet. The model is given as formulas so that an operator can put
in measured values. Measure them like this once the system has run for a few days:

```sql
SELECT
    table,
    sum(rows)                                        AS rows,
    sum(data_compressed_bytes)                       AS bytes,
    round(sum(data_compressed_bytes) / sum(rows), 1) AS bytes_per_row
FROM system.parts
WHERE active AND database = currentDatabase()
GROUP BY table
ORDER BY bytes DESC
```

One data point exists: 20,000 generated rows inserted into the 0001 schema on ClickHouse 26.8
took about 21 bytes per raw row and 3 to 23 bytes per rollup row. Generated data repeats itself
and compresses far better than real results. Treat those numbers as a lower bound.

### Formulas

Inputs:

| Symbol | Meaning |
|---|---|
| `N` | nodes that report |
| `A` | mean number of recurring tasks per node |
| `I` | mean task interval in seconds |
| `g` | mean number of nodes that share a country and an ASN and measure the same target |
| `D_t` | retention of table `t` in days |
| `b_t` | compressed bytes per row of table `t` |

Rows:

```
raw rows per day            R   = N * A * 86400 / I
series                      K   = N * A / g
rollup rows per day (L sec) R_L = K * min(86400 / L, 86400 / I)
node rollup rows per day    R_n = N * types_per_node * 24
heartbeat rows per day      R_h = N * 86400 / heartbeat_interval
traceroute rows per day     R_t = N * traceroute_tasks * 86400 / traceroute_interval
```

A series is one combination of target, type, IP version, node country and node ASN: the sort key
of the rollups without the bucket. A series writes at most one rollup row per bucket, and never
more rows than it has measurements.

Disk:

```
bytes(t) = rows_per_day(t) * D_t * b_t
```

For `agg_1d` and the other tables without expiry, `D_t` is the age of the installation.

### Worked example: 20 nodes

Assumptions: `N = 20`, `A = 60`, `I = 120`, `g = 1.25`, 6 measurement types per node, heartbeat
every 45 seconds, 10 traceroute tasks per node every 900 seconds. Bytes per row are placeholders
chosen above the generated-data lower bound.

| Table | Rows per day | Days | Assumed bytes per row | Disk |
|---|---|---|---|---|
| `measurements` | 20 * 60 * 720 = 864,000 | 7 | 60 | 0.36 GB |
| `agg_1m` | 960 * 720 = 691,200 | 30 | 40 | 0.83 GB |
| `agg_5m` | 960 * 288 = 276,480 | 90 | 50 | 1.24 GB |
| `agg_1h` | 960 * 24 = 23,040 | 730 | 120 | 2.02 GB |
| `agg_1d` | 960 | 365 per year | 400 | 0.14 GB per year |
| `agg_node_1h` | 20 * 6 * 24 = 2,880 | 730 | 80 | 0.17 GB |
| `node_metrics` | 20 * 1,920 = 38,400 | 30 | 40 | 0.05 GB |
| `traceroutes` | 20 * 10 * 96 = 19,200 | 30 | 400 | 0.23 GB |
| Sum after two years | | | | about 5.0 GB plus 0.14 GB per further year |

GB means 10^9 bytes. `K = 20 * 60 / 1.25 = 960`. With a 120 second interval a series has 720
measurements per day, so the 1 minute rollup has 720 rows per series and day, not 1,440.

Not in the table:

- `routing_events`: the volume depends on the RIS Live subscription (all updates or only watched
  prefixes). It can be the largest table of the installation. Measure it on the first day.
- PostgreSQL: small. The largest tables are `measurement_assignments` (`N * A` rows) and
  `node_events`. Expect well under 1 GB at this size.
- NATS: bounded by the stream limits, 2 GiB by default.
- Free space for merges and mutations. Keep at least 30 percent of the ClickHouse volume free.

### What the example shows

In a small, spread-out network the rollups are larger than the raw data. A minute bucket rarely
holds more than one measurement per series, so the 1 minute rollup has almost as many rows as
the raw table and keeps them four times as long. Rollups start to save space when many nodes
share a country and network (large `g`) or when intervals are short. This is expected and is
discussed in `scalability.md`. An operator who needs less disk at this size can shorten
`retention.agg_1m_days` first. The 1 minute resolution only serves short ranges.

## Personal data in retention terms

The address of a residential node is personal data (`../privacy.md`). These are all the places
where the platform stores a node address or something close to one, and what happens to them.

| Place | Content | Lives | Deleted when |
|---|---|---|---|
| `nodes.ipv4`, `nodes.ipv6` | last seen public source address | while the node is active | overwritten on every change. Cleared when the node is deleted by its owner or deregisters itself, and by the cleanup job 30 days after retirement or revocation |
| `nodes.prefix_v4`, `nodes.prefix_v6` | announced prefix of that address | same | same |
| `nodes.latitude`, `nodes.longitude`, `nodes.city` | GeoIP estimate or operator correction | same | same. Country, ASN and network type stay: they are needed to read old measurements |
| `node_networks.ip`, `.prefix` | address history | 90 days | rows removed with the node (`ON DELETE CASCADE`) or by the cleanup job |
| `node_locations` | location history | 400 days | same |
| `sessions.ip`, `audit_logs.ip` | address of a signed-in user | 30 days after expiry, 400 days | cleanup job |
| request logs | client address | log system of the deployment | log rotation |
| ClickHouse | no node address in any table. `node_id` is a pseudonym | per table TTL | on request, see below |
| `traceroutes.hops.addr` | router addresses on the path. The first hops of a residential node are in its provider's access network | 30 days | TTL, or on request |

### Deleting a node's data on request

The procedure is described step by step in `../privacy.md`. In retention terms:

1. PostgreSQL: the personal fields of the `nodes` row are cleared at once. The history rows are
   deleted. The row itself stays with its name, country and ASN, so that old incidents and
   assignments still resolve.
2. ClickHouse rows that carry the node ID are deleted with mutations by the `datarights` job
   of the scheduler role (`backend/internal/datarights`), when the owner, an administrator or an
   account deletion asks for it. The request is a row in `measurement_erasures`. Tables:
   `measurements`, `traceroutes`, `throughputs`, `node_metrics`, `agg_node_1h`,
   `agg_node_target_1m`, `agg_perspective_1m`. Per table the job lists the partitions with
   matching rows and runs one mutation per partition, waits for it (`mutations_sync = 2`) and
   checks that no matching row is left before it records the table as done. A restart continues
   with the tables not yet done; repeating a table is harmless. For a node that still measures
   only rows up to the time of the request are deleted, so the request ends. Tested against
   ClickHouse 26.8. The statements have this form:

```sql
SELECT DISTINCT _partition_id FROM measurements WHERE node_id = {node:UUID}
ALTER TABLE measurements DELETE IN PARTITION ID '{partition}' WHERE node_id = {node:UUID}
```

   ClickHouse migration 0008 adds a `bloom_filter` index on `node_id` to `traceroutes` and
   `throughputs`, so that the search skips granules. It applies to parts written after the
   migration; the older parts expire by TTL.

   For a network that opted out (a blocklist entry), the same job deletes the rows of the
   targets the entry covers from every table with a target ID (`measurements`, `traceroutes`,
   `throughputs`, `agg_1m`, `agg_5m`, `agg_1h`, `agg_1d`, `agg_node_target_1m`), and for a
   prefix entry the measurements whose `resolved_ip` lies in the prefix.

3. For a node, the rollups `agg_1m` to `agg_1d` are not changed. They hold no node ID. A node appears in
   them only as part of a count and of an approximate distinct-count state, keyed by country and
   ASN. Deleting rows from the source table does not change a materialized view target, and the
   states cannot be reduced by one member. Where a country and ASN combination has a single
   node, the rollup rows of that combination describe that node's connection, without naming
   it. This is a residual privacy limit and is stated in `../privacy.md`.
4. Backups keep deleted data until they expire. Backup retention is part of the answer to "when
   is it gone" (`../operations/backup-restore.md`).
