# Implementation plan

The work breakdown as it is executed: contracts first, then parallel workstreams against those
contracts, then integration, then the features that need the integrated system, then tests and
hardening.

The stages below describe the plan and the boundaries. Each workstream reports what is finished,
what is tested and what is open in its own closing report, and the project lead updates the
status column of `roadmap.md`. The last section, "State of the build", records what the code on
branch `build/v1` contains per roadmap item, checked against the code on 2026-12-04.

Paths named under "owned paths" are those observed in the workstream branches, or the paths the
overview assigns. Paths that were marked "expected" when the plan was written now exist, except
where a row says otherwise.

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
| 0010 | `0010_trust.sql` | | trust engine |
| 0011 | `0011_cleanup.sql` | | retention cleanup |
| 0012 | `0012_component_health.sql` | | health of server components |
| 0013 | `0013_agent_updates.sql` | | agent releases and rollouts |
| 0020 | `0020_ops_monitoring.sql` | | platform problems with start and end (`platform_problems`) |
| 0022 | `0022_trust_agent_starts.sql` | | trust indicator I5 |

PostgreSQL 0006 and ClickHouse 0003, 0004 and 0007 onwards are not used. A later migration must
not depend on an earlier number of another workstream unless that dependency is real and stated.
The next new file takes number 0014.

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
| Owned paths | `agent/internal/client`, `config`, `executor`, `limits`, `plan`, `queue`, `state`, `sysinfo`, `testcontroller`, `agent/internal/modules/ping`, `http`, `tcp`, `tls`, `all`, `modtest`, `agent/cmd/netpulse-agent`, `agent/Dockerfile`, `agent/README.md`. The install script template is not in `scripts/` but in `backend/internal/installer/install.sh.tmpl`, because the server renders it |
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
| Owned paths | `packages/ui`, `packages/i18n`, `apps/web`, `apps/admin`, `docs/design/components.md`, `apps/web/Dockerfile`, `apps/admin/Dockerfile` |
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
| Dependencies | the contracts. The code is read for facts and is authoritative where it differs |
| Done when | every document is specific to this system, marks open designs as proposed, lists the contract inconsistencies it found, and the scripts were run against a throwaway stack |

## Stage 2: integration

| | |
|---|---|
| Scope | merging the workstream branches, wiring every package into the server binary and its roles, one Compose stack with server, both applications and the stores, seed data, the first full run from a real agent to the website |
| Owned paths | `backend/cmd/netpulse-server` (wiring), `infrastructure/`, root configuration files |
| Dependencies | all of stage 1 |
| Done when | on a clean machine `docker compose up` with a filled `.env` gives a running system, an agent started with the generated command appears in the operations center, its results appear on the website, and the contract inconsistencies reported by the workstreams are decided and closed |

Known topics for integration, from the documentation workstream, and how they ended:

- the open points listed as contract inconsistencies in its closing report,
- one package for the address policy that both the agent and the server can import
  (`security/threat-model.md`, B6-1). Not done: the server has its own copy,
  `backend/internal/notify/safedial`, used by notifications and discovery,
- single-instance roles and what happens when two processes run one
  (`architecture/scalability.md`). The scheduler, the intelligence loops, cleanup, discovery,
  notify and the community recompute take a PostgreSQL advisory lock per pass. `routing` takes
  none, so two processes with that role would both consume RIS Live,
- a `config.d` file for the ClickHouse backup disk in the Compose stack
  (`operations/backup-restore.md`). Not done: `infrastructure/docker/compose.yml` has no backup
  disk, and the document adds it with an override file.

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

## State of the build

What the code on branch `build/v1` contains per item of `roadmap.md`, phases 1 to 4, checked
against the code on 2026-12-04. It does not change the status column of the roadmap, which the
project lead maintains. "Tested" means test files in the named package. Integration tests run
against throwaway databases and skip without them. `tests/e2e` runs only with
`NETPULSE_TEST_E2E=1`.

### Across all phases

- Lists: server-side sorting (`?sort=`) with keyset pagination on every paginated admin and
  public list where an order other than time makes sense (`httpx.Keyset`, the whitelist of each
  list is the `sort` enum in `openapi.yaml`, tested per list family by walking every order in
  both directions with small pages). The admin and web tables sort on the server when a column
  head is clicked; the demo transport honors the same whitelists. Time streams from ClickHouse,
  chronologies and lists that are not paginated keep a fixed order (`api/contract.md`,
  "Additions").
- Saved Explore views for website accounts (`/api/v1/me/saved-views`, migration 0015,
  `user_saved_views`): save, load, rename and delete on the Explore page, in the account export,
  deleted with the account.
- Event streams are driven by the bus (`sse.Broker.Attach` in `backend/cmd/netpulse-server/api.go`).
  Incidents, routing, admin nodes and admin measurements are read when a NATS message announces
  a change, with a slow reconciliation poll as fallback (1 min public, 15 s admin nodes). Public
  stats and cell activity are computed once per interval by one `api` process (claim in the
  bucket `NP_TICKS`) and reach the others over `np.live.>`. Without NATS the broker falls back to
  the old fast polling. Tested in `backend/internal/sse/bus_test.go`, also with two processes
  against a real NATS. Open: heartbeats publish no message, so the admin node list follows a
  heartbeat only through the 15 s reconciliation. Event IDs are per process: `Last-Event-ID`
  resumes only against the same process (the contract does not promise it).
- Organizations: accounts create them, invite members by mail, hand them over and delete them
  (`/api/v1/me/organizations`, `backend/internal/publicapi/account/organizations.go`, rules in
  `backend/internal/organizations`, migration 0018). Members see the organization's nodes and
  enrollment tokens in the website account; the operations center lists, suspends and deletes
  them (`/api/admin/v1/organizations`). A name appears on the public list `/api/v1/organizations`
  only when the organization opts in. Tested in `account/organizations_test.go` and
  `manage/organizations_test.go`. Details: `api/organizations.md`.
- Load tests: one local series of scenario S1 up to 2,000 simulated agents (`architecture/scalability.md`). Stage 2 results rate and the scenarios S2 to S10 are not measured.
- No deployment was tested on a real Coolify instance or with the agent on a host under systemd.
- Releases need the GitHub environment `release` with the secret
  `NETPULSE_RELEASE_SIGNING_KEY` (`.github/workflows/release.yml`). The operator of the
  repository has to create both. Without the secret the workflow fails.

### Phase 1: Core Foundation

| Item | In the code and tested | Missing |
|---|---|---|
| Wire protocol | `protocol/` with enrollment, heartbeat, signed plans, result upload, the signed controller key list, the release manifest and the closed command list `protocol.CommandType`. Every answer of the agent API is signed with the controller keys and checked by the agent (`protocol/response.go`, B2-7 in `security/threat-model.md`). Tests in `protocol/` (key list, release manifest, answer signatures), and signing is exercised by the tests of `agent/internal/client` and `backend/internal/agentapi`. Throughput: task type with `ThroughputParams`, result detail `ThroughputResult`, `LocalLimits.throughput_mb_day`, the signed grant `Plan.throughput` with HMAC token, `Plan.network_type` (`protocol/throughput.go`, tests) | none found |
| Agent runtime | `agent/cmd/netpulse-agent` and `agent/internal/config`, `state`, `client`, `engine`, `executor`, `limits`, `plan`, `queue`, `update`, each with tests. The engine tests run against `agent/internal/testcontroller`. `tests/e2e` runs five real agents | not run on a host under systemd (`../agent/README.md`) |
| Measurement modules | ping, DNS, HTTP, TCP, TLS, traceroute, NTP and QUIC in `agent/internal/modules`, each with tests. Raw socket code of ping and traceroute has Linux-only tests (`linux_test.go`). Fuzz tests (Go native fuzzing, 46 fuzzers) of every parser that reads untrusted input: protocol signatures, key lists, release manifests and plans, the agent's plan check, netguard, the DNS, HTTP, NTP, ping, QUIC, TLS and traceroute parsing, the update check, the result buffer on disk, and on the server the agent API (body, signature, result batch, plan blocklist), the install manifest, JSON bodies, the blocklist and the admin API inputs. `go test ./...` runs the seeds, `.github/workflows/fuzz.yml` every fuzzer nightly. Each ran at least 60 s locally. Eight product bugs were found and fixed (among them a scheduler panic on a mapped CIDR, a non-ASCII host passing as ASCII, a result buffer file name that made the agent reserve terabytes, a blocklist entry accepted but enforced nowhere), each kept as a seed (`testing.md`) | the fuzzers ran minutes, not days. Routing and discovery parsers are not in this set |
| Address guard | `agent/internal/netguard` (`policy.go`, `guard.go`) with tests, used by every module and by the update download | none known in the agent. The server has a separate copy (B6-1) |
| Controller core | `backend/internal/agentapi` (signature check, nonce cache, rate limits in `limits.go`, enrollment limits `NETPULSE_ENROLL_*`), `nodes` (lifecycle, offline and mass offline monitor), `bus`, `observability`, all with tests. With `NETPULSE_SHARED_STATE=nats` the nonce cache and the rate limits of the public, account, admin and community routes are shared between processes through NATS (`bus/kv.go`, `httpx/ratelimit.go`, tested with two processes) | the limits of the agent API in `agentapi/limits.go` (enrollments per address and per hour, uploads per node) are still per process. The default `NETPULSE_SHARED_STATE=memory` keeps everything per process (`architecture/scalability.md`, bottlenecks 4 and 12) |
| Naming and geolocation | `backend/internal/naming` and the providers in `backend/internal/geoip` (DB-IP and MaxMind databases through `mmdb.go`, RIPEstat, PeeringDB, a fixed table for tests and `tests/e2e`), with tests | none found |
| Target registry | `backend/internal/registry` with the seed catalog `registry/catalog`, parameter checks `registry/params` and address checks `registry/netpolicy`, all with tests. Review through the admin pages `targets/pending` and `targets` | none found |
| Scheduler | `backend/internal/scheduler` with tests, among them `TestSimulationEqualsRealRun` and `TestEmergencyStop`. Emergency stop and reset in the admin API | none found |
| Ingestion | `backend/internal/ingest` (validation, enrichment, quality, deduplication, batches of 5,000 rows or 1 s, dead letters) with tests, streams in `backend/internal/bus` Late or redelivered results are checked against ClickHouse and claimed in the bucket `NP_RESULTS_SEEN` before the insert (`ingest/dedup.go`, tested with two workers racing on copies) | a failing or full seen-set lets a racing copy through (counted as `unchecked`). A claim held by a message that went to the dead letter stream drops a later copy for 25 h. Cost measured once on a developer machine only (`architecture/scalability.md`, bottleneck 5) |
| Storage | PostgreSQL migrations 0001 to 0013 without 0006, ClickHouse migrations 0001, 0002, 0005 and 0006, applied by `backend/internal/migrate`. Checksums of applied files are stored and checked at start, with the override `NETPULSE_MIGRATIONS_ACCEPT_CHANGED` (ADR 0012). Tested in `migrate/migrate_test.go`. Every integration test applies all migrations through `backend/internal/testdb` | ClickHouse has no lock between migrating processes (ADR 0012) |
| Public API and website | `backend/internal/publicapi` with tests, among them `TestPrivacyScan` over every mounted GET route. The pages of `apps/web` for overview, services, countries, networks, DNS, exchanges, cloud, routing, incidents, coverage, Explore and status | `Last-Event-ID` resumes only within one process (see above) |
| Operations center | `apps/admin` with pages for nodes, targets, plans, scheduler, pipeline, queues, storage with retention, settings, audit log and more, against `backend/internal/adminapi` with tests | none found |
| Accounts and access | `backend/internal/auth`: sessions, TOTP with 10 recovery codes, roles and permissions (`rbac.go`), switching the own TOTP off and renewing recovery codes (`POST /auth/mfa/disable`, `/auth/mfa/recovery-codes`), passkeys for sign-in and as second factor on both sites (`backend/internal/auth/passkeys.go`, migration 0018, tested with a software authenticator in `auth/passkeys_test.go` and in Chromium with a virtual platform authenticator in `tests/passkeys` (`pnpm --filter @netpulse/passkey-e2e e2e`, CI job `passkey-e2e`: real server and both apps, registration through the website, passkey on the security page, sign-in with the passkey alone, passkey instead of the code after the password, a foreign passkey and a deleted one refused with the dictionary message in English and German, staff passkey in the operations center that also signs in on the website), the factor overview `GET /auth/mfa`, organizations (see above), CSRF, rate limits, API keys (`/api/v1/me/api-keys`, admin `/api-keys`). First administrator through `NETPULSE_BOOTSTRAP_EMAIL`. The operations center completes the first sign-in itself: `SessionInfo.mfa_setup_required` and `password_change_required` send the session to `/setup` (new password, then authenticator app or passkey, then the recovery codes), and the security page offers password change, TOTP setup and new recovery codes. Demo: sign in with `first-admin@demo.example`. Tested in `auth/integration_test.go` and others | the browser test found that both apps never saw the session while rendering a page (cookie on `/api/v1`, fixed: cookies on `/`, `np_admin_session` for the operations center), that `admin.localhost` got the refused relying party id `localhost` (fixed), and that the operations center showed the English API text for a refused passkey (fixed). Not tested: hardware security keys, synced passkeys of a platform account, Firefox and Safari, a subdomain sharing the website's id in a browser (needs a real domain) |
| Deployment | `backend/Dockerfile`, `agent/Dockerfile`, `apps/web/Dockerfile`, `apps/admin/Dockerfile`, `infrastructure/docker/compose.yml`, proxy examples in `operations/deployment.md`, `scripts/backup.sh` and `scripts/restore.sh`, run against throwaway stacks (`operations/backup-restore.md`). CI builds every image (`.github/workflows/ci.yml`) | no test on a real Coolify instance. The Compose file has no ClickHouse backup disk, it is added with an override file |
| Documentation | the set indexed in `README.md`, checked against the code on 2026-12-04. `SECURITY.md` in the repository root | none found |

### Phase 2: Internet Intelligence

| Item | In the code and tested | Missing |
|---|---|---|
| Baselines and anomaly detection | `backend/internal/intelligence` and `backend/internal/stats` with tests. A synthetic benchmark in `intelligence/benchmark`. All series, also `target_country` and `target_asn`, get `hour_of_week` baselines with the same minimum samples (`baseline_cross_days` 28, `TestCrossSeriesHourOfWeekInDetection`) | none known |
| Incident correlation | `backend/internal/incidents` with recorded scenarios (`incidents/scenario`, `scenarios_test.go` and others). `tests/e2e` turns a simulated outage into a confirmed incident and resolves it | none found |
| Incident pages and feed | `apps/web` pages `incidents` and `incidents/[id]` with replay, feed `GET /api/v1/incidents.rss` | none found |
| Routing observatory | `backend/internal/routing` (RIS Live, RPKI, the event kinds of the contract) with tests and recorded samples in `testdata`. One process observes, further processes with role `routing` stand by on a PostgreSQL advisory lock (`leader.go`, `TestRunWaitsForLeaderLock`). RouteViews archive reader with an own MRT parser (`mrt.go`, `routeviews.go`, `FuzzParseMRT`, excerpts of real files), off until `NETPULSE_ROUTEVIEWS_COLLECTORS` is set | RouteViews: no BMP stream, no RIB seeding. The read position per collector is kept in `routing_archive_positions` (migration 0024); after a restart at most `NETPULSE_ROUTEVIEWS_CATCH_UP_FILES` files (24) are caught up, older gaps are skipped (`TestRouteViewsPositionSurvivesRestart`) |
| Discovery connectors | `backend/internal/discovery` with PeeringDB, RIPEstat, RIR statistics, IANA, cloud regions, status pages, IODA and Cloudflare Radar, with tests. Fetches go through `notify/safedial`. IODA and Radar write `external_signals` (migration 0019), both off by default; Radar without its token is "not configured" | none known. In use: `external_signals` of enabled sources become informational `external_signal` anomalies (`intelligence/signals.go`) that support incidents of the same network or country and are shown on incident pages with attribution (`incidents/correlate.go`, `publicapi/incidents.go`, with tests). A signal never opens an incident |
| External status pages | `discovery/statuspage.go` and `statusformats.go`: Statuspage.io, incident.io, Instatus, Better Stack, status.io, Google Cloud `incidents.json`, AWS Health RSS, Azure RSS, Cachet 2 and 3, generic RSS and Atom, chosen by `providers.status_api_kind`, with fixtures, stored next to observations. Generic feeds are grouped into one incident per thread (guid, incident link or components plus title stem) with the items as `raw.updates` and a grace time before a vanished incident is closed (`statusfeeds.go`, with tests) | the grouping relies on the words and links of a feed; a changed title without a thread guid or incident link starts a new incident. Cachet 2 and 3 are read (`cachet`, `cachet_v3`, fixtures of real responses), ix.br uses `cachet` |
| Notifications | `backend/internal/notify` with channels email, webhook, Discord, Slack and Matrix, rules, templates and delivery log, with tests. Event `report.created` for new abuse and opt-out reports, platform channels only. Admin page `notifications` | none known. Users manage and confirm their own channels and rules on the website (account, notifications) |
| Data quality scoring | quality score per result in `backend/internal/ingest`, rules in `architecture/data-quality.md` | none found |
| Platform self-diagnosis | rule `platform_health` in `backend/internal/intelligence` (`TestAssessPlatform`), mass offline in `backend/internal/nodes/monitor.go`, component health in `backend/internal/observability/health`. A mass offline of nodes, the opening of the `platform_health` anomaly, the mass quarantine stop of the trust engine and a server component that fails in two reports in a row (`observability/healthboard`, `problems.go`) reach the notification engine as `platform.problem`, and so does a server process that stops writing its health reports (`healthboard/instances.go`). Each of them has an end, `platform.problem.resolved`: the recovery of a component, the closing of `platform_health`, the nodes of a mass offline reporting again (or its time limit), a trust pass within the limit, a silent process reporting again or retired by an operator in the operations center. Mass offline, trust stop and silent process are rows of `platform_problems` (migration 0020), so several processes send one message each way. Messages carry a code and parameters and are rendered in English or German (`backend/cmd/netpulse-server/busevents.go`, `notify/templates.go`, with tests, `architecture/notifications.md`) | A process that stops before the first judge has run its check after start is announced only after `NETPULSE_INSTANCE_SILENT_AFTER` has passed since that start |

### Phase 3: Community

| Item | In the code and tested | Missing |
|---|---|---|
| Public enrollment | install script `backend/internal/installer/install.sh.tmpl`, served as `GET /install.sh`, tested in a Debian container with a stub for `systemctl` (`TestInstallInContainer`, needs `NETPULSE_TEST_DOCKER=1`). Enrollment limits and the `pending` state in `agentapi` | the install script has not run on a host with systemd |
| Claiming | `POST /api/v1/me/contributor/nodes/claim` in `backend/internal/community`, rate limited, page `claim` in `apps/web` | none found. A fresh code comes from `netpulse-agent claim-code` (re-enrollment with the node key) |
| Trust system | `backend/internal/trust` (score, levels, Sybil indicators I1 to I5, physical latency floor), migrations 0010 and 0022 (`node_agent_starts` for I5), admin page `trust` with the flagged Sybil groups, their members, evidence and the bulk quarantine (`GET /api/admin/v1/trust`, `sybil_groups`), with tests | agent starts are sampled once per engine run from the last heartbeat, so two restarts within 15 minutes are one start (`trust.md`, deviations) |
| Contributor dashboard | `apps/web` pages under `account` with own nodes, statistics, visibility and location correction, routes in `backend/internal/community` | none found |
| Privacy aggregation | grid cells with merge steps in `backend/internal/publicapi` (`cells_test.go`), hidden nodes, `TestPrivacyScan`. Minimum group of community nodes and operators for every public breakdown, the replay (operator tokens per snapshot, ClickHouse 0011), the community coverage map, needs and feed, and the demo transport: `backend/internal/privacy`, `NETPULSE_PRIVACY_MIN_GROUP`, `meta.privacy`, `suppressed` flags, `TestPublicAPI/SmallGroups` | operators are counted by account, organization or prefix: one household with two accounts counts twice (`security/threat-model.md`, B8-1) |
| Opt-out and abuse handling | `POST /api/v1/reports`, admin pages `reports` and `blocklist`, the plan blocklist enforced by the agent guard. A new report notifies platform channels (`report.created`, kind and subject, no contact data) | none found. Stored measurements of an opted-out network are deleted from the blocklist entry (`POST /api/admin/v1/blocklist/{id}/erase-measurements`, `backend/internal/datarights`) |
| Data rights | `GET /api/v1/me/export`, `GET /api/v1/me/contributor/export`, `DELETE /api/v1/me` with a grace period (`NETPULSE_ACCOUNT_DELETION_GRACE_DAYS`, cancel by signing in or by the mail link, confirmation by password, passkey or mailed code), node deletion with `nodes.DeleteHistory`, erasure of a node's or an opted-out network's measurements in ClickHouse (`backend/internal/datarights`, PostgreSQL 0016, ClickHouse 0008, job in the `scheduler` role). Website: data page, node page, `/account/cancel-deletion`. Operations center: page "Data rights", node and blocklist actions. Tests against throwaway PostgreSQL and ClickHouse | the per-target aggregates cannot forget one node. No mail when the deletion runs (the scheduler role sends no mail). Not measured on a large ClickHouse: a mutation per partition rewrites the parts that hold matching rows |
| Contributor profiles, contribution score, distinctions, rankings, coverage needs and pledges, coverage map, community feed, moderation | `backend/internal/community` with tests, migrations 0008 and 0009, `apps/web` pages `community`, `community/leaderboard`, `community/achievements`, `community/contributors/[handle]` and `coverage`, `apps/admin` pages `contributors` and `community/*` | the warning before a profile lists a group of one (`exposure`, C-5) covers groups of one, not of two. Look-alikes outside the folding table of `backend/internal/namecheck` pass, and names set by administrators are not checked (`security/threat-model.md`, C-3 and C-5) |

### Phase 4: Advanced Observatory

| Item | In the code and tested | Missing |
|---|---|---|
| Explore | `GET /api/v1/measurements` with fixed dimensions and CSV (`backend/internal/publicapi/explore.go`), caps in `backend/internal/chq`, page `explore` in `apps/web` | saved views exist only in the admin API (`/api/admin/v1/saved-views`, used by the node list), not for Explore |
| Replay and archive | `GET /api/v1/replay?at=`, used by the overview globe and the incident page (`apps/web/src/lib/replay.ts`, with tests) | none found |
| Latency matrix | `GET /api/v1/latency-matrix`, tab in `apps/web/src/app/explore/MatrixTab.tsx` | none found |
| Campaigns and diagnostic jobs | admin routes `/campaigns` and `/jobs`, pages `campaigns` and `jobs`, jobs with a lease in the plan | none found |
| Agent releases and rollouts | `backend/internal/releases`, migration 0013, admin pages `releases` and `rollouts`, `agent/internal/update`, `.github/workflows/release.yml` for `linux/amd64`, `linux/arm64`, `linux/arm`, `windows/amd64` and `windows/arm64` (Windows also as zip archives). Windows: service wrapper and `service install`, `uninstall`, `start`, `stop` (`agent/cmd/netpulse-agent/service_windows.go`), access lists (`agent/internal/winacl`), self-update as a child process of the service (`agent/internal/update/exec_windows.go`, tested with a real child process), `GET /install.ps1` with SHA-256 and Ed25519 check in PowerShell (`backend/internal/installer`, tests run the check against Go's `crypto/ed25519`) | the environment `release` and its secret (see above). Self-update with rollback is tested in a Linux container and with a child process on Windows, not on a host under systemd or the Windows service manager. `service install` and `install.ps1` need administrator rights and have not run in the tests. The Join page shows no Windows command (`/api/v1/meta` names only `install.sh`). The scheduler gives traceroute only to nodes with raw ICMP, so Windows nodes get none. Windows programs are not Authenticode-signed |
| Coverage score | `backend/internal/coverage` with tests, page `coverage` in `apps/web` | none found |
| Node groups and policies | admin routes `/node-groups` and `/policies`, page `groups` | none found |
| Throughput measurements | design in `architecture/throughput.md`. Agent module `agent/internal/modules/throughput` (HTTPS, HTTP/1.1 and HTTP/2, up to 4 streams, hello handshake) behind the gate `agent/internal/limits/throughput.go` (opt-in, daily byte budget with hard cap, byte and time cap per test, backoff, persisted), mobile and metered detection `agent/internal/netclass`. Server role `throughput` (`backend/internal/throughput`: download, upload, caps, rate limits per address and node, no client addresses in logs or metrics). Controller: grant in the plan, result checks, ClickHouse table `throughputs` (0007), target category `throughput` (PostgreSQL 0017) with registry rules, scheduler limits (`scheduler.throughput_per_node`, 6 hour floor, no `MOB`, budget check). Explore metrics `throughput_mbps` and `throughput_upload_mbps`, website and admin pages, demo data. Tests in every package | not run against a real endpoint on the Internet or a real mobile link. No metered detection on macOS (the agent refuses there unless `NETPULSE_METERED=0`). The Windows detection (adapter of the default route, connection cost of the Network List Manager) was tried only on a wired, unmetered link. See "What is not done" in `architecture/throughput.md` |
| End-to-end tests | `tests/e2e` (`TestEndToEnd`): enrollment, scheduler, measurements in ClickHouse, admin and public API, an outage that becomes an incident and is resolved, a node offline and back, emergency stop. `TestScenarios` on the same stack: claim of a node without token, blocklist entry until every agent runs the new plan (last agent after 8.8 to 9.9 s in three runs, bound 16 s at the shortened 10 s heartbeat, 38 s at the production 30 s), revocation (signed 403 stops the agent in 7.6 to 10.2 s, unsigned, wrong-key, replayed and forged answers through a proxy in the middle are ignored), controller outage of 190 to 201 s (plan kept, results queued on disk, delivered after the restart, 0 duplicates), platform failure (mass offline detected after 46 to 49 s, `platform.problem` at an HTTPS webhook receiver 28 to 348 ms later). Measured runs are in `tests/e2e/README.md` | the scheduler can leave a node with 3 of 4 types after a join and a revocation (the test checks the assigned types). A second mass-offline alarm within the 5 min cooldown is not sent, so the scenario covers one. After an outage the agent's backoff spreads the delivery over about 3.5 min. Private webhook targets have no setting, so the receiver needs a public-looking address. The stack uses fixed subnets: one at a time |
| Load tests | `backend/cmd/netpulse-load` simulates agents (signed enrollment, heartbeats, plan, result uploads at the plan rate or a multiple of it) plus public readers and event streams. `tests/load` (`TestLoad`, `NETPULSE_TEST_LOAD=1`) starts a throwaway stack, runs it and checks for loss, duplicates and rejections. Scenario S1 measured at 100, 500, 1,000 and 2,000 agents on a developer machine (`architecture/scalability.md`, Results and Findings): no loss, no component saturated. The built-in catalog caps the load at about 14 results per second, the heartbeat tail follows the WAL flush of PostgreSQL (one commit per heartbeat), scheduler runs grow with the node count | the run at 4,000 agents was cut off by a host restart. S1 at stage 2 results rate (`NETPULSE_LOAD_RATE_FACTOR`, `NETPULSE_LOAD_HEARTBEAT_SEC` for heartbeat load beyond the simulated nodes) and S2 to S10 not run. Numbers come from one machine with all stores on one virtual disk, they are no capacity promise |
| Retention jobs | `backend/internal/cleanup` (hourly, in role `scheduler`, migration 0011) with tests. ClickHouse TTLs through `/api/admin/v1/storage/retention`, changed on the admin page `storage` (section Retention: all ten settings, the TTL ClickHouse applies, confirmation before a shorter retention deletes data) | none found. Erasures on request run in `backend/internal/datarights` |
| Key management | controller key rotation with `netpulse-server controller-key list`, `create`, `retire` and `deactivate` (`backend/cmd/netpulse-server/keys_cmd.go`, with tests). `NETPULSE_SECRET_KEY` rotates with a key ring (`NETPULSE_SECRET_KEY_PREVIOUS`) and `netpulse-server rekey` (`backend/cmd/netpulse-server/rekey_cmd.go`, `backend/internal/platform/rekey.go`, with tests against throwaway databases), runbook `operations/secret-key-rotation.md`. Node key rotation with several identities per node: `netpulse-agent rotate-key`, `NETPULSE_KEY_ROTATE_AFTER`, `POST /agent/v1/rotate-key`, history in `node_key_rotations` (migration 0014), with tests | recovery codes are HMACs and cannot be re-keyed: they stay valid while the old key is a previous key, `rekey` counts them |
| Supply chain | the release workflow writes SPDX bills of materials and build provenance and signs with Sigstore `cosign`. Agent builds use `CGO_ENABLED=0`, `-trimpath` and `-buildvcs=false`. Base images (and the Dockerfile frontend) are pinned by digest, actions by commit. Dependabot for Go modules, pnpm, Dockerfiles, Compose files and actions (`.github/dependabot.yml`). `.github/workflows/supply-chain.yml`: `govulncheck` for `protocol`, `agent` and `backend`, `pnpm audit --prod --audit-level high`, and two agent builds compared by SHA-256 (`.github/scripts/reproducible-agent.sh`), two builds each of the agent and server images compared byte for byte (`.github/scripts/reproducible-images.sh`, tried locally) | the images of website and operations center are not reproducible (random build ID and Server Actions key of Next.js). Dependabot does not update the digest in `# syntax=` lines. The test image `buildpack-deps:bookworm-curl` in `backend/internal/installer` is pinned by digest, which Dependabot does not update either |
| Web hardening | Content-Security-Policy with a nonce per request and static security headers in both applications (`packages/api-client/src/security.ts`, wiring tested in `apps/*/src/proxy.test.ts`). The server sends its security headers on every response, also agent, install and health routes (`backend/cmd/netpulse-server/headers_test.go`). `/.well-known/security.txt` (RFC 9116) from `NETPULSE_SECURITY_CONTACT`, 404 without it (`apps/web/src/lib/securityTxt.ts`, with tests). HSTS is set by the reverse proxy (`operations/deployment.md`, Security headers). `apps/*/e2e/hostile.e2e.ts` feeds long words, direction overrides, markup, entities, emoji, zero-width characters and 10,000 characters through every form whose text is shown again (organization, node, API key and profile names, report text, target names, incident notes): no script runs, the text stays text, no sideways scroll at 375 px | views that only show text from the API or other operators are not fed hostile strings, the demo has no way to plant them |
| Design QA | Playwright smoke tests in demo mode (`tests/ui`, run by CI): pages load without console errors. Browser tests of the globe in `packages/globe/e2e`. Screenshots in `design/screenshots`. Suites per app in `apps/web/e2e` and `apps/admin/e2e` (`pnpm --filter @netpulse/web test:e2e`, same for admin, CI job `ui-e2e`), with the shared kit in `packages/ui/e2e`: axe (WCAG 2.2 AA and best practice, no serious or critical finding) on every route including detail and signed-in pages, keyboard (skip link, menus, dialogs with focus trap, Escape and focus return, selects, sorting, form validation, the globe without a mouse), every route in German (no English message text, no raw key, no "undefined", "NaN" or "null", no console error), hostile strings, reduced motion and dark scheme, no sideways scroll at 375 px | the globe readout (`dl` structure) and the scrolling legend fail two axe rules in `packages/globe` and are listed as known. The site has one (dark) theme. Sentences of the API without a key form (evidence summaries, `analysis.explanation`, the incident title in an alert of the console overview) stay English in German |
