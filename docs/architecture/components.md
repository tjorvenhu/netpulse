# Components

This document maps the 15 product components to code, server roles, data and interfaces. It is the
detail view of `overview.md`. Where the two differ, `overview.md` and the contracts win.

The package names below are those of `backend/internal`. The wiring of packages to roles is in
`backend/cmd/netpulse-server` (`modules.go`, `api.go`). Where this document and the code differ,
the code is right.

## Processes and roles

| Process | Binary or app | Started as |
|---|---|---|
| Server | `netpulse-server` (`backend/`) | one process with all roles, or several processes with a subset each |
| Agent | `netpulse-agent` (`agent/`) | one per node, on the operator's host |
| Website | `apps/web` (Next.js) | one container, proxies `/api/*` to the server |
| Operations center | `apps/admin` (Next.js) | one container, proxies `/api/*` to the server |
| PostgreSQL | external | control plane |
| ClickHouse | external | measurements |
| NATS JetStream | external | buffer and event bus |

`NETPULSE_ROLES` selects what a server process does. Empty or `all` selects every role except
`throughput`, which runs only when named (`all,throughput`).

| Role | Runs | May run more than once |
|---|---|---|
| `api` | agent API, public API, admin API, SSE | yes, behind a load balancer |
| `ingest` | consumer of `NP_RESULTS`, enrichment, ClickHouse writer | yes, the consumer is a work queue |
| `scheduler` | assignment planning, plan version bumps, job leases, target revalidation (`registry`, every 6 hours), coverage, PostgreSQL cleanup (`cleanup`) | yes, runs and cleanup passes are serialized by advisory locks (see `scalability.md`, bottleneck 10) |
| `intelligence` | baselines, anomaly detection, incident correlation, trust scoring | yes, every pass is single-flight through an advisory lock |
| `routing` | RIS Live client, routing event detection | no: a second process stores every event twice |
| `discovery` | source connectors, status page polling | yes, every connector run is single-flight through an advisory lock |
| `notify` | notification rules and delivery | yes, poller and workers are single-flight through advisory locks |
| `throughput` | far end of throughput measurements: `/throughput/v1/hello`, `download`, `upload` (`internal/throughput`, `throughput.md`) | yes, but the rate limits and daily volumes are counted per process |

Roles never call each other in process across a role boundary. They meet in PostgreSQL, in
ClickHouse and on NATS. That rule is what allows the split into processes later
(ADR 0001).

## Component overview

```mermaid
flowchart LR
  subgraph nodes["Operator hosts"]
    AG["netpulse-agent"]
  end
  subgraph server["netpulse-server"]
    AAPI["agentapi (role api)"]
    PAPI["publicapi (role api)"]
    OAPI["adminapi (role api)"]
    ING["ingest worker (role ingest)"]
    SCH["scheduler (role scheduler)"]
    INT["intelligence and incidents (role intelligence)"]
    RT["routing (role routing)"]
    DISC["discovery (role discovery)"]
    NOT["notifications (role notify)"]
    COM["community (role api)"]
  end
  PG[("PostgreSQL")]
  CH[("ClickHouse")]
  NATS[("NATS JetStream")]
  WEB["apps/web"]
  ADM["apps/admin"]
  RIS["RIPE RIS Live"]
  SRC["External registries"]

  AG -->|"HTTPS, signed JSON"| AAPI
  AAPI -->|"np.results.node_id"| NATS
  NATS --> ING
  ING --> CH
  AAPI --> PG
  SCH --> PG
  INT --> CH
  INT --> PG
  INT -->|"np.events"| NATS
  RT --> CH
  RIS --> RT
  SRC --> DISC
  DISC --> PG
  NATS --> NOT
  NOT --> PG
  COM --> PG
  COM --> CH
  PAPI --> CH
  PAPI --> PG
  OAPI --> PG
  OAPI --> CH
  NATS -->|"live events"| PAPI
  WEB -->|"/api/v1"| PAPI
  ADM -->|"/api/admin/v1"| OAPI
```

## The 15 components

For each component: where the code lives, which role runs it, which data it owns (it is the only
writer), and how it talks to the others.

### 1. Public Internet Observatory

| | |
|---|---|
| Code | `apps/web`, `packages/globe`, `packages/ui`, `packages/api-client` |
| Role | none of its own. It is a client of the `api` role |
| Owns | no data |
| Reads | `/api/v1/*` and the SSE stream `/api/v1/stream` |

The website shows the state of the observed Internet: overview, globe, incidents, countries,
networks, DNS, cloud, services, routing, coverage, Explore and replay. The Next.js app proxies
`/api/*` to the server, so session cookies are first-party. All data comes through
`packages/api-client`. A `null` in a response is shown as "no data", never as zero.

### 2. Global Controller

| | |
|---|---|
| Code | `backend/internal/agentapi`, `backend/internal/nodes`, `backend/internal/geoip` |
| Role | `api` |
| Owns (PostgreSQL) | `nodes`, `node_identities`, `node_key_rotations`, `node_name_sequences`, `node_name_history`, `node_locations`, `node_networks`, `node_events`, `node_claims`, `enrollment_tokens`, `controller_keys` |
| Owns (ClickHouse) | `node_metrics` |
| HTTP | `/agent/v1/enroll`, `/heartbeat`, `/plan`, `/results`, `/controller-keys`, `/release`, `/deregister`, `/rotate-key` |
| NATS | publishes `np.results.<node_id>` and `np.events.node.<kind>` |

The controller authenticates agents, keeps the node state machine, names nodes, derives location
and network from the source address, builds and signs plans from `measurement_assignments`, and
accepts result batches. It does not decide what is measured. That is the scheduler.

### 3. Distributed Measurement Agents

| | |
|---|---|
| Code | `agent/` with `agent/internal/measure` (module contract), `agent/internal/modules` (ping, dns, http, tcp, tls, traceroute, ntp, quic), `agent/internal/netguard` (address policy). The protocol names a `throughput` type, but no module implements it (ADR 0010) |
| Role | not part of the server |
| Owns (local files) | Ed25519 key pair, pinned controller keys, the current signed plan, the result buffer, traffic counters |
| Interface | `protocol/` over HTTPS, always initiated by the agent |

The agent is one static binary without cgo and without external tools. It runs fixed measurement
modules with typed parameters. It enforces the address policy, the port lists, the operator's local
limits and the plan limits by itself.

### 4. Adaptive Measurement Scheduler

| | |
|---|---|
| Code | `backend/internal/scheduler` |
| Role | `scheduler` |
| Owns | `measurement_plans`, `measurement_assignments`, `scheduler_runs`, `measurement_campaigns`, `measurement_jobs`, `node_groups`, `node_group_members`, `node_policies` |
| Writes elsewhere | `nodes.plan_version`, `nodes.plan_generated_at` |
| Reads | `nodes`, `targets`, `target_blocklist`, coverage data |
| HTTP (admin) | `/plans`, `/plans/simulate`, `/scheduler`, `/scheduler/run`, `/scheduler/emergency-stop`, `/scheduler/resume`, `/assignments`, `/jobs`, `/campaigns`, `/node-groups`, `/policies` |

The scheduler decides which node measures which target, in which bucket (`regional`,
`global_reference`, `supra_regional`, `diagnostic`, `node_to_node`) and why. Every assignment
stores its reasons. Details: `scheduler.md`.

### 5. Target Discovery Engine

| | |
|---|---|
| Code | `backend/internal/discovery` |
| Role | `discovery` |
| Owns | `external_sources`, `source_sync_runs`, `external_status_events` |
| Writes elsewhere | new rows in `infrastructure_entities`, `autonomous_systems`, `providers`, and `targets` with `status = 'pending_review'` |
| HTTP (admin) | `/discovery/sources`, `/discovery/sources/{id}` (PATCH, on or off), `/discovery/sources/{id}/sync`, `/discovery/runs`, `/external-status` |

Connectors read public registries and propose entities and targets. A discovered target is never
measured before a reviewer approved it, except for sources whose rows carry a documented approval
basis. Details: `../data-sources.md` and `../targets.md`.

### 6. Data Ingestion Pipeline

| | |
|---|---|
| Code | `backend/internal/agentapi` (accept), `backend/internal/bus` (streams), `backend/internal/ingest` (worker) |
| Roles | `api` accepts, `ingest` writes |
| Owns (ClickHouse) | `measurements`, `traceroutes`, and through materialized views `agg_1m`, `agg_5m`, `agg_1h`, `agg_1d`, `agg_node_1h`, `agg_global_1m`, `agg_node_target_1m`, `agg_perspective_1m` |
| Owns (NATS) | streams `NP_RESULTS` and `NP_DLQ` |
| Reads | `nodes`, `targets`, `measurement_assignments` for validation and enrichment |

The accept side verifies the request signature, the schema, the assignment, the timestamps and the
size. Then it publishes to JetStream and acknowledges the batch. The worker enriches each result
(node country, ASN, trust, target category), scores data quality, and inserts in batches. Details:
`data-quality.md`.

### 7. Network Intelligence Engine

| | |
|---|---|
| Code | `backend/internal/intelligence` (baselines and detectors), `backend/internal/trust` (trust engine) |
| Role | `intelligence` |
| Owns (PostgreSQL) | detectors: `anomalies`, `intelligence_baselines`, `intelligence_loop_state`. Trust engine: `node_trust_scores`, `node_trust_state`, the columns `nodes.trust_level`, `nodes.trust_score`, and the value `suspicious` of `nodes.health` |
| Reads (detectors) | ClickHouse `agg_1m`, `agg_perspective_1m`, `agg_global_1m`, `traceroutes`, `routing_notable`, and `agg_1h`, `agg_5m` for the baselines. PostgreSQL `external_status_events`, `nodes`, `targets`, `providers`, `autonomous_systems`, `routing_watchlist`, `incidents`, `anomalies`, `system_settings` (`intelligence.*`) |
| Reads (trust engine) | ClickHouse `measurements` (raw rows, 7 days), `node_metrics`. PostgreSQL `nodes`, `node_networks`, `targets`, `measurement_assignments` (bucket `global_reference`), `agent_releases`, `audit_logs` (operator decisions), `incidents` (open `measurement_infrastructure`), `system_settings` (`trust.*`) |
| Writes elsewhere | trust engine: `nodes.status = 'quarantined'` and `nodes.plan_version` on a level change, `node_events`, `audit_logs` |
| NATS | publishes `np.events.anomaly`; the trust engine publishes level changes on `np.events.node.status` |

The detectors compute baselines per series and detect deviations with robust statistics
(`intelligence.md`). The trust engine scores every node and changes trust levels
(`../trust.md`); it runs as its own loop in the same role, single-flight through an advisory
lock like the detectors. The coverage of the network (`../coverage-score.md`) is computed by
`backend/internal/coverage` in the `scheduler` role, which owns ClickHouse `coverage_snapshots`.

### 8. Incident Correlation Engine

| | |
|---|---|
| Code | `backend/internal/incidents` (correlator, lifecycle, diagnostics) |
| Role | `intelligence` |
| Owns (PostgreSQL) | `incidents`, `incident_events`, `incident_evidence`, `incident_entities`, the sequence `incident_public_seq` |
| Owns (ClickHouse) | `incident_snapshots` |
| NATS | publishes `np.events.incident.<kind>` |
| HTTP | public `/incidents`, `/incidents/{id}`, `/incidents.rss`. Admin `/incidents`, `/anomalies`, `/correlation` |

The correlator groups anomalies into incidents. An incident needs independent perspectives:
distinct ASNs, not just distinct nodes. Observations, hypotheses and confirmed causes are stored
apart. A platform problem suppresses conclusions about the Internet. Details: `incidents.md`.

### 9. Global Routing Observatory

| | |
|---|---|
| Code | `backend/internal/routing` |
| Role | `routing` |
| Owns (ClickHouse) | `routing_events`, `routing_stats_1m`, `routing_notable` |
| Owns (PostgreSQL) | `routing_watchlist` |
| External | RIPE RIS Live over WebSocket, RIPEstat for ASN and prefix data |
| NATS | publishes `np.events.routing` |
| HTTP | public `/routing/events`, `/routing/stats`. Admin `/routing/events`, `/routing/watchlist` |

It follows BGP updates, keeps raw events for a short time, and keeps notable events (origin
changes, suspected leaks, mass withdrawals, RPKI-invalid announcements of watched prefixes) long
term. Routing findings are suspicions until confirmed. Details: `routing.md`.

### 10. Community Platform

| | |
|---|---|
| Code | `backend/internal/community`, contributor pages in `apps/web`, community pages in `apps/admin` |
| Role | `api`, for the HTTP routes and for the periodic recompute (`community.Run`), which is single-flight across processes through an advisory lock |
| Owns (PostgreSQL) | `contributor_profiles`, `reserved_handles`, `contributor_scores`, `contributor_stats_daily`, `node_contributions`, `contributor_achievements`, `coverage_needs`, `coverage_pledges`, `community_events`, `abuse_reports` |
| Reads | `nodes` (owner, status, trust, location, ASN, network type, registration time), `node_trust_scores`, ClickHouse `agg_node_1h` (measurements, success, traffic per node) and `node_metrics` (uptime) |
| Writes elsewhere | through the node service only: claim, pause, visibility, location correction, retire |
| HTTP | public `/community/*`, signed in `/me/contributor/*`, admin `/community/*` (see `../api/contract-community.md`) |

The community package turns node ownership into a voluntary contributor system: a private
dashboard, an optional public profile under a pseudonymous handle, a contribution score, awards,
rankings for those who opt in, and a list of coverage gaps with pledges.

How it reads nodes and rollups: every `community.recompute_interval_sec` (default 900) it loads
all nodes with an owner, reads 30 days of `agg_node_1h` per node (`countMerge(total)`,
`countIfMerge(ok)`, `sumMerge(bytes)`) and the heartbeat history from `node_metrics`, and writes
`node_contributions`. Nodes that share an ASN and a city, or a /24, get the same
`perspective_key` and count as one perspective. Scores, ranks, awards and coverage needs are
derived from that. The package never writes to `nodes` directly and never reads raw
`measurements`. The score does not use request volume as an input (ADR 0014).

### 11. Public API

| | |
|---|---|
| Code | `backend/internal/publicapi`, `backend/internal/auth`, `backend/internal/httpx` |
| Role | `api` |
| Owns | `users`, `sessions`, `user_tokens`, `api_keys`, `operator_tokens` (read-only MCP access, served by `backend/internal/adminapi/mcp`), `webauthn_credentials` and `webauthn_challenges` (passkeys, `passkeys.go`). Organizations (`organizations`, `organization_members`, `organization_invitations`) are managed by `backend/internal/publicapi/account` and `backend/internal/adminapi/manage`, with the shared rules in `backend/internal/organizations` |
| HTTP | `/api/v1/*`, OpenAPI at `/api/v1/openapi.json` |

Anonymous read access to aggregated data, optional API keys with their own rate limit, session
routes under `/me`. Public responses never contain node addresses, hostnames, exact coordinates,
owners or internal node names. Details: `../api/contract.md` and `../api/privacy-aggregation.md`.

### 12. Internal Operations Center

| | |
|---|---|
| Code | `apps/admin`, `backend/internal/adminapi` |
| Role | `api` |
| Owns | `audit_logs`, `system_settings`, `saved_views` |
| HTTP | `/api/admin/v1/*`, SSE `/api/admin/v1/stream` |

The admin API is the only way to change platform state by hand: node actions, target review,
plans, emergency stop, releases, retention, users. The operations center covers most of it.
Retention has no page there and is changed through `PATCH /api/admin/v1/storage/retention`
(`data-retention.md`). Every mutation writes an audit log entry. Administrators and super administrators need a verified second factor.

### 13. Notification Engine

| | |
|---|---|
| Code | `backend/internal/notify`, address guard for outgoing requests in `backend/internal/notify/safedial` |
| Role | `notify` |
| Owns | `notification_channels`, `notification_rules`, `notification_deliveries` |
| Events | a poller reads `incidents`, `incident_events`, `node_events` and other tables behind a cursor in `system_settings` (`notify/poll.go`). Messages on `np.events.incident.>`, `np.events.node.>` and `np.events.routing` only make it look sooner |
| External | SMTP, webhooks, Discord, Slack, Matrix |

Rules filter events. Deliveries are deduplicated by `(channel_id, dedup_key)`, retried with
backoff, and can be collected into digests. Webhook targets are validated against the same kind
of address policy the agent uses (see `../security/threat-model.md`). Details: `notifications.md`.

### 14. Historical Internet Archive

| | |
|---|---|
| Code | no package of its own. ClickHouse expires rows by TTL, changed through `PATCH /api/admin/v1/storage/retention` (`backend/internal/adminapi/intel/storage.go`). PostgreSQL rows are deleted by `backend/internal/cleanup`. Queries in `publicapi` |
| Role | `scheduler` for the PostgreSQL cleanup, `api` for queries and TTL changes |
| Data | `agg_1h` (2 years), `agg_1d` (unlimited), `routing_notable`, `coverage_snapshots`, `incident_snapshots`, and the incident tables in PostgreSQL |
| HTTP | `/api/v1/replay?at=`, `/api/v1/measurements` (Explore), `/api/v1/timeseries/{metric}` with long ranges |

The archive is a property of the data model, not a service: rollups with long TTLs plus snapshot
tables. Retention: `data-retention.md`.

### 15. Global Network Infrastructure Registry

| | |
|---|---|
| Code | `backend/internal/registry` |
| Role | `api` |
| Owns | `providers`, `autonomous_systems`, `infrastructure_entities`, `targets`, `target_reviews`, `target_blocklist` |
| HTTP (admin) | `/targets`, `/targets/pending`, `/targets/{id}/review`, `/targets/{id}/validate`, `/targets/merge`, `/providers`, `/entities`, `/blocklist` |
| HTTP (public) | `/dns`, `/cloud`, `/services`, `/targets/{slug}`, `/ixps`, `/networks`, `/anchors` |

The registry separates what exists (entities) from what may be measured (targets). A target needs
a documented origin and an approval basis.

## Interfaces between components

### Database tables as interfaces

| Writer | Table or column | Readers |
|---|---|---|
| scheduler | `measurement_assignments`, `nodes.plan_version` | controller (builds the plan), ingest (validates `task_id`), operations center |
| registry | `targets`, `target_blocklist` | scheduler, controller (blocklist in every plan), ingest (enrichment) |
| controller | `nodes` (state, location, network) | scheduler, ingest, intelligence, community, APIs |
| admin API, intelligence | `nodes.pending_commands` | controller (delivers in the heartbeat response) |
| intelligence | `nodes.trust_level`, `nodes.trust_score` | scheduler (node selection), ingest (`node_trust`, `quality`), community |
| ingest | `measurements` and rollups | intelligence, APIs, community |
| intelligence | `anomalies`, `incidents` | APIs, notifications |

### NATS

Stream names and subjects are constants in `backend/internal/bus`. A prefix
(`NETPULSE_NATS_PREFIX`, empty by default) can be put in front of all of them so that several
installations share one NATS server. The streams are created by `bus.EnsureStreams`.

| Stream | Subjects | Kind | Retention | Publisher | Consumer |
|---|---|---|---|---|---|
| `NP_RESULTS` | `np.results.<node_id>` | work queue, one message per result, message ID is the result ID | 72 h, `NETPULSE_RESULTS_STREAM_MAX_MB` (default 2048), new messages are refused when full. Duplicate window `NETPULSE_INGEST_DEDUP_WINDOW` (10 minutes) | agent API | durable consumer `ingest` |
| `NP_EVENTS` | `np.events.node.<kind>`, `np.events.incident.<kind>`, `np.events.anomaly`, `np.events.routing`, `np.events.measurement` (sampled live results), `np.events.rollout.<kind>` | fan-out | 24 h, 256 MiB | controller, intelligence, routing, ingest, releases | scheduler (node changes trigger a run), `notify` (as a hint, see component 13). The SSE streams of the `api` role do not subscribe: they poll PostgreSQL and ClickHouse every few seconds while a client is connected (`backend/internal/sse`, `AddPoller`), which also works when the roles run in separate processes. `sse.Broker.Attach` would take a bus source, but nothing calls it |
| `NP_DLQ` | `np.dlq.results` | dead letters of the ingest worker | 14 days, 512 MiB | ingest | operators |

`NP_RESULTS` refuses new messages when it is full. The agent API then answers `unavailable` or
sets `backoff_ms`, and the agent keeps the results in its buffer. Nothing is dropped silently on
the server side.

### HTTP surfaces

| Surface | Prefix | Served by | Auth |
|---|---|---|---|
| Agent API | `/agent/v1` | `agentapi` | Ed25519 request signatures, every answer signed with the controller keys |
| Public API | `/api/v1` | `publicapi`, `community` | none, API key, or session for `/me` |
| Admin API | `/api/admin/v1` | `adminapi`, `community` | session with scope `admin`, role, MFA |
| Probes | `/healthz`, `/readyz`, `/metrics` | `observability` | none for the first two, restricted for `/metrics` (see `../operations/monitoring.md`) |
| Agent API, internal listener | `/agent/v1` on `NETPULSE_AGENT_INTERNAL_LISTEN` | `agentapi` (`InternalHandler`) | as the agent API. Only for the built-in node of the compose stack: never published, no other routes, `X-Forwarded-For` ignored, the only place that accepts its token (`../operations/deployment.md`, "Built-in node") |

## Enrollment sequence

```mermaid
sequenceDiagram
  participant O as Operator
  participant A as Agent
  participant C as Controller
  participant G as GeoIP resolver
  participant P as PostgreSQL

  O->>A: install and start
  A->>A: generate Ed25519 key pair, detect capabilities
  A->>C: POST /agent/v1/enroll with public key, timestamp, nonce, proof, optional token
  C->>C: rate limits per address, per prefix, global
  C->>C: verify proof over NP1-ENROLL message and clock skew
  C->>P: look up enrollment token by hash, if given
  C->>G: look up source address
  G-->>C: country, location code, ASN, network type
  C->>P: allocate running number in node_name_sequences
  C->>P: insert nodes, node_identities, node_name_history, node_claims, node_events
  C-->>A: node id, name, public id, status, claim code, controller keys, heartbeat interval, answer signed
  A->>A: verify the answer with a key it announces, store identity, pin controller keys
  A->>O: print name and claim code
  A->>C: POST /agent/v1/heartbeat, signed
  C-->>A: status, plan version, commands, answer signed
  A->>A: verify the answer with a pinned key
  A->>C: GET /agent/v1/plan, signed
  C-->>A: signed plan
  A->>A: verify plan signature with pinned key, start measuring
  O->>C: POST /api/v1/me/contributor/nodes/claim with the code
```

Notes:

- Enrolling the same public key again is idempotent and returns the existing node.
- Without a token the node is a community node. It starts with `status = 'pending'` and
  `trust_level = 'pending'`. With a token the node takes ownership, tags and approval from the
  token (`enrollment_tokens.auto_approve`, `is_anchor`, `default_tags`).
- Public enrollment without a token is only accepted when `NETPULSE_PUBLIC_ENROLLMENT` is `true`.
- The claim code is returned only while the node has no owner. Only its SHA-256 is stored.
- The controller keys are pinned on first use, unless the operator configured a key out of band.

## Signed answers of the agent API

Every answer under `/agent/v1` carries two headers, errors and refusals included:

| Header | Content |
|---|---|
| `X-NP-Response-Timestamp` | controller time in Unix milliseconds |
| `X-NP-Response-Signature` | `KEY_ID=SIGNATURE,KEY_ID=SIGNATURE`, base64 Ed25519, one per valid controller key, at most four |

The signed message (`protocol.ResponseSigningMessage` in `protocol/response.go`) is

```text
NP1-RESPONSE
STATUS
METHOD
PATH_AND_QUERY
NODE_ID
REQUEST_NONCE
TIMESTAMP_MS
HEX(SHA256(BODY))
```

`NODE_ID` and `REQUEST_NONCE` are the `X-NP-Node` and `X-NP-Nonce` headers of the request (empty
when absent or not 1 to 128 printable characters). The agent sends a fresh nonce with every
request, enrollment included, and checks the answer against its pinned controller keys before it
reads status or body (`agent/internal/client`). One valid signature is enough. An answer that
fails is a transport error: the agent retries with backoff and never acts on its error code.
Before any key is pinned, only an enrollment can succeed, and its answer must be signed by a key
the answer announces. The signatures use the controller keys that sign plans, so they rotate with
them (`GET /agent/v1/controller-keys`). Why these keys and no separate one:
`../security/threat-model.md`, B2-7.

## Node key rotation

```mermaid
sequenceDiagram
  participant A as Agent
  participant C as Controller
  participant P as PostgreSQL

  A->>A: write the new key to identity.next.pem
  A->>C: POST /agent/v1/rotate-key, signed with the old key: new public key, proof by the new key
  C->>C: verify the request signature and the proof over NP1-ROTATE
  C->>P: one transaction: lock the node, check the hourly limit and reuse
  C->>P: insert the new node_identities row, revoke the old one (reason rotated, replaced_by)
  C->>P: insert node_key_rotations, node_events, audit_logs node.key_rotated
  C-->>A: node id, new fingerprint, rotated at, answer signed
  A->>A: move identity.next.pem to identity.pem, delete the old key
```

- The proof is an Ed25519 signature by the new key over `NP1-ROTATE`, the controller host, the
  node ID, both public keys and the timestamp and nonce of the request
  (`protocol.RotateKeyProofMessage`). It binds the new key to this node and this request.
- Refusals: `key_reused` (409) for a key any node ever had, `rate_limited` (429) within an hour of
  the last rotation, `revoked` for a revoked or retired node.
- A replaced key is refused with `key_replaced` (401), not `revoked`. When the answer of a
  rotation is lost, the agent still holds the new key in `identity.next.pem` and asks the
  controller with it, right away or after the first `key_replaced`.
- The node keeps its ID, name, owner and history. The old identity keeps its row.
- Started by `netpulse-agent rotate-key` or, with `NETPULSE_KEY_ROTATE_AFTER`, by the agent itself
  when its key is older than that.

## Measurement data flow

```mermaid
sequenceDiagram
  participant S as Scheduler
  participant P as PostgreSQL
  participant C as Controller
  participant A as Agent
  participant T as Target
  participant N as NATS NP_RESULTS
  participant I as Ingest worker
  participant H as ClickHouse
  participant X as Intelligence

  S->>P: write measurement_assignments with reasons
  S->>P: bump nodes.plan_version
  A->>C: heartbeat with plan version in use
  C-->>A: new plan version
  A->>C: GET plan
  C->>P: read active assignments, limits, blocklist
  C-->>A: plan signed with controller key
  loop every task on its interval with jitter
    A->>A: validate params, port list, limits
    A->>T: measurement through netguard
    T-->>A: response
    A->>A: buffer result
  end
  A->>C: POST results, gzip, signed, idempotent by result id
  C->>C: verify signature, schema, assignment, timestamps, size
  C->>N: publish one message per result
  C-->>A: accepted, duplicates, rejected, optional backoff
  N->>I: deliver batch
  I->>P: read node and target for enrichment
  I->>H: insert batch into measurements
  H->>H: materialized views update the rollups
  X->>H: read rollups per minute
  X->>P: write anomalies and incidents
```

The numbered description of the same flow is in `overview.md`, section "Data flow of one
measurement".

## Incident lifecycle

The states are the values of `incidents.status`. The transitions follow `incidents.md`, which is
authoritative for thresholds.

```mermaid
stateDiagram-v2
  [*] --> suspected: correlator opens incident
  suspected --> investigating: diagnostics requested
  suspected --> confirmed: duration and independence met, or operator
  investigating --> confirmed: duration and independence met, or operator
  suspected --> false_positive: signals gone early
  investigating --> false_positive: signals gone early
  suspected --> monitoring: signals gone later
  investigating --> monitoring: signals gone later
  confirmed --> monitoring: signals gone
  monitoring --> confirmed: signals back
  monitoring --> resolved: normal for the recovery window
  resolved --> confirmed: reopened within the flap window
  resolved --> [*]
  false_positive --> [*]
```

Rules that hold in every state:

- Missing data never moves an incident toward `resolved`.
- Every status change writes an `incident_events` row. Every severity change writes one too.
- While a platform incident (`category = 'measurement_infrastructure'`) is open, no other
  incident is created or changed automatically.
- A reopened incident returns to `confirmed` if it had been confirmed, otherwise to `suspected`.
  The diagram shows the common case.
