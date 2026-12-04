# Roadmap

Five phases, then long-term product ideas and the architectural seams that keep them possible.

How to read this document:

- The phase names come from the product brief. The brief itself is not in the repository. The
  items under each phase were derived from the contracts: the wire protocol, the two database
  schemas, the API contracts and the architecture overview. Where other documents say "planned,
  phase N", the item is listed here under that phase.
- The status column is maintained by the project lead. The values set here are the starting
  values: "in progress" for phases 1 to 4, which are being built together, and "not started, by
  design" for phase 5.
- "In progress" says that work on the phase has begun. It does not say that an item works. What
  the code contains per item, and what is missing, is recorded in `implementation-plan.md`,
  section "State of the build".

## Phase 1: Core Foundation

A working observatory on one server: agents measure, the controller collects, the website shows
it.

| Item | Scope | Status |
|---|---|---|
| Wire protocol | enrollment, heartbeat, signed plans, result upload, closed command list (`protocol/`) | in progress |
| Agent runtime | identity, enrollment, plan execution with jitter, local limits, result buffer, pause and stop | in progress |
| Measurement modules | ping, DNS, HTTP, TCP, TLS, traceroute, NTP, QUIC | in progress |
| Address guard | blocked address classes, port lists, check at connect time, blocklist (`agent/internal/netguard`) | in progress |
| Controller core | agent API with signature checks, replay protection, rate limits, node lifecycle | in progress |
| Naming and geolocation | automatic names, GeoIP provider interface, location and network history | in progress |
| Target registry | entities, targets with origin and approval, seed targets, review | in progress |
| Scheduler | assignments with reasons, budgets per target and node, plan versions, emergency stop | in progress |
| Ingestion | validation, bus, enrichment, quality score, batched inserts, dead letters | in progress |
| Storage | PostgreSQL control plane, ClickHouse measurements with rollups and TTLs, migrations | in progress |
| Public API and website | overview with globe, services, countries, networks, event stream | in progress |
| Operations center | nodes, targets, plans, scheduler, pipeline, settings, audit log | in progress |
| Accounts and access | sessions, second factor, roles and permissions, API keys | in progress |
| Deployment | Dockerfiles, Compose, reverse proxy examples, backup and restore scripts | in progress |
| Documentation | the set indexed in `README.md` | in progress |

## Phase 2: Internet Intelligence

From numbers to statements: what is abnormal, where, and how sure the platform is.

| Item | Scope | Status |
|---|---|---|
| Baselines and anomaly detection | robust baselines per series, significance tests, persistence | in progress |
| Incident correlation | grouping by target, provider, network and region, independent perspectives, lifecycle, confidence | in progress |
| Incident pages and feed | public record with timeline, evidence counts, RSS | in progress |
| Routing observatory | BGP updates from RIS Live for watched prefixes and networks, routing events | in progress |
| Discovery connectors | external registries propose entities and targets for review | in progress |
| External status pages | official statements stored next to observations, never merged with them | in progress |
| Notifications | channels and rules for users and for the platform, delivery log | in progress |
| Data quality scoring | per-result quality, filter on rollups | in progress |
| Platform self-diagnosis | ingest lag, scheduler state and mass offline suppress Internet conclusions | in progress |

## Phase 3: Community

Opening the network to volunteers, and making it safe to do so.

| Item | Scope | Status |
|---|---|---|
| Public enrollment | one-line install, enrollment rate limits, pending state | in progress |
| Claiming | one-time claim codes that attach a node to an account | in progress |
| Trust system | validation period, reference measurements, score, levels, Sybil indicators (`trust.md`) | in progress |
| Contributor dashboard | own nodes with status, statistics, limits, visibility, location correction | in progress |
| Privacy aggregation | grid cells, minimum counts, hidden nodes (`api/privacy-aggregation.md`) | in progress |
| Opt-out and abuse handling | report form, blocklist, process (`security/abuse-and-opt-out.md`) | in progress |
| Data rights | export and deletion for accounts and nodes (`privacy.md`) | in progress |

The community system (`api/contract-community.md`):

| Item | Scope | Status |
|---|---|---|
| Contributor profiles | handle, optional public profile, a switch for each kind of public detail | in progress |
| Contribution score | reliability, data quality, coverage, network diversity, longevity. Perspective deduplication (`community/contribution-score.md`, ADR 0014) | in progress |
| Distinctions | catalog with exact criteria, graded and limited distinctions, manual awards with audit (`community/achievements.md`) | in progress |
| Rankings | opt-in boards: overall, reliability, coverage, newcomers | in progress |
| Coverage needs and pledges | where nodes are missing, and contributors stating an intention to close a gap (`community/coverage-needs.md`) | in progress |
| Coverage map | countries with node counts and need levels | in progress |
| Community feed | milestones of the network and of contributors with public profiles | in progress |
| Moderation | hide profile, reset handle, exclude from rankings, revoke award, global switches | in progress |

## Phase 4: Advanced Observatory

Depth for analysts and operators, and the hardening a public service needs.

| Item | Scope | Status |
|---|---|---|
| Explore | free queries over rollups with fixed dimensions, CSV export, saved views | in progress |
| Replay and archive | the state of the map and of incidents at a past time | in progress |
| Latency matrix | region to region and network to network | in progress |
| Campaigns and diagnostic jobs | one-off measurements with a lease, grouped into campaigns | in progress |
| Agent releases and rollouts | builds signed per platform with the release key in CI, channels, staged rollouts that pause themselves above the failure limit, withdrawal, self-update of Linux agents under systemd with rollback, signature check in the install script | in progress |
| Coverage score | how well a country or network is observed (`coverage-score.md`) | in progress |
| Node groups and policies | static and dynamic groups, limits by policy | in progress |
| Throughput measurements | against platform anchors only, on nodes that opted in. The result shape is not in the protocol yet | in progress |
| End-to-end tests | full stack with real agents in an isolated network (`tests/e2e`) | in progress |
| Load tests | scenarios of `architecture/scalability.md` | in progress |
| Retention jobs | cleanup of PostgreSQL history according to `architecture/data-retention.md`, removal tool for one node's data | in progress |
| Key management | rotation tooling for the secret key, node key rotation with several identities per node | in progress |
| Supply chain | images pinned by digest, bill of materials per release, reproducible agent builds | in progress |
| Web hardening | Content-Security-Policy, `security.txt`, hostile string tests through every view | in progress |
| Design QA | every page against the design concept, both languages, keyboard and screen reader | in progress |

## Phase 5: Global Edge Ecosystem

Scale and reach beyond one region and one server. Nothing here is built, and that is a decision:
each item is expensive, and none is needed before the network has thousands of nodes. The
design keeps them possible (`architecture/scalability.md`, stage 3).

| Item | Scope | Status |
|---|---|---|
| Regional ingest | agent API endpoints in several regions that forward to the central bus | not started, by design |
| ClickHouse cluster | replication and sharding, migration from the single-instance schema | not started, by design |
| Scheduler partitioning | incremental runs and one partition per continent | not started, by design |
| Anchors at scale | platform-operated reference endpoints in many networks and exchanges | not started, by design |
| Shared state for the API role | replay cache and rate limits across processes and regions | not started, by design |
| Binary result encoding | second body format for result batches (ADR 0006) | not started, by design |
| Organizations | enterprise ownership of nodes, separate tenants, single sign-on | not started, by design |
| Product lines | the ideas in the next section | not started, by design |

## Long-term product ideas

The brief names eight ideas. The descriptions below are this document's reading of the names
and are to be corrected by the project lead. None of them is designed. What matters now is that
the architecture does not close the door on them. For each idea the table names the seam: the
place in today's design where it would attach.

| Idea | Reading | Seam that exists today | What would be new |
|---|---|---|---|
| Monitor | users watch their own services from the network and get alerts | targets with `approval_basis` `own_infrastructure` or `explicit_permission`, budgets per target, plans, notification rules per user, API keys | proof of ownership for a target, quotas per account, a tenant boundary in queries |
| Connect | measured connectivity between an organization's own sites | nodes with `ownership = 'enterprise'`, enrollment tokens bound to an organization, the `node_to_node` scheduler bucket, the latency matrix | private results that never enter public aggregates, organization scoped access |
| DNS | a DNS observatory: resolver comparison, DNSSEC state, how an answer differs by place | DNS module with typed parameters and transports, target categories for resolvers, roots, TLDs and authoritative servers, reference zones | per-zone views, checks on request for a name the user controls |
| Edge | reference endpoints and services operated by the platform close to users | `role = 'anchor'`, `ownership = 'platform'`, `targets.is_anchor`, the anchor profile | an anchor service of its own, operated on infrastructure the platform controls |
| Speed | bandwidth measurements | the throughput type and its limits, `LocalLimits.AllowThroughput`, anchors as the only allowed far end | the result shape, anchor capacity planning, a traffic budget that operators can trust |
| Intelligence | data products: reports, feeds, programmatic access to incidents and routing events | public API with keys, scopes and rate limits, the incident record with evidence, rollups down to one day without expiry | licensing of the data, service levels, bulk export |
| Enterprise | private deployments and private node fleets | `organizations`, `organization_members`, node groups and policies, roles, password-less accounts in the schema | single sign-on, tenant isolation, support processes |
| Research | data and experiments for researchers | daily rollups kept without limit, CSV export, campaigns, privacy aggregation | published data sets with a privacy review, a process for proposing measurement modules (ADR 0010) |

### The rule for all of them: community agents never carry other people's traffic

A community agent is a measurement instrument. It never becomes a VPN exit, a proxy, a relay, a
cache or a compute node. Whatever a future product needs in terms of forwarding or serving
traffic runs on infrastructure the platform or the customer operates, with separate software.

This rule is not a policy statement alone. The current design enforces it:

- The agent opens no listening port. Nothing can connect to it.
- There is no module that forwards anything. Modules send fixed kinds of probes and discard
  what comes back (ADR 0010).
- Measurements between nodes go to anchors, never to another community agent.
- The command vocabulary has six words, none of which carries an address or a payload.
- A new capability needs a signed agent release that every operator can inspect.

A product idea that would need to break one of these points is, by definition, not built on
community agents.

### Seams that must be kept open

Design choices that cost nothing today and would be expensive to retrofit:

1. **Ownership is a column, not an assumption.** `nodes.ownership`, `nodes.organization_id` and
   `targets.approval_basis` exist. New code must not assume that every node is a community node
   or that every result is public.
2. **Public output goes through one aggregation layer.** A future private result class is then
   a filter in one place (`api/privacy-aggregation.md`).
3. **Scheduler buckets are named.** A new product adds a bucket with its own budget instead of
   competing inside an existing one.
4. **Roles are separable** (ADR 0001). A product with a different load profile can get its own
   processes.
5. **The agent protocol is versioned per measurement type** (`config_version`). A new type or
   a new parameter version does not disturb old agents.
6. **Budgets exist at every level:** per task, per node, per target, per plan. A paying
   customer must never be able to buy their way past the limits that protect third parties.
