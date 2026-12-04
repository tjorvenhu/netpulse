# Monitoring

How to watch a NetPulse installation: probes, metrics, logs, traces, suggested alerts, and how
the platform keeps its own failures apart from failures of the Internet.

Metric names are owned by the code. The names in this document were read from the controller
core after it was merged. Other roles add their own metrics, and names can change. The
authoritative list is what `/metrics` returns on your installation.

## Health and readiness

| Endpoint | Service | Answer | Use |
|---|---|---|---|
| `GET /healthz` | server | 200 while the process serves requests | container health check, restart decisions |
| `GET /readyz` | server | JSON `{"status": ..., "checks": {...}}`. 200 when every check passes, 503 otherwise | load balancer, deploy gate, external uptime check |
| `GET /metrics` | server | Prometheus text format | scraping |
| `GET /healthz` | web application | 200 | container health check |

Checks behind `/readyz` in the controller core: `postgres`, `clickhouse`, `nats` and
`migrations`. Each entry is `ok` or a short message. Roles may register more checks. The answer
of a healthy server, as observed on a test stack:

```json
{"checks":{"clickhouse":"ok","migrations":"ok","nats":"ok","postgres":"ok"},"status":"ready"}
```

The server image has no shell. Its container health check is the binary itself:
`netpulse-server healthcheck`, which asks its own `/healthz`.

`/healthz` says nothing about whether the platform works. A server can be healthy while no
agent can reach it. Readiness and the alerts below cover that.

### Operations center

The same state is visible to staff under Operations: pipeline, queues, storage and logs
(`GET /api/admin/v1/pipeline`, `/queues`, `/storage`, `/logs`), and the scheduler state under
Measurements. Use the operations center to look, and metrics with alerts to be woken.

`GET /api/admin/v1/system/health` lists one component per check. Every process registers the
checks of the roles it runs and writes their results to the PostgreSQL table `component_health`
every 30 seconds (`backend/internal/observability/healthboard`). The admin API merges its own
checks with the reports of the other processes, so a split installation shows all roles in one
list. With the same component in several processes, the worst state wins and its detail names
the process (host name and process id). A process removes its rows when it stops. A component
whose only report is older than 90 seconds shows as `unknown` with the time of that report.
Reports older than a day are deleted.

| Component | Role | Judged from |
|---|---|---|
| `postgres`, `clickhouse`, `nats`, `geoip` | every process | a ping, the loaded location databases |
| `agent_api`, `nodes`, `community` | api | process state; `community` from `community_runs` |
| `ingest` | ingest | lag and last insert of the process |
| `scheduler`, `cleanup` | scheduler | `scheduler_runs` and the scheduler settings; `intelligence_loop_state` (row `cleanup`) |
| `intelligence`, `incidents` | intelligence | `intelligence_loop_state` (rows `intelligence.detector`, `incidents`) |
| `routing` | routing | RIS Live connection and the writer of the process |
| `discovery` | discovery, with `NETPULSE_DISCOVERY_SYNC` | `external_sources.health` of the enabled sources |
| `notify` | notify | `notification_deliveries`: pending deliveries older than 10 minutes, a day of only failures |

Checks that read a table judge the runs of whichever process holds the advisory lock, so every
process reports the same state. A run job is unknown before its first run, failing when its last
run failed and none succeeded since, and degraded when nothing succeeded for three intervals. An
active emergency stop or a switched-off scheduler shows the scheduler as degraded.

A component that is `failing` in two reports in a row of one process is sent to the platform
notification channels as `platform.problem`, once per failure (`np.events.platform.component`,
`../architecture/notifications.md`, "Platform problems"). So are a mass offline of nodes and the
mass demotion stop of the trust engine. Degraded and unknown states are not sent. Every problem
has an end, sent as `platform.problem.resolved`: the component works again, at least
`NETPULSE_NODE_MASS_OFFLINE_RECOVERED_SHARE` (0.8) of the nodes of a mass offline report again
(after `NETPULSE_NODE_MASS_OFFLINE_MAX_DURATION`, 24 h, it is closed and the message says how many
are still offline), a complete pass of the trust engine stays within its limit.

#### Server processes

The health page also lists every server process that wrote reports (`instances` in
`/system/health`, "Server processes" in the operations center): its name (host name and process
id), whether it is the process that answered, its components, its last report and a state.

| State | Meaning |
|---|---|
| `reporting` | the newest report is at most 90 seconds old |
| `late` | older, not yet silent |
| `silent` | no report for `NETPULSE_INSTANCE_SILENT_AFTER` (default 5 minutes, 2 minutes to 24 hours) |

A silent process is announced once as `platform.problem` (code `instance_silent`), shown as an
alert on the overview and makes the system state at least degraded. The judge is whichever process
holds the advisory lock of the check; the open problem is a row of `platform_problems`
(migration 0020), so several processes announce it once. A process judges nobody before
`NETPULSE_INSTANCE_SILENT_AFTER` has passed since its own start, so a deploy that replaces every
process does not announce the old ones at once.

The problem ends when the process reports again, or when an operator retires it. A process that
was removed on purpose (scaled down, renamed host) is retired with "Retire" on its row
(`POST /api/admin/v1/system/instances/{instance}/retire`, permission `settings.write`, audit
`system.instance_retire`). That deletes its reports and sends the end of the problem. A process
that still reports cannot be retired. Reports older than a day are deleted anyway; a silent
process stays in the list from its open problem until it reports again or is retired. Closed
problems are deleted after 90 days.

## Metrics

### Access

`/metrics` answers in three cases only:

1. the request comes from loopback,
2. the request comes directly from an address inside `NETPULSE_TRUSTED_PROXIES` (a request that
   a proxy merely forwards for somebody else does not count),
3. the request carries `Authorization: Bearer <NETPULSE_METRICS_TOKEN>`.

Everyone else gets 404. Do not route `/metrics` through the public proxy. Scrape it over the
internal network.

```yaml
# prometheus.yml
scrape_configs:
  - job_name: netpulse
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/netpulse-metrics-token
    static_configs:
      - targets: ["server:8080"]
```

With several server processes, scrape each one. Counters are per process.

### Categories

| Category | Metrics | What it tells |
|---|---|---|
| HTTP | `netpulse_http_requests_total{route, method, code}`, `netpulse_http_request_duration_seconds{route, method}` | traffic, errors and latency per route, for the agent API and the other APIs |
| Agent API | `netpulse_agent_requests_rejected_total{code}`, `netpulse_enrollments_total{outcome}`, `netpulse_heartbeats_total`, `netpulse_plans_served_total` | whether agents get through, and why not |
| Results at the API | `netpulse_results_received_total{outcome}` (accepted, duplicate, rejected), `netpulse_results_rejected_total{reason}`, `netpulse_results_backlog` | what agents deliver and what waits for the worker |
| Ingest worker | `netpulse_ingest_results_total{outcome}` (stored, duplicate, retried, dead_lettered), `netpulse_ingest_batches_total{outcome}` (ok, failed), `netpulse_ingest_insert_seconds`, `netpulse_ingest_lag_seconds`, `netpulse_ingest_backlog`, `netpulse_ingest_last_batch_rows` | whether results reach ClickHouse, and how late |
| Nodes | `netpulse_nodes{status}`, `netpulse_node_transitions_total{to}` | size and state of the network |
| Process | `go_*`, `process_*` | memory, goroutines, file descriptors, CPU |
| Intelligence loops | `netpulse_intelligence_loop_runs_total{loop}`, `netpulse_intelligence_loop_errors_total{loop}`, `netpulse_intelligence_loop_skipped_locked_total{loop}`, `netpulse_intelligence_loop_last_duration_seconds{loop}`, `netpulse_intelligence_loop_items{loop}`. `loop` is `intelligence.detector`, `intelligence.baselines`, `incidents` or `trust`. Exported by the `intelligence` role | whether detection, baselines, incidents and trust run, and how long a pass takes. A process that waits for the lock counts `skipped_locked` |
| PostgreSQL cleanup | `netpulse_cleanup_rows_total{table}`, `netpulse_cleanup_last_duration_seconds`. Exported by the `scheduler` role | whether expired rows are removed |
| Data rights | `netpulse_datarights_accounts_deleted_total`, `netpulse_datarights_erasures_total{outcome}` (done, failed), `netpulse_datarights_rows_erased_total{table}`. Exported by the `scheduler` role; health check `datarights` | whether scheduled account deletions and measurement erasures run. A `failed` erasure is listed on the page "Data rights" of the operations center |
| Scheduler, routing, discovery, notifications | no Prometheus metrics of their own. Their state is in the health checks of the operations center (`GET /api/admin/v1/system/health`) and in their run tables (`scheduler_runs`, `source_sync_runs`, `notification_deliveries`) | run duration, last successful run, errors per source or channel |

The codes of `netpulse_agent_requests_rejected_total` are the error codes of the agent
protocol: `bad_signature`, `clock_skew`, `replay`, `revoked`, `rate_limited`, `too_large`,
`unsupported_protocol`, `invalid`, `unknown_node`, `unavailable`. Each has a typical cause:

| Code rising | Likely cause |
|---|---|
| `bad_signature` on all nodes | the reverse proxy rewrites the path or the body (`deployment.md`) |
| `clock_skew` on all nodes | the clock of the server is wrong |
| `clock_skew` on a few nodes | those nodes have wrong clocks. They correct themselves from the server time in the answer |
| `unknown_node` on many nodes | the database was restored to an older state, or lost (`backup-restore.md`) |
| `rate_limited` | a misbehaving agent, or `NETPULSE_TRUSTED_PROXIES` is empty and all agents share one address |
| `replay` | a proxy or client retries signed requests, or several API processes without a shared replay cache |
| `unavailable` | a store behind the API does not answer |

### The stores

NetPulse does not export metrics of PostgreSQL, ClickHouse or NATS. Use their own means:

| Store | What to watch | How |
|---|---|---|
| PostgreSQL | connections against `max_connections`, replication lag if replicated, dead tuples on `nodes` (updated on every heartbeat), disk | a PostgreSQL exporter, or `pg_stat_activity` and `pg_stat_user_tables` |
| ClickHouse | disk, number of active parts per partition, failed or slow merges, memory, rejected inserts | its Prometheus endpoint if enabled, or `system.parts`, `system.merges`, `system.errors` |
| NATS | stream size against its limit, consumer pending and redelivered messages | the monitoring port 8222 (`/healthz`, `/jsz`), internal only because it has no authentication |
| Host | disk, memory, CPU, clock synchronization | a node exporter |

## Suggested alerts

Rules in Prometheus format. The expressions use the metrics listed above. Thresholds are
starting points and were not tuned on a running installation. Adjust `for` and the numbers
after a few weeks of data. The rule file below passes `promtool check rules` (11 rules). That
checks the syntax, not whether an alert fires at the right moment.

```yaml
groups:
  - name: netpulse
    rules:
      - alert: NetPulseServerDown
        expr: up{job="netpulse"} == 0
        for: 2m
        labels: {severity: critical}
        annotations:
          summary: "A NetPulse server process cannot be scraped"

      - alert: NetPulseNoHeartbeats
        expr: rate(netpulse_heartbeats_total[5m]) == 0 and on() sum(netpulse_nodes) > 0
        for: 5m
        labels: {severity: critical}
        annotations:
          summary: "No agent heartbeat for 5 minutes although nodes are registered"
          description: "Agents cannot reach the controller. Check proxy, DNS, certificate and the server clock."

      - alert: NetPulseNodesOffline
        expr: sum(netpulse_nodes{status="offline"}) / sum(netpulse_nodes{status=~"online|degraded|offline"}) > 0.3
        for: 5m
        labels: {severity: warning}
        annotations:
          summary: "More than 30 percent of the nodes are offline"

      - alert: NetPulseIngestLag
        expr: netpulse_ingest_lag_seconds > 120
        for: 5m
        labels: {severity: warning}
        annotations:
          summary: "Results reach ClickHouse more than 2 minutes late"

      - alert: NetPulseIngestBacklog
        expr: netpulse_results_backlog > 100000
        for: 10m
        labels: {severity: warning}
        annotations:
          summary: "Results are piling up in the stream"
          description: "At 200000 (default) agents are asked to slow down. When the stream is full, uploads are refused."

      - alert: NetPulseIngestStalled
        expr: rate(netpulse_ingest_results_total{outcome="stored"}[10m]) == 0 and rate(netpulse_results_received_total{outcome="accepted"}[10m]) > 0
        for: 10m
        labels: {severity: critical}
        annotations:
          summary: "Results are accepted but none is written to ClickHouse"

      - alert: NetPulseInsertFailures
        expr: increase(netpulse_ingest_batches_total{outcome="failed"}[10m]) > 0
        for: 0m
        labels: {severity: warning}
        annotations:
          summary: "ClickHouse insert batches fail"

      - alert: NetPulseDeadLetters
        expr: increase(netpulse_ingest_results_total{outcome="dead_lettered"}[30m]) > 0
        for: 0m
        labels: {severity: warning}
        annotations:
          summary: "Results were moved to the dead letter stream"
          description: "A result could not be processed after repeated attempts. Usually a schema mismatch after an upgrade."

      - alert: NetPulseSignatureRejections
        expr: sum(rate(netpulse_agent_requests_rejected_total{code=~"bad_signature|clock_skew"}[5m])) > 0.5 * sum(rate(netpulse_http_requests_total{route=~"/agent/.*"}[5m]))
        for: 5m
        labels: {severity: critical}
        annotations:
          summary: "Most agent requests fail signature or clock checks"
          description: "A proxy changes requests, or the server clock is off."

      - alert: NetPulseUnknownNodes
        expr: sum(rate(netpulse_agent_requests_rejected_total{code="unknown_node"}[10m])) > 0.1
        for: 10m
        labels: {severity: critical}
        annotations:
          summary: "Agents present identities the controller does not know"

      - alert: NetPulseServerErrors
        expr: sum(rate(netpulse_http_requests_total{code=~"5.."}[5m])) / sum(rate(netpulse_http_requests_total[5m])) > 0.05
        for: 5m
        labels: {severity: warning}
        annotations:
          summary: "More than 5 percent of the HTTP requests fail with a server error"
```

The `route` label of the HTTP metrics holds the route pattern. Check on your installation
which form it has before relying on the `route=~"/agent/.*"` matcher.

Alerts that need other sources:

| Alert | Source | Suggested threshold |
|---|---|---|
| Not ready | an external check of `/readyz` through the internal network | 2 failures in a row |
| Public site unreachable | an external uptime check from another network | 2 failures in a row |
| Agent endpoint unreachable from outside | an external check of `https://<agent host>/agent/v1/controller-keys` that expects a JSON error from the server, not a proxy error | 2 failures in a row |
| Certificate expiry | the proxy or a certificate exporter | 14 days |
| Disk | node exporter, per volume | 80 percent, and 90 percent critical |
| Backup too old | age of the newest directory without `.partial` in the backup directory | 2 hours for PostgreSQL, 26 hours for the full backup |
| Server clock | node exporter | offset above 1 second. Agents are rejected at 90 seconds |
| Scheduler not running | the scheduler's own metric, or `GET /api/admin/v1/scheduler` | no successful run for 3 intervals |
| Emergency stop active | `GET /api/admin/v1/scheduler` | active for more than 1 hour |
| GeoIP database age | file age | 45 days |

Send critical alerts to a channel a person reads at night. NetPulse's own notification system
is for incidents on the Internet and for platform events. It runs inside the server it would
have to report on, so do not use it as the only path for "the server is down".

## Logs

All services write JSON lines to standard output. Collection, search and retention are the job
of the deployment (Docker logging driver, Coolify, a log shipper).

Server log lines carry at least `time`, `level` and `msg`. Request lines have `method`, `path`,
`route`, `status`, `duration_ms` and `bytes`. Requests to the probes and to `/metrics` are
logged at debug level.

| Look for | Meaning |
|---|---|
| `migrations applied` | the start reached the point after schema upgrades. Lists the files that were applied |
| `first administrator created` | the bootstrap account was made. The line contains the one-time password |
| level `error` at start, naming a `NETPULSE_*` variable | wrong or missing configuration. The server exits |
| `server stopped with an error` | the process ended abnormally |

Logs contain client addresses. That is personal data with its own retention
(`../privacy.md`). Logs must never contain tokens, passwords or keys. The one exception is the
bootstrap password, which is useless after the first sign-in.

The level is set with `NETPULSE_LOG_LEVEL`. `debug` is verbose on the agent API. Use it for a
short time only.

## Tracing

Tracing is off unless `OTEL_EXPORTER_OTLP_ENDPOINT` is set. With it, the server exports traces
over OTLP/HTTP to that endpoint, for example an OpenTelemetry Collector at
`http://otel-collector:4318`.

- The exporter reads the standard OpenTelemetry variables, for example
  `OTEL_EXPORTER_OTLP_HEADERS` for authentication toward the collector.
- Spans carry the resource attributes `service.name` and `service.version`.
- Context is propagated in the W3C Trace Context format (`traceparent`).
- Sampling is not configured by NetPulse. The default of the SDK applies. At high volume,
  sample in the collector, because the agent API produces one trace per heartbeat and upload.

Which operations carry spans is decided in each package. The useful question a trace answers
here is where an upload spends its time: signature check, validation, publish to the bus.

Agents do not send traces and take no trace context from the controller.

## Telling a platform failure from an Internet outage

An observatory that goes blind must not report that the world went dark. This is a design rule
(`../architecture/overview.md`, honesty rules): a platform problem is reported as a platform
problem and suppresses conclusions about the Internet.

### The signals

| Signal | Where it comes from | What it means |
|---|---|---|
| Ingest lag or backlog | ingest worker metrics, pipeline state | results exist but are not in ClickHouse yet. Recent data is incomplete |
| No results at all | results accepted at the API fall to zero for all nodes | agents cannot deliver, or have no plans |
| Scheduler stopped or emergency stop | scheduler state | nothing new is assigned. Plans run out within 6 hours |
| Mass offline | the node monitor: more than 30 percent of the previously online nodes went offline within one minute, and at least 5 did (`NETPULSE_NODE_MASS_OFFLINE_SHARE`, `NETPULSE_NODE_MASS_OFFLINE_MINIMUM`) | far more likely the controller, its proxy, its DNS or its certificate than a simultaneous failure of many networks. Published as an event on the bus and written to the audit log as `platform.mass_offline`, its end as `platform.mass_offline.resolved` |
| Store not reachable | readiness checks | the platform cannot read or write |
| Nodes report `local_network` | the error class of a result | the node itself has no connectivity. Its failures say nothing about the target |

### The reasoning

A failure on the Internet has a shape: one target, one provider, one network or one region
fails, as seen from several independent networks, while the same nodes still reach other
targets and still deliver heartbeats.

A failure of the platform has another shape: everything changes at once, for all targets, or
the data stops arriving while nothing says that measurements failed.

The rules that follow from this:

1. Missing data is never a failure of the target. A series without recent results is
   `unknown` or `insufficient_data`, not `outage`.
2. A node that stops reporting is a node event, not evidence about its targets.
3. An incident needs failing measurements from distinct networks. Nodes going silent cannot
   create one.
4. While a platform incident is open, the correlator creates no other incident and changes no
   other incident automatically (`../architecture/incidents.md`).
5. The public site shows the platform state and the age of its data, so that a reader can see
   when the picture is stale.

### What the platform cannot know

- **A failure around the controller.** If the network that hosts the controller fails, the
  platform sees a mass offline and reports a platform problem. That is correct from where it
  stands, and it cannot tell whether a wider outage is also happening. Run the external checks
  listed above from a different network to know which it is.
- **A failure of a region where all nodes of that region sit behind one provider.** That is a
  single perspective, and the platform will not confirm an incident from it. It shows as node
  dropout.
- **Its own measurement bugs.** A faulty module version reports failures that look like an
  outage of whatever it measures. Staged rollouts, and comparing nodes by agent version when an
  anomaly appears, are the defence.

### What an operator does when the platform alarm fires

1. Check `/readyz` and the alerts above. Fix what is red.
2. Check the agent endpoint from outside: DNS, certificate, proxy.
3. If nodes return after the fix, nothing else is needed. Agents deliver what they buffered,
   and the gap fills in for the time their buffers covered.
4. If the cause was on the platform side and an incident was created wrongly before the alarm,
   mark it as a false positive with a note. The record keeps both.
5. If the platform was blind for a time, say so on the status page. A gap that is explained is
   better than a clean chart.
