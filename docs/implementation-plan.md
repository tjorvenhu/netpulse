# Implementation plan

The work breakdown as it is executed: contracts first, then parallel workstreams against those
contracts, then integration, then the features that need the integrated system, then tests and
hardening.

This document describes the plan and the boundaries. It does not track progress. Each
workstream reports what is finished, what is tested and what is open in its own closing report,
and the project lead updates `roadmap.md`.

Paths named under "owned paths" are those observed in the workstream branches when this was
written, or the paths the overview assigns. Where a path was not there yet, it is marked
"expected".

## Order of work

```mermaid
flowchart TD
  F[Stage 0: foundation contracts] --> P[Stage 1: parallel workstreams]
  P --> I[Stage 2: integration]
  I --> C[Stage 3: community features]
  I --> E[Stage 3: explore and replay]
  C --> T[Stage 4: end-to-end tests]
  E --> T
  T --> Q[Stage 5: design QA and hardening]
```

Why this order: twelve workstreams can only run at the same time if none of them has to wait
for another's code. They wait for nothing but the contracts. Everything that needs two
workstreams to meet is moved to integration.

## Rules for every workstream

From the project rules (`CLAUDE.md` in the repository root), in short:

1. Read `architecture/overview.md` first. It is binding.
2. Contracts are extended only by adding. Existing migration files are never edited. A
   workstream that extends a contract says so in its report.
3. Stay inside the owned paths. Work in an own worktree and branch. Do not push.
4. Go: standard library first, dependencies through a `Deps` structure, an injectable clock,
   `context.Context` first, errors wrapped. `gofmt`, `go vet` and `go test ./...` clean before
   closing.
5. Integration tests create their own throwaway database and bus prefix and remove them. They
   never use the shared database `netpulse`. Without a reachable database they skip.
6. Tests run without Internet access. Tests against real targets need
   `NETPULSE_TEST_INTERNET=1`.
7. No secrets in the repository. No invented numbers. Missing data is shown as missing.
8. Frontend: pnpm, components from `packages/ui`, every visible string through the dictionary
   in English and German, states never by colour alone.

### Common definition of done

A workstream is done when all of this holds, in addition to its own list:

- its tests pass on a clean checkout with the shared development stores running,
- every `NETPULSE_*` variable and every runtime setting it reads is documented where operators
  look (`.env.example` or the settings page),
- every metric it exports appears in `operations/monitoring.md` by category,
- its closing report names contract extensions, open points and what was not tested.

### Migration numbers

Migrations are applied in the order of their file names (ADR 0012), so parallel workstreams
need separate numbers. The ranges in use:

| Number | PostgreSQL | ClickHouse | Workstream |
|---|---|---|---|
| 0001 | `0001_init.sql` | `0001_init.sql` | foundation |
| 0002 | `0002_core.sql` | `0002_core.sql` | controller core |
| 0003 | `0003_scheduler.sql` | | registry and scheduler |
| 0004 | `0004_api.sql` | | APIs and auth |
| 0005 | `0005_intelligence.sql` | `0005_intelligence.sql` | intelligence and incidents |
| 0006 | | `0006_routing.sql` | routing |
| 0007 | `0007_discovery.sql` | | discovery and notifications |
| 0008, 0009 | `0008_community.sql`, `0009_community_ext.sql` | | community |

A later migration must not depend on an earlier number of another workstream unless that
dependency is real and stated. New files after integration continue from 0010.

## Stage 0: foundation contracts

One sequential piece of work, finished before anything else starts.

| | |
|---|---|
| Scope | everything two workstreams would otherwise have to negotiate: the agent wire protocol with signing and parameter limits, both database schemas, the HTTP API contract with its TypeScript types, the architecture overview, the design concept and tokens, the module interface and the address guard of the agent, the migrator, the test database helper, the GeoIP interface, the development stores |
| Owned paths | `protocol/`, `backend/migrations/postgres/0001_init.sql`, `backend/migrations/clickhouse/0001_init.sql`, `backend/internal/migrate`, `backend/internal/testdb`, `backend/internal/geoip/geoip.go`, `agent/internal/measure`, `agent/internal/netguard`, `docs/api/contract.md`, `packages/api-client/src/types.ts`, `docs/architecture/overview.md`, `docs/design/concept.md`, `packages/ui/src/tokens.css`, `infrastructure/docker/compose.dev.yml`, `CLAUDE.md` |
| Dependencies | none |
| Done when | both schemas apply to empty databases with the migrator, the Go modules build, and every workstream below can start without asking another one a question |

## Stage 1: parallel workstreams

### 1. Agent runtime

| | |
|---|---|
| Scope | the agent process: configuration from file, environment and flags, state directory with key and lock, enrollment, heartbeat loop, clock offset, plan fetch and verification, executor with jitter and priorities, limits (profile, operator, plan), result queue with disk buffer, upload with backoff, pause, emergency stop, revocation. Capability detection. The modules ping, HTTP, TCP and TLS. A test controller for agent tests |
| Owned paths | `agent/internal/client`, `config`, `executor`, `limits`, `plan`, `queue`, `state`, `sysinfo`, `testcontroller`, `agent/internal/modules/ping`, `http`, `tcp`, `tls`, `all`, `modtest`. Expected: `agent/cmd/netpulse-agent`, `agent/Dockerfile`, `agent/README.md`, the install script template in `scripts/` |
| Dependencies | `protocol/`, `agent/internal/measure`, `agent/internal/netguard` |
| Done when | an agent enrolls at the test controller, runs a signed plan within all three levels of limits, survives a controller outage until the plan expires and then stops, resends unacknowledged results without duplicates in the count, refuses a plan with a bad signature or a foreign node ID, and reports refusals as results. Raw socket code is tested in a Linux container |

### 2. Agent modules

| | |
|---|---|
| Scope | the modules DNS (UDP, TCP, DoT, DoH, DoQ), NTP, QUIC with optional HTTP/3, and traceroute (ICMP, UDP, TCP, Paris mode) |
| Owned paths | `agent/internal/modules/dns`, `ntp`, `quic`, `traceroute` |
| Dependencies | `agent/internal/measure`, `agent/internal/netguard`, `protocol/params.go` |
| Done when | each module validates parameters against the hard limits, passes every destination through the guard including redirects and resolver answers, fills its typed result, never panics on hostile input (fuzzed parsers), and is tested against local test servers without Internet access |

### 3. Controller core

| | |
|---|---|
| Scope | the server binary and its roles, configuration, logging, metrics, tracing, health probes. The agent API: signature verification, replay cache, rate limits, enrollment with limits and tokens, heartbeat with command outbox, plan delivery with signing, result upload. Node lifecycle and state machine. The bus streams. The ingest worker: validation, enrichment, quality, deduplication, batched inserts, dead letters, backpressure. Sealing of secrets and controller keys |
| Owned paths | `backend/cmd/netpulse-server`, `backend/internal/agentapi`, `bus`, `config`, `ingest`, `nodes`, `observability`, `platform`, migrations `0002_core.sql`, `backend/Dockerfile`, `infrastructure/docker/compose.yml`, `.env.example`, `docs/architecture/data-quality.md` |
| Dependencies | `protocol/`, both 0001 schemas, the GeoIP interface, the naming interface of workstream 4 |
| Done when | a real agent binary enrolls, heartbeats, receives a signed plan and uploads results that appear in ClickHouse with enrichment. Replayed, late, oversized and wrongly signed requests are rejected with the documented codes. The worker survives a ClickHouse outage without losing acknowledged results. `/healthz`, `/readyz` and `/metrics` behave as documented |

### 4. Geolocation and naming

| | |
|---|---|
| Scope | GeoIP providers behind the resolver interface, the merge rule, database updates, network type classification. Node names: location codes, atomic sequence, rename on relocation with debounce, name history |
| Owned paths | `backend/internal/geoip` (providers), `backend/internal/naming`, `docs/architecture/geolocation.md` |
| Dependencies | the GeoIP contract, `nodes`, `node_name_sequences`, `node_name_history`, `node_locations`, `node_networks` |
| Done when | concurrent registrations never produce a duplicate name (tested with parallel transactions), an address change inside the same place does not rename, a relocation renames once after the debounce and keeps the ID, and a lookup without data yields `UNK` components and a low confidence instead of a guess |

### 5. Registry and scheduler

| | |
|---|---|
| Scope | infrastructure entities and targets with origin, approval and review. Seed targets. The scheduler: selection of nodes per target by buckets, budgets per target and node, reasons per assignment, plan versions, simulation, emergency stop and resume. Coverage analysis |
| Owned paths | `backend/internal/registry`, `backend/internal/scheduler`, `backend/internal/geo`, migration `0003_scheduler.sql`, `docs/targets.md`, `docs/architecture/scheduler.md`, `docs/coverage-score.md` |
| Dependencies | 0001 schema, `protocol/params.go` for validation, node capabilities written by workstream 3 |
| Done when | only approved, enabled targets are assigned, no assignment exceeds a target budget, a node limit or a capability, every assignment has a reason, a blocklist change bumps every plan version in the same transaction, the emergency stop reaches all nodes' pending commands, and a simulated plan equals the plan that is then produced |

### 6. APIs and auth

| | |
|---|---|
| Scope | public API, admin API, contributor routes, event streams. Accounts, sessions, second factor, passkeys, roles and permissions, API keys, CSRF, rate limits. The ClickHouse query layer with fixed dimensions. Privacy aggregation. Audit log. OpenAPI document |
| Owned paths | `backend/internal/adminapi`, `auth`, `chq`, `httpx`, `publicapi`, `sse`, migration `0004_api.sql`, `docs/api/privacy-aggregation.md` |
| Dependencies | `docs/api/contract.md`, `packages/api-client/src/types.ts`, both schemas |
| Done when | every route answers with the contract type, every admin route checks a permission on the server and writes an audit entry for mutations, no public response contains a node address, coordinate, name or owner (tested with a scanner over all public responses), query parameters cannot reach SQL text, and the bootstrap of the first super administrator is documented |

### 7. Intelligence and incidents

| | |
|---|---|
| Scope | baselines, anomaly detection, independence of perspectives, corroboration, the correlator, incident lifecycle, confidence and severity, generated texts in two languages, platform self-diagnosis, the trust engine and the community recompute loop if they run in this role |
| Owned paths | `backend/internal/intelligence`, `incidents`, `stats`, migrations `0005_intelligence.sql`, `docs/architecture/intelligence.md`, `docs/architecture/incidents.md` |
| Dependencies | rollups of the 0001 ClickHouse schema, `anomalies` and `incidents` tables, `np.events.*` subjects |
| Done when | recorded scenarios give the same incidents on every run, an outage seen from one network only never becomes a confirmed incident, a platform problem (ingest lag, scheduler stopped, mass offline) suppresses Internet conclusions, missing data yields `insufficient_data`, and every incident stores its evidence |

### 8. Routing

| | |
|---|---|
| Scope | the RIS Live client, the watchlist, classification of routing events (the kinds of the API contract: origin change, mass withdrawal, suspected leak, RPKI invalid, loss of visibility, new prefix, instability, path change), storage in ClickHouse, events for the correlator |
| Owned paths | `backend/internal/routing`, migration `clickhouse/0006_routing.sql`, `docs/architecture/routing.md` |
| Dependencies | `routing_watchlist`, `autonomous_systems`, the bus |
| Done when | the client reconnects with backoff and resumes its subscriptions, a recorded message stream produces the expected events, a flood of updates is bounded in memory, and the role can be absent without any other role failing |

### 9. Discovery and notifications

| | |
|---|---|
| Scope | connectors to external registries that propose entities and targets, sync runs with health per source, official status pages. Notification channels and rules, templates per channel, delivery log, rate limits, channel verification |
| Owned paths | `backend/internal/discovery`, `backend/internal/notify`, migration `0007_discovery.sql`, `docs/data-sources.md`, `docs/architecture/notifications.md` |
| Dependencies | registry tables, incident events on the bus, sealing from workstream 3 |
| Done when | a connector never approves anything by itself, never reverts an `opted_out` target, respects size and time limits per fetch and records licence and origin per row. Outbound requests to user-supplied URLs pass an address guard (`security/threat-model.md`, B6-1). A notification is sent once per rule and interval, and secrets of channels are stored sealed |

### 10. Design system and applications

| | |
|---|---|
| Scope | `packages/ui` with all primitives, table and charts of the design concept. The dictionary in English and German. The public website and the operations center with every page of the contract, against the typed client |
| Owned paths | `packages/ui`, `packages/i18n`, `apps/web`, `apps/admin`, `docs/design/components.md`. Expected: `apps/web/Dockerfile`, `apps/admin/Dockerfile` |
| Dependencies | `docs/design/concept.md`, tokens, `packages/api-client`, the globe package for the overview |
| Done when | type check, lint and tests pass, both languages are complete, every page handles loading, empty, error and `null` values, no state is shown by colour alone, keyboard use works on every interactive component, and no raw colour value exists outside the tokens |

### 11. Globe

| | |
|---|---|
| Scope | the 3D globe with imagery, terminator, atmosphere, layers for cells, anchors, facilities, incidents and arcs, camera and picking, the 2D fallback with the same layers, replay time |
| Owned paths | `packages/globe`, `docs/design/globe.md` |
| Dependencies | `GlobeData` in the API types, tokens |
| Done when | the globe renders the contract data without invented marks, holds its frame budget on a mid-range laptop and a phone (measured, with the numbers in its document), falls back to 2D without WebGL, honours reduced motion, and exposes what it shows as text for the page around it |

### 12. Documentation

| | |
|---|---|
| Scope | the documents indexed in `README.md` that are not owned by a workstream above, the ADRs, and the backup and restore scripts |
| Owned paths | `docs/README.md`, `docs/architecture/components.md`, `data-model.md`, `data-retention.md`, `scalability.md`, `docs/security/`, `docs/privacy.md`, `docs/trust.md`, `docs/adr/`, `docs/roadmap.md`, `docs/implementation-plan.md`, `docs/operations/`, `docs/community/contributing-a-node.md`, `scripts/backup.sh`, `scripts/restore.sh` |
| Dependencies | the contracts. Code under construction is read for facts and is authoritative where it differs |
| Done when | every document is specific to this system, marks open designs as proposed, lists the contract inconsistencies it found, and the scripts were run against a throwaway stack |

## Stage 2: integration

| | |
|---|---|
| Scope | merging the workstream branches, wiring every package into the server binary and its roles, one Compose stack with server, both applications and the stores, seed data, the first full run from a real agent to the website |
| Owned paths | `backend/cmd/netpulse-server` (wiring), `infrastructure/`, root configuration files |
| Dependencies | all of stage 1 |
| Done when | on a clean machine `docker compose up` with a filled `.env` gives a running system, an agent started with the generated command appears in the operations center, its results appear on the website, and the contract inconsistencies reported by the workstreams are decided and closed |

Known topics for integration, from the documentation workstream:

- the open points listed as contract inconsistencies in its closing report,
- one package for the address policy that both the agent and the server can import
  (`security/threat-model.md`, B6-1),
- single-instance roles and what happens when two processes run one
  (`architecture/scalability.md`),
- a `config.d` file for the ClickHouse backup disk in the Compose stack
  (`operations/backup-restore.md`).

## Stage 3: features on the integrated system

### Community features

| | |
|---|---|
| Scope | contributor profiles, contribution score with perspective deduplication, distinctions, rankings, coverage needs and pledges, coverage map, feed, moderation. Dashboard and public pages |
| Owned paths | `backend/internal/community`, migrations `0008_community.sql`, `0009_community_ext.sql`, `docs/api/contract-community.md`, `packages/api-client/src/types-community.ts`, `docs/community/contribution-score.md`, `achievements.md`, `coverage-needs.md`, the community pages in `apps/web` and `apps/admin` |
| Dependencies | nodes, trust levels, `agg_node_1h`, accounts and permissions |
| Done when | no public response of the community API contains more than the switches of a profile allow (tested per switch), private and unknown handles are indistinguishable, the score does not change with request volume (tested), nodes at one vantage point count as one perspective, and deleting a profile removes every public trace at once |

### Explore and replay

| | |
|---|---|
| Scope | free queries over rollups with fixed dimensions and CSV export, saved views, the latency matrix, the state of the map and of incidents at a past time |
| Owned paths | query layer and routes in `backend/internal/chq` and `publicapi`, the Explore and replay pages in `apps/web`, the replay input of `packages/globe` |
| Dependencies | rollups with enough history, the aggregation rules |
| Done when | every query respects the caps of the contract (points, series, time, memory), a query cannot be built that returns a group below the minimum count, CSV cells are escaped against formula injection, and replay applies the same suppression to history as the live view |

## Stage 4: end-to-end tests

| | |
|---|---|
| Scope | a full stack in an isolated network with several real agents, local targets and a static GeoIP table. Scenarios: enrollment and claim, plan change, blocklist, emergency stop, revocation, controller outage and recovery, a simulated outage of a target seen from several networks, a platform failure that must not become an incident |
| Owned paths | `tests/e2e` |
| Dependencies | the integrated system |
| Done when | the scenarios run unattended from an empty state and fail when the behaviour they describe breaks. The time from a blocklist entry to the last agent stopping is measured and matches `security/abuse-and-opt-out.md` |

## Stage 5: design QA and hardening

| | |
|---|---|
| Scope | every page against the design concept in both languages and at the three layout widths. Accessibility checks. The security work listed as not done in `security/threat-model.md`: Content-Security-Policy, hostile strings through every view, signed delivery of stop commands, the anchor list, the updater requirements. Load tests of `architecture/scalability.md`. The retention cleanup job. A restore test on the integrated stack |
| Owned paths | across the repository, by issue |
| Dependencies | stage 4 |
| Done when | the residual risks in the threat model are either closed or confirmed as accepted by the project lead, the load test table in `architecture/scalability.md` holds measured numbers, and the checklist in `security/security-concept.md` can be ticked for the reference deployment |
