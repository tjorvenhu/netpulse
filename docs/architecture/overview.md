# Architecture overview

This is the binding summary of the architecture. Detail documents sit next to it. Decisions with
alternatives are recorded as ADRs in `docs/adr/`.

## Shape

A modular monolith with separate roles, plus a standalone agent.

```
                         ┌──────────────────────────── netpulse-server (Go) ────────────────────────────┐
 agents ── HTTPS ──────▶ │ agentapi ─▶ ingest ─▶ NATS JetStream ─▶ ingest worker ─▶ ClickHouse           │
 (outbound only)         │    │                         │                                               │
                         │    ▼                         └─▶ intelligence ─▶ incidents ─▶ notifications    │
                         │ nodes, naming, geoip        scheduler ◀─ registry ◀─ discovery connectors     │
                         │ adminapi, publicapi, SSE    routing (RIS Live) ─▶ ClickHouse                  │
                         └──────────────┬──────────────────────────────┬───────────────────────────────┘
                                        │ PostgreSQL (control plane)   │ ClickHouse (measurements)
 apps/web (Next.js)  ── /api/v1 ────────┘
 apps/admin (Next.js) ─ /api/admin/v1 ──┘
```

- One binary, `netpulse-server`, with roles selected by `NETPULSE_ROLES`
  (`api,scheduler,ingest,intelligence,routing,discovery,notify`, default all). On one server
  everything runs in one process. To scale out, run more processes with a subset of roles. Roles
  talk to each other only through PostgreSQL, ClickHouse and NATS, never through in-process calls
  that cross a role boundary.
- One agent binary, `netpulse-agent`, static, no cgo, no external tools.
- Two Next.js apps: `apps/web` (public observatory and contributor area) and `apps/admin`
  (operations center). Both proxy `/api/*` to the server, so cookies are first-party.

## Decisions

| Topic | Decision | Why |
|---|---|---|
| Agent transport | HTTPS + JSON, agent-initiated polling (heartbeat every 30 to 60 s) | Works behind NAT, CGNAT and any reverse proxy. No inbound port. |
| Agent identity | Ed25519 key pair generated on the node. Every request is signed (timestamp, nonce, body hash). No shared secret. | A leaked database or a second node cannot impersonate a node. Works through TLS-terminating proxies, unlike mTLS (ADR 0002). |
| Plan authenticity | Plans are signed by a controller Ed25519 key that the agent pins at enrollment | A proxy or cache cannot inject jobs. |
| Plans, not pushes | The agent gets a bounded local plan (max 6 h validity) and runs it alone | A controller outage does not stop measurements, and a lost controller cannot be used forever. |
| No remote execution | Fixed measurement modules, closed command vocabulary, strict params | The network must not be usable as a botnet. The agent enforces address policy and port lists itself (`agent/internal/netguard`). |
| Event bus | NATS JetStream | Durable buffer between ingest API and ClickHouse writer, fan-out to intelligence, backpressure, later horizontal scaling. One small binary (ADR 0003). |
| Control data | PostgreSQL | Transactions for naming, enrollment, scheduling. |
| Measurement data | ClickHouse, one wide `measurements` table plus rollups by materialized views | Query patterns are "aggregate by target, type, country, ASN over time". Rollups 1 m, 5 m, 1 h, 1 d with TTLs. |
| HTTP stack | Go standard library router, hand-written OpenAPI | Few dependencies, long-lived. |
| Frontend | Next.js App Router, TypeScript strict, CSS Modules with design tokens, no utility CSS framework | Own design system (`packages/ui`). |
| Globe | Three.js with own shaders (`packages/globe`), 2D canvas fallback | Full control over look and performance. NASA Blue Marble imagery and Natural Earth borders, both public domain. |
| GeoIP | Provider interface. Default: DB-IP Lite (CC BY 4.0, no account). Optional: MaxMind GeoLite2, IPinfo. RIPEstat for ASN and prefix. | No dependency on one paid vendor. |
| Deployment | Docker Compose, Coolify with Dockerfiles, any reverse proxy. No Kubernetes. | Single server first. |

## Identifiers and naming

- Node: immutable `id` (UUIDv7), automatic `name` (`CC-LOC-TYPE-NNN`), optional `display_name`,
  anonymized `public_id`. The identity is the key pair, not the IP address. An IP change never
  creates a node. A relocation renames the node in a controlled way and keeps `id`; old names go
  to `node_name_history`.
- The running number comes from `node_name_sequences` with one atomic upsert per name, so
  concurrent registrations cannot collide.

## Data flow of one measurement

1. Scheduler writes `measurement_assignments` with reasons and bumps `nodes.plan_version`.
2. Agent sees the new version in the heartbeat response, fetches and verifies the signed plan.
3. Agent runs tasks on its own clock with jitter, within local and plan limits, through `netguard`.
4. Agent uploads batches (gzip, idempotent by result ID). The API verifies the signature, checks
   schema, assignment, timestamps and size, then publishes to JetStream and acknowledges.
5. Ingest worker enriches (node country, ASN, trust, target category), scores data quality,
   deduplicates and inserts in batches into ClickHouse.
6. Materialized views maintain the rollups. Intelligence reads rollups per minute, compares with
   baselines, writes anomalies. The correlator turns anomalies into incidents.
7. APIs read rollups. SSE pushes changes to browsers.

## Timestamps

| Name | Meaning | Clock |
|---|---|---|
| `scheduled_at` | when the run was due | agent |
| `started_at` | when the measurement started | agent, corrected by the node's known clock offset |
| `received_at` | when the API accepted the batch | controller |
| `processed_at` | when the row was written | controller |

Results older than 24 h or more than 2 minutes in the future (after offset correction) are rejected.
Everything is stored in UTC.

## Honesty rules (apply to every component)

- Missing data is never a success. States are `operational`, `degraded`, `outage`, `unknown`,
  `insufficient_data`.
- No invented numbers. Demo data only with `NETPULSE_DEMO_MODE=true`, and then labeled everywhere.
- An incident needs independent perspectives: distinct ASNs, not just distinct nodes.
- A platform problem (ingest lag, scheduler down, most nodes offline at once) is reported as a
  platform problem and suppresses Internet conclusions.
- Observations, hypotheses and confirmed causes are stored and shown separately.

## Configuration

All configuration comes from environment variables with the prefix `NETPULSE_`
(see `.env.example`). Brand name, domains, container image names and repository URL are settings,
not constants. The install commands shown on the website are generated from them.

Key variables: `NETPULSE_BRAND_NAME`, `NETPULSE_PUBLIC_URL`, `NETPULSE_ADMIN_URL`,
`NETPULSE_API_URL`, `NETPULSE_AGENT_URL`, `NETPULSE_LISTEN` (default `:8080`),
`NETPULSE_DATABASE_URL`, `NETPULSE_CLICKHOUSE_URL`, `NETPULSE_NATS_URL`, `NETPULSE_SECRET_KEY`
(32 bytes, base64; encrypts stored secrets and signs sessions), `NETPULSE_ROLES`,
`NETPULSE_TRUSTED_PROXIES` (CIDRs whose `X-Forwarded-For` is believed), `NETPULSE_PUBLIC_ENROLLMENT`
(`true`/`false`), `NETPULSE_DEMO_MODE`, `NETPULSE_AGENT_IMAGE`, `NETPULSE_REPOSITORY_URL`.

The built-in node of the compose stack adds `NETPULSE_AGENT_INTERNAL_LISTEN` (a second listener
for the agent API inside the stack, never published), `NETPULSE_AGENT_INTERNAL_PUBLIC_IP` and
`NETPULSE_LOCAL_NODE_TOKEN` (`../operations/deployment.md`, "Built-in node").

## Repository layout

```
protocol/        Go module: agent wire contract (shared by agent and backend)
agent/           Go module: netpulse-agent
backend/         Go module: netpulse-server, migrations, OpenAPI
apps/web/        public website
apps/admin/      operations center
packages/ui/     design system (tokens, primitives, charts, table)
packages/globe/  3D globe and 2D fallback
packages/api-client/  typed client and contract types
infrastructure/  Dockerfiles, compose files, deployment, monitoring
scripts/         install script template, backup, restore, load tests
tests/e2e/       full-stack end-to-end test
docs/            architecture, ADRs, security, privacy, operations
```
