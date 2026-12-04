# NetPulse documentation

Index of every document under `docs/`, one line each.

The documents were written by several workstreams in parallel. All of them are merged on branch
`build/v1`, and every relative link in `docs/` resolves. The column "From" names the workstream
that wrote the document, so that corrections go to the right place. What the code contains
today, per roadmap item, is in `implementation-plan.md`, section "State of the build".

Conventions in all documents:

- "planned" names something that is designed and not built, with the phase from `roadmap.md`.
- "proposed" marks a design that the contracts leave open and that the code does not implement.
- Code and contracts are authoritative. Where a document and the code differ, the code is right
  and the document needs a fix.

## Where to start

| You are | Read in this order |
|---|---|
| New to the project | `architecture/overview.md`, `architecture/components.md`, `roadmap.md` |
| Implementing a workstream | `architecture/overview.md`, `implementation-plan.md`, the contract of your area, `adr/` |
| Operating an installation | `operations/deployment.md`, `operations/backup-restore.md`, `operations/secret-key-rotation.md`, `operations/monitoring.md`, `security/security-concept.md` |
| Running a node | `community/contributing-a-node.md`, `privacy.md`, `trust.md` |
| Measured by NetPulse and want it to stop | `security/abuse-and-opt-out.md` |
| Reviewing security | `security/threat-model.md`, `security/security-concept.md`, `trust.md`, `api/privacy-aggregation.md`, `../SECURITY.md` |

## Architecture

| Document | Content | From |
|---|---|---|
| [architecture/overview.md](architecture/overview.md) | Binding summary: components, repository layout, data flow, contracts, configuration variables | foundation |
| [architecture/components.md](architecture/components.md) | Processes and roles, the 15 components with their responsibilities, the interfaces between them, and three sequences: enrollment, measurement data flow, incident lifecycle | documentation |
| [architecture/data-model.md](architecture/data-model.md) | PostgreSQL and ClickHouse schema explained table by table, with relations, keys, and the path of a result from the agent to a rollup | documentation |
| [architecture/data-retention.md](architecture/data-retention.md) | How long each kind of data is kept, where the limit is enforced, and which defaults are proposed | documentation |
| [architecture/scalability.md](architecture/scalability.md) | Three stages of growth, load arithmetic, what changes at each stage, known bottlenecks, load tests with measured results | documentation |
| [testing.md](testing.md) | Kinds of tests, where they are, how to run them: unit and integration, fuzz tests with the crashes they found, end-to-end scenarios, load test | testing |
| [architecture/scheduler.md](architecture/scheduler.md) | How the scheduler assigns targets to nodes and builds plans | registry and scheduler |
| [architecture/geolocation.md](architecture/geolocation.md) | How a node address becomes a location, a network and a name: providers, merge rules, confidence, naming | geolocation and naming |
| [architecture/intelligence.md](architecture/intelligence.md) | How anomalies are detected in the measurement data | intelligence and incidents |
| [architecture/incidents.md](architecture/incidents.md) | Correlation of anomalies into incidents: lifecycle, timeline, evidence, text templates, bounded diagnostics | intelligence and incidents |
| [architecture/routing.md](architecture/routing.md) | Routing observatory: BGP updates from RIPE RIS Live, RPKI validation, watched prefixes, detectors | routing |
| [architecture/notifications.md](architecture/notifications.md) | Channels (email, webhook, Discord, Slack, Matrix), delivery, and the public incident feed | discovery and notifications |
| [architecture/data-quality.md](architecture/data-quality.md) | Acceptance of results, timestamp correction, deduplication, and how the `quality` column is computed | controller core |

## Data and measurement

| Document | Content | From |
|---|---|---|
| [data-sources.md](data-sources.md) | Every external data source examined: what it provides, access, licence terms, and what NetPulse does with it | discovery and notifications |
| [targets.md](targets.md) | What is measured: the target catalog, its categories, and how targets are discovered and approved | registry and scheduler |
| [coverage-score.md](coverage-score.md) | How the coverage score is computed | registry and scheduler |
| [trust.md](trust.md) | Trust levels of nodes, reference measurements, the proposed trust score, level transitions, Sybil indicators, and how trust reaches the data | documentation |

## API

| Document | Content | From |
|---|---|---|
| [api/contract.md](api/contract.md) | HTTP API contract: public routes, admin routes, conventions, roles | foundation |
| [api/contract-community.md](api/contract-community.md) | Community and contributor routes, an extension of `api/contract.md` | community features |
| [api/privacy-aggregation.md](api/privacy-aggregation.md) | What the public API aggregates, how grid cells work, and what is never published | APIs and auth |
| [api/authentication.md](api/authentication.md) | Authentication, roles, and the first administrator | APIs and auth |
| [api/organizations.md](api/organizations.md) | Organizations: roles, invitations, tokens, nodes, moderation | accounts and community |
| [api/data-quality.md](api/data-quality.md) | How the APIs decide what they may claim: states, thresholds, freshness | APIs and auth |

## Security and privacy

| Document | Content | From |
|---|---|---|
| [security/threat-model.md](security/threat-model.md) | Assets, actors, trust boundaries, threats per boundary with mitigations and their state, residual risks, open security work | documentation |
| [security/security-concept.md](security/security-concept.md) | Authentication, roles, cryptography, key rotation, agent hardening, address policy, rate limits, audit log, emergency procedures, disclosure policy | documentation |
| [security/abuse-and-opt-out.md](security/abuse-and-opt-out.md) | For owners of measured systems: how to recognize the traffic, how to opt out, how fast it takes effect. For operators: how to handle reports | documentation |
| [privacy.md](privacy.md) | What is collected about nodes, accounts and visitors, what is public, retention, rights, deletion | documentation |

## Community

| Document | Content | From |
|---|---|---|
| [community/contributing-a-node.md](community/contributing-a-node.md) | Operator guide: what the agent does and does not do, profiles, installation, permissions, limits, claiming, pausing, updating, uninstalling, troubleshooting | documentation |
| [community/contribution-score.md](community/contribution-score.md) | How the contribution score is calculated | community features |
| [community/achievements.md](community/achievements.md) | The achievements and their criteria | community features |
| [community/coverage-needs.md](community/coverage-needs.md) | How coverage needs are determined and how pledges work | community features |

## Design

| Document | Content | From |
|---|---|---|
| [design/concept.md](design/concept.md) | Design language and tokens | foundation |
| [design/components.md](design/components.md) | The components of `packages/ui` | design system and applications |
| [design/globe.md](design/globe.md) | The globe of the public website | globe |

## Operations

| Document | Content | From |
|---|---|---|
| [operations/deployment.md](operations/deployment.md) | Docker Compose, domains, environment variables, reverse proxies (Traefik, HAProxy, Caddy), Coolify, first start, upgrades | documentation |
| [operations/secret-key-rotation.md](operations/secret-key-rotation.md) | What `NETPULSE_SECRET_KEY` protects, the key ring, the `rekey` command, recovery codes and what to replace after a leak | documentation |
| [operations/backup-restore.md](operations/backup-restore.md) | What to back up, the backup and restore scripts, the restore runbook, a restore test, and what a lost secret key means | documentation |
| [operations/monitoring.md](operations/monitoring.md) | Health endpoints, metrics, alert rules, logs, tracing, and how to tell a platform failure from an Internet outage | documentation |

Scripts that belong to these documents: `scripts/backup.sh` and `scripts/restore.sh` in the
repository root. Both are described in `operations/backup-restore.md`.

## Decisions

Architecture decision records. Each has context, decision, alternatives considered, and
consequences.

| Record | Decision |
|---|---|
| [0001](adr/0001-modular-monolith.md) | Modular monolith with roles |
| [0002](adr/0002-agent-authentication-ed25519-signatures.md) | Agent authentication with Ed25519 request signatures |
| [0003](adr/0003-nats-jetstream-event-bus.md) | NATS JetStream as event bus |
| [0004](adr/0004-postgresql-and-clickhouse.md) | PostgreSQL for control data, ClickHouse for measurements |
| [0005](adr/0005-polling-with-signed-plans.md) | HTTPS polling with signed, bounded plans instead of a push channel |
| [0006](adr/0006-json-over-https.md) | JSON over HTTPS instead of gRPC and Protobuf |
| [0007](adr/0007-threejs-custom-globe.md) | A custom globe with Three.js instead of CesiumJS or MapLibre |
| [0008](adr/0008-nextjs-css-modules-design-system.md) | Next.js with CSS Modules and an own design system |
| [0009](adr/0009-geoip-provider-abstraction.md) | GeoIP behind a provider interface, DB-IP Lite as default |
| [0010](adr/0010-fixed-measurement-modules.md) | Fixed measurement modules and no plugin system |
| [0011](adr/0011-public-data-in-grid-cells.md) | Public node data only as aggregates in grid cells |
| [0012](adr/0012-forward-only-migrations.md) | Forward-only SQL migrations with an own migrator |
| [0013](adr/0013-statistical-detection-first.md) | Statistical detection before machine learning, and no language models in incident detection |
| [0014](adr/0014-contribution-score.md) | Contribution score from reliability, quality and rarity, with opt-in rankings |

## Planning

| Document | Content | From |
|---|---|---|
| [roadmap.md](roadmap.md) | Five phases with their items and status, product ideas, and the seams kept open for them | documentation |
| [implementation-plan.md](implementation-plan.md) | Stages, workstreams with scope, owned paths, dependencies, definition of done, and the state of the build per roadmap item | documentation |
