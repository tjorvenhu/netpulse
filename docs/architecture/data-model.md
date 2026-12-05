# Data model

Two databases, one rule: PostgreSQL holds everything that needs transactions (who, what, where,
which plan). ClickHouse holds everything that is appended in large numbers (what was measured).
Nothing is stored twice on purpose, except the enrichment columns that the ingest worker copies
into each measurement row.

Sources of truth are the migrations in `backend/migrations/postgres/` and
`backend/migrations/clickhouse/`. This document explains `postgres/0001_init.sql`,
`postgres/0008_community.sql` and `clickhouse/0001_init.sql` in detail. If it disagrees with a
migration, the migration is right. The other files add tables and columns that are described in
the document of their topic:

| File | Adds | Described in |
|---|---|---|
| `postgres/0002_core.sql` | state for controlled renames and for agents that do not pick up their plan | `overview.md`, this document (node identity) |
| `postgres/0003_scheduler.sql` | destination port of assignments and jobs, `registry_catalog_state` | `scheduler.md`, `../targets.md` |
| `postgres/0004_api.sql` | forced password change, last accepted TOTP step, indexes for sessions and the admin node list | `../api/authentication.md` |
| `postgres/0005_intelligence.sql` | `intelligence_baselines`, `intelligence_loop_state`, one open anomaly per fingerprint | `intelligence.md`, `incidents.md` |
| `postgres/0007_discovery.sql` | import hashes so that a sync keeps values an administrator changed | `../data-sources.md` |
| `postgres/0009_community_ext.sql` | `contributor_accounts`, `handle_quarantine`, `node_uptime_daily`, `coverage_firsts`, `community_runs` | `../community/` |
| `postgres/0010_trust.sql` | `node_trust_state`, kind of a `node_trust_scores` row | `../trust.md` |
| `postgres/0011_cleanup.sql` | indexes for the cleanup job | `data-retention.md` |
| `postgres/0012_component_health.sql` | `component_health` | `../operations/monitoring.md` |
| `postgres/0013_agent_updates.sql` | `agent_rollout_nodes` | `../security/security-concept.md` |
| `postgres/0014_node_key_rotation.sql` | `node_identities.replaced_by`, `node_key_rotations` | `components.md`, `../security/security-concept.md` |
| `postgres/0015_user_saved_views.sql` | `user_saved_views`, saved Explore views of website accounts | this document, `../api/contract.md` |
| `postgres/0016_data_rights.sql` | scheduled account deletion on `users`, `user_tokens.purpose` `step_up` and `cancel_deletion`, `measurement_erasures` | `../privacy.md`, `data-retention.md` |
| `postgres/0017_throughput_targets.sql` | target category `throughput` for the platform's throughput endpoints | `throughput.md` |
| `postgres/0018_passkeys_organizations.sql` | relying party and flags of `webauthn_credentials`, `webauthn_challenges`, `organization_invitations` | `../api/authentication.md`, `../api/organizations.md` |
| `postgres/0019_external_signals.sql` | `external_signals` (IODA, Cloudflare Radar) | `../data-sources.md` |
| `postgres/0020_ops_monitoring.sql` | `platform_problems`, platform problems with a beginning and an end (silent processes, mass offline, trust stop) | `../operations/monitoring.md`, `notifications.md` |
| `postgres/0022_trust_agent_starts.sql` | `node_agent_starts` (trust indicator I5) | `../trust.md` |
| `postgres/0024_routing_archive_positions.sql` | `routing_archive_positions`, the last RouteViews archive file read per collector | `routing.md` |
| `postgres/0026_local_node_token.sql` | `enrollment_tokens.purpose`: `local_node` marks the token of the built-in node, accepted on the internal agent listener only | `../security/security-concept.md`, `../operations/deployment.md` |
| `postgres/0027_operator_token_scope.sql` | `operator_tokens.scope`: `read` (default) or `write`, the MCP tools that change something | `../api/mcp.md`, `../security/security-concept.md` |
| `postgres/0028_source_credentials.sql` | `source_credentials`, credentials of external sources saved in the operations center, sealed (`value_enc`, bound to `<source>/<key>`). They win over the environment variable | `../data-sources.md`, `../security/security-concept.md` |
| `clickhouse/0002_core.sql` | `agg_node_target_1m` | this document, section ClickHouse |
| `clickhouse/0005_intelligence.sql` | `agg_perspective_1m` | this document, `intelligence.md` |
| `clickhouse/0006_routing.sql` | AS_SET flag, `routing_stats_in` | `routing.md` |
| `clickhouse/0007_throughput.sql` | `throughputs` | `throughput.md` |
| `clickhouse/0008_data_rights.sql` | index on the node id of `traceroutes` and `throughputs` for erasures | `../privacy.md` |
| `clickhouse/0011_snapshot_privacy.sql` | community node and operator counts in `coverage_snapshots` for the minimum group of replays | `../api/privacy-aggregation.md` |

PostgreSQL numbers 0006, 0021 and 0023 are not used, ClickHouse numbers 0003, 0004, 0009 and 0010 neither: they were reserved during parallel work. A new migration takes the number after the highest one, not a gap.

## Conventions

- Primary keys are UUIDv7, generated in the application (`uuid.NewV7`). They sort by creation time.
- All times are `timestamptz` in UTC.
- Enumerations are `text` with a `CHECK` constraint, not enum types. Adding a value is a plain
  migration.
- Secrets are stored as hashes (`*_hash`: SHA-256 of a random token) or sealed (`*_enc`:
  AES-256-GCM with a key derived from `NETPULSE_SECRET_KEY`). Plain secrets are never stored.
- Migrations are forward only. An applied file is never edited (ADR 0012).

## PostgreSQL

### Identity and access

```mermaid
erDiagram
  users ||--o{ sessions : opens
  users ||--o{ webauthn_credentials : registers
  users ||--o{ webauthn_challenges : answers
  users ||--o{ user_tokens : receives
  users ||--o{ api_keys : owns
  users ||--o{ operator_tokens : creates
  users ||--o{ organization_members : joins
  organizations ||--o{ organization_members : has
  organizations ||--o{ organization_invitations : invites
  organizations ||--o{ api_keys : owns
  users ||--o{ audit_logs : acts
  users ||--o{ user_saved_views : saves
  users {
    uuid id PK
    citext email UK
    text role
    text status
    text password_hash
    bytea totp_secret_enc
    timestamptz deleted_at
    timestamptz deletion_requested_at
    timestamptz deletion_scheduled_at
    boolean deletion_erase_measurements
    uuid_array deletion_paused_nodes
  }
  measurement_erasures {
    uuid id PK
    text kind
    uuid node_id
    uuid blocklist_id
    text origin
    text status
    text_array tables
    text_array tables_done
    timestamptz cutoff
    timestamptz next_attempt_at
  }
  users ||--o{ measurement_erasures : requests
  sessions {
    uuid id PK
    uuid user_id FK
    bytea token_hash UK
    text scope
    boolean mfa_verified
    timestamptz expires_at
    timestamptz revoked_at
  }
  api_keys {
    uuid id PK
    uuid user_id FK
    text prefix UK
    bytea key_hash UK
    int rate_limit_per_min
    timestamptz revoked_at
  }
  operator_tokens {
    uuid id PK
    uuid user_id FK
    text prefix UK
    bytea token_hash UK
    timestamptz expires_at
    timestamptz revoked_at
  }
  audit_logs {
    uuid id PK
    timestamptz at
    text actor_type
    uuid actor_id
    text action
    text entity_type
    text entity_id
    inet ip
  }
  user_saved_views {
    uuid id PK
    uuid user_id FK
    text scope
    text name
    jsonb query
    timestamptz updated_at
  }
  controller_keys {
    text key_id PK
    bytea public_key
    bytea private_key_enc
    boolean active
    timestamptz not_after
  }
  system_settings {
    text key PK
    jsonb value
  }
```

- `users.role` is one of `contributor`, `analyst`, `operator`, `administrator`,
  `super_administrator`. The role table is in `../api/contract.md`.
- `sessions.scope` is `web` or `admin`. An admin session is a separate login. `mfa_verified`
  becomes true only after the second factor was presented in that session.
- `audit_logs` has no foreign key to `users`. `actor_id` and `actor_label` survive the deletion
  of the account. That is intended: the log must stay readable. It also means the log holds
  personal data (see `../privacy.md`).
- `controller_keys` holds the Ed25519 keys that sign plans. The private key is sealed with the
  server secret. Losing this table means every agent must be re-pinned (see
  `../operations/backup-restore.md`).
- A requested account deletion (0016) sets `users.deletion_requested_at` and
  `deletion_scheduled_at` together (check `users_deletion_pair`); `deletion_erase_measurements`
  keeps the choice to erase the measurements too, `deletion_paused_nodes` the nodes paused by
  the request. `users.deleted_at` (0001) is a different thing and stays unset by it. `user_tokens.purpose` has two more
  values: `step_up` (a mailed confirmation code) and `cancel_deletion` (the link in the mail).
- `measurement_erasures` (0016) is a request to delete stored measurements from ClickHouse:
  `kind` `node` (with `node_id`, no foreign key, so the request outlives the node) or `network`
  (with the blocklist entry, its `scope_kind` and `scope_value`, and the matched `target_ids`
  and `cidrs`). `tables` lists what to clear, `tables_done` what is cleared, so a restart
  resumes. `cutoff` limits the deletion to rows up to that time (null: all rows). At most one
  open request per node and per network scope (partial unique indexes). Procedure:
  `../privacy.md`, "Deleting stored measurements".
- `user_saved_views` (0015) holds the saved views of website accounts
  (`/api/v1/me/saved-views`). `scope` is `explore` today, `query` is a JSON object of the tool's
  query parameters (keys checked per scope by the API, at most 8 KiB). At most 50 views per
  account, one name per account and scope without regard to case (unique index on
  `(user_id, scope, lower(name))`). The rows go with the account (`ON DELETE CASCADE`) and are in
  the account export (`website_saved_views`). The views of the operations center stay in
  `saved_views` (0001): they can be shared between operators, these never leave the account.
- `users.public_profile` and `users.public_handle` exist in 0001 but are not used. Public
  identity lives in `contributor_profiles` (0008).

### Nodes

```mermaid
erDiagram
  nodes ||--o{ node_identities : "authenticates with"
  nodes ||--o{ node_key_rotations : "rotated its key (0014)"
  nodes ||--o{ node_name_history : "was named"
  nodes ||--o{ node_locations : "was located"
  nodes ||--o{ node_networks : "was connected through"
  nodes ||--o{ node_events : logs
  nodes ||--o{ node_trust_scores : scored
  nodes ||--o| node_trust_state : "evaluated as (0010_trust.sql)"
  nodes ||--o{ node_claims : "can be claimed by"
  enrollment_tokens ||--o{ nodes : enrolled
  users ||--o{ nodes : owns
  organizations ||--o{ nodes : owns
  node_groups ||--o{ node_group_members : contains
  nodes ||--o{ node_group_members : "member of"
  node_groups ||--o{ node_policies : "applies to"
  nodes {
    uuid id PK
    text name UK
    text public_id UK
    text status
    text trust_level
    real trust_score
    uuid owner_user_id FK
    char country
    bigint asn
    inet ipv4
    inet ipv6
    text plan_version
    text plan_version_reported
    jsonb pending_commands
  }
  node_identities {
    uuid id PK
    uuid node_id FK
    bytea public_key UK
    text fingerprint
    timestamptz revoked_at
    uuid replaced_by FK
  }
  node_name_sequences {
    text country PK
    text location_code PK
    text network_type PK
    int next_seq
  }
  node_name_history {
    uuid id PK
    uuid node_id FK
    text name
    timestamptz valid_from
    timestamptz valid_to
    text reason
  }
  node_networks {
    uuid id PK
    uuid node_id FK
    timestamptz observed_at
    inet ip
    cidr prefix
    bigint asn
  }
  node_claims {
    uuid id PK
    uuid node_id FK
    bytea code_hash UK
    timestamptz expires_at
    uuid claimed_by FK
  }
```

The `nodes` row is wide on purpose. It holds the current state in five groups: lifecycle
(`status`, `health`, `trust_level`), current location, current network, agent facts, and sync
state. History goes to the side tables.

### Registry and targets

```mermaid
erDiagram
  providers ||--o{ autonomous_systems : operates
  providers ||--o{ infrastructure_entities : operates
  providers ||--o{ targets : operates
  providers ||--o{ external_status_events : publishes
  external_sources ||--o{ source_sync_runs : "synced in"
  external_sources ||--o{ infrastructure_entities : "is origin of"
  external_sources ||--o{ targets : "is origin of"
  infrastructure_entities ||--o{ infrastructure_entities : "parent of"
  infrastructure_entities ||--o{ targets : "measured through"
  targets ||--o{ target_reviews : "reviewed in"
  nodes ||--o{ targets : "anchor endpoint"
  infrastructure_entities {
    uuid id PK
    text kind
    citext slug
    uuid provider_id FK
    uuid parent_id FK
    text source_id FK
    boolean active
  }
  targets {
    uuid id PK
    citext slug UK
    text category
    text host
    uuid entity_id FK
    text status
    text approval_basis
    int max_requests_per_min
    int max_nodes
    int min_nodes
    boolean is_anchor
  }
  target_reviews {
    uuid id PK
    uuid target_id FK
    uuid reviewer_id FK
    text action
    text note
  }
  target_blocklist {
    uuid id PK
    text kind
    text value
    text origin
    timestamptz expires_at
  }
  external_sources {
    text id PK
    text license
    text commercial_use
    boolean enabled
  }
```

### Planning

```mermaid
erDiagram
  measurement_plans ||--o{ measurement_assignments : produces
  nodes ||--o{ measurement_assignments : executes
  targets ||--o{ measurement_assignments : "is measured by"
  scheduler_runs ||--o{ measurement_assignments : "last touched"
  measurement_campaigns ||--o{ measurement_jobs : contains
  nodes ||--o{ measurement_jobs : executes
  targets ||--o{ measurement_jobs : "is measured by"
  measurement_plans {
    uuid id PK
    text status
    text measurement_type
    jsonb params
    int interval_sec
    text bucket
    jsonb target_selector
    jsonb node_selector
    int nodes_per_target
    int min_distinct_asns
  }
  measurement_assignments {
    uuid id PK
    uuid node_id FK
    uuid target_id FK
    uuid plan_id FK
    smallint ip_version
    int interval_sec
    text bucket
    jsonb reasons
    boolean active
  }
  measurement_jobs {
    uuid id PK
    uuid campaign_id FK
    uuid node_id FK
    uuid target_id FK
    text status
    timestamptz not_before
    timestamptz not_after
    text idempotency_key UK
  }
  scheduler_runs {
    uuid id PK
    text trigger
    text status
    int assignments_total
    int rate_limited
  }
```

Three different things are called "plan". They must not be confused:

| Name | Where | What it is |
|---|---|---|
| measurement plan | `measurement_plans` | a template made by an operator: these targets, measured like this, by nodes like those |
| assignment | `measurement_assignments` | the scheduler's output: node X measures target Y for plan Z. Its `id` is the task ID on the agent |
| agent plan | `protocol.Plan`, not stored | the signed document one node receives: its active assignments as tasks, its jobs, limits and the blocklist |

### Intelligence and incidents

```mermaid
erDiagram
  incidents ||--o{ incident_events : "timeline"
  incidents ||--o{ incident_evidence : "supported by"
  incidents ||--o{ incident_entities : affects
  incidents ||--o{ anomalies : groups
  anomalies ||--o{ incident_evidence : "cited as"
  incidents {
    uuid id PK
    text public_id UK
    text category
    text status
    text severity
    real confidence
    text visibility
    text correlation_key
    timestamptz started_at
    timestamptz resolved_at
    jsonb analysis
  }
  anomalies {
    uuid id PK
    text kind
    text scope_type
    text scope_id
    text fingerprint
    float deviation
    int asns_affected
    text status
    uuid incident_id
  }
  incident_evidence {
    uuid id PK
    uuid incident_id FK
    uuid anomaly_id FK
    text kind
    text classification
  }
  incident_entities {
    uuid incident_id PK
    text entity_type PK
    text entity_id PK
    text role
  }
  routing_watchlist {
    uuid id PK
    cidr prefix UK
    text origin
  }
```

- `anomalies.incident_id` and `measurement_campaigns.incident_id` are plain columns without a
  foreign key. An anomaly or a campaign may outlive its incident.
- The unique index `incidents_open_key_idx` on `correlation_key` for open incidents is what
  prevents two open incidents for the same cause when two correlator instances race.
- `incident_evidence.classification` is `observation`, `hypothesis` or `confirmed`. The split is
  stored, not derived, so the user interface cannot blur it.

### Releases

```mermaid
erDiagram
  agent_releases ||--o{ agent_rollouts : "rolled out in"
  node_groups ||--o{ agent_rollouts : "limited to"
  agent_rollouts ||--o{ agent_rollout_nodes : "fetched by"
  nodes ||--o{ agent_rollout_nodes : fetched
  agent_releases {
    uuid id PK
    text version UK
    text channel
    int min_protocol
    jsonb manifest
    text manifest_signature
    text status
  }
  agent_rollouts {
    uuid id PK
    uuid release_id FK
    uuid group_id FK
    bool group_scoped
    text status
    int percent
    int max_failure_pct
    jsonb stats
  }
  agent_rollout_nodes {
    uuid rollout_id PK
    uuid node_id PK
    text state
    text error
  }
```

Every artifact in `manifest` carries its own manifest signed with the release key, which is not
the controller key and is not stored on the server (see `../security/security-concept.md`). The
server distributes manifests it cannot forge. `manifest_signature` is no longer used.

`agent_rollout_nodes` (migration `0013_agent_updates.sql`) has a row per node that fetched the
release of a rollout. Its state follows the agent's update reports: `fetched`, `staged`,
`updated`, `failed`. The counts go to `agent_rollouts.stats`. `group_scoped` keeps a rollout for
a deleted group from becoming a rollout to all nodes (`group_id` is set to NULL on delete).

### Notifications

```mermaid
erDiagram
  users ||--o{ notification_channels : owns
  users ||--o{ notification_rules : owns
  notification_channels ||--o{ notification_rules : "used by"
  notification_channels ||--o{ notification_deliveries : receives
  notification_rules ||--o{ notification_deliveries : triggers
  notification_channels {
    uuid id PK
    uuid owner_user_id FK
    text kind
    bytea config_enc
    timestamptz verified_at
  }
  notification_rules {
    uuid id PK
    uuid channel_id FK
    jsonb filter
    int cooldown_sec
    text digest
  }
  notification_deliveries {
    uuid id PK
    uuid channel_id FK
    uuid rule_id FK
    text dedup_key
    text status
    int attempts
  }
```

A channel with `owner_user_id IS NULL` is a platform channel. `UNIQUE (channel_id, dedup_key)`
makes a delivery idempotent across retries and across restarts of the `notify` role.

### Community

```mermaid
erDiagram
  users ||--o| contributor_profiles : "may publish"
  users ||--o| contributor_scores : "is scored"
  users ||--o{ contributor_stats_daily : "history"
  users ||--o{ contributor_achievements : holds
  users ||--o{ coverage_pledges : makes
  users ||--o{ abuse_reports : handles
  nodes ||--o| node_contributions : "contributes"
  coverage_needs ||--o{ coverage_pledges : "pledged for"
  nodes ||--o{ contributor_achievements : "earned with"
  contributor_profiles {
    uuid user_id PK
    citext handle UK
    boolean is_public
    boolean on_leaderboard
    boolean show_countries
    boolean show_networks
    boolean show_since
    int member_number UK
    boolean hidden_by_admin
  }
  contributor_scores {
    uuid user_id PK
    real score
    jsonb components
    int perspectives
    int rank_overall
    boolean eligible
  }
  node_contributions {
    uuid node_id PK
    uuid owner_user_id FK
    real uptime_30d
    real rarity
    text perspective_key
    boolean is_representative
    boolean counted
  }
  contributor_achievements {
    uuid id PK
    uuid user_id FK
    text achievement_key
    smallint grade
    text origin
    timestamptz revoked_at
  }
  coverage_needs {
    uuid id PK
    text scope_type
    text scope_key UK
    smallint priority
    text level
    text status
  }
  coverage_pledges {
    uuid id PK
    uuid user_id FK
    uuid need_id FK
    text status
  }
  community_events {
    uuid id PK
    text kind
    uuid user_id FK
    boolean public
  }
  reserved_handles {
    citext handle PK
    text reason
  }
```

- `contributor_profiles` exists only for accounts that created a profile. Every publication
  switch defaults to the private choice, except `show_since`, which only matters once the profile
  is public.
- `contributor_scores`, `contributor_stats_daily` and `node_contributions` are derived data. The
  community package recomputes them from `nodes`, `node_trust_scores`, `agg_node_1h` and
  `node_metrics`. They can be deleted and rebuilt, except for history older than the ClickHouse
  retention.
- `node_contributions.counted` is false while a node is pending, quarantined or younger than
  `community.min_node_age_days`. `not_counted_reason` says which.
- Achievement definitions live in code. The table only records who holds what. A revoked award
  keeps its row.
- `coverage_needs` rows are updated in place so that IDs stay stable for links and pledges.
- `abuse_reports` and `saved_views` come from 0001 and belong to the same area.

## Invariants

These rules are not all enforced by constraints. Code that writes these tables must keep them.

### Node identity, name and address are three different things

| | Column | Changes | Meaning |
|---|---|---|---|
| Identity | `nodes.id`, `node_identities.public_key` | never | who the node is. The key pair proves it |
| Name | `nodes.name` | on a controlled relocation or network type change | where and what the node is, for humans |
| Address | `nodes.ipv4`, `nodes.ipv6` | any time | where requests came from last |

1. A request is attributed to a node by its signature, never by its source address.
2. An address change never creates a node. It updates `nodes.ipv4` or `nodes.ipv6`, appends to
   `node_networks`, and may change the ASN.
3. A relocation renames the node only after the new location was stable for the debounce time.
   The old name gets `valid_to` in `node_name_history`, the new name a new row. `nodes.id` and
   `public_id` stay.
4. A name is never reused. The running number comes from one atomic statement:
   `INSERT INTO node_name_sequences ... ON CONFLICT (country, location_code, network_type) DO UPDATE SET next_seq = node_name_sequences.next_seq + 1 RETURNING next_seq - 1`.
   Two concurrent enrollments cannot get the same number.
5. One node can have several rows in `node_identities` over time. Enrollment writes one identity
   for a new node. A key rotation (`POST /agent/v1/rotate-key`, migration 0014) adds the new
   identity and revokes the old one with `revoked_reason = 'rotated'` and `replaced_by` pointing
   to the new row, and writes a row to `node_key_rotations` (old and new fingerprint, agent
   version, time). A revoked identity keeps its row.
   `public_key` is unique across all nodes.
6. `public_id` is the only node identifier that may leave the platform, and only to the node's
   owner or in aggregated form. It must not be derivable from `id`, `name` or the key.

### Entity versus target

1. An `infrastructure_entities` row says that something exists. It carries no permission to
   measure it.
2. A `targets` row is a measurable endpoint. It carries `host`, protocols, ports, budgets and the
   approval.
3. One entity can have zero, one or many targets. A target can exist without an entity.
4. Only targets with `status = 'approved' AND enabled` enter an assignment.
5. Every approved target has a non-empty `approval_basis` and a `target_reviews` row with action
   `approved`. The `CHECK` constraint allows an empty basis because pending rows have none. The
   review code enforces the rule.

### Approval states

Targets:

| From | To | By |
|---|---|---|
| (new) | `pending_review` | discovery connector, contributor submission, operator |
| `pending_review` | `approved` or `rejected` | operator and above (`targets.review`) |
| `approved` | `disabled` | operator, or automatic after failed validation |
| `disabled` | `approved` | operator |
| any | `opted_out` | operator handling an opt-out. Final for automatic processes: no connector may set it back |

Nodes:

| Field | Values | Set by |
|---|---|---|
| `status` | `pending`, `online`, `degraded`, `offline`, `maintenance`, `updating`, `quarantined`, `revoked`, `retired` | controller state machine and node actions |
| `trust_level` | `pending`, `trusted`, `reduced`, `quarantined`, `revoked` | trust engine and node actions (`../trust.md`) |

`status` says whether the node works. `trust_level` says how much its data counts. A node can be
`online` and `pending` at the same time: it runs reference measurements while it is validated.
`revoked` and `retired` are final.

### Plan version token

1. `nodes.plan_version` is what the controller wants the node to run. `plan_version_reported` is
   what the agent said it runs in its last heartbeat. The node is in sync when they are equal.
2. The token is opaque. The agent only compares it for equality.
3. Everything that changes what a node may do must change the token in the same transaction:
   assignments, jobs, limits from policies, pause state, and the blocklist.
4. A blocklist change bumps the token of every node. That is the mechanism behind opt-out
   (`../security/abuse-and-opt-out.md`).
5. The signed plan carries the same token in `Plan.Version`, together with `NodeID`, `IssuedAt`
   and `ExpiresAt`. An agent refuses a plan for another node and stops measuring after
   `ExpiresAt` (at most 6 hours after `IssuedAt`).

### Pending commands outbox

1. `nodes.pending_commands` is a JSON array of `protocol.Command` (`id`, `type`, `reason`).
2. A command is appended in the same transaction as the state change that causes it. Example:
   quarantine sets `status`, writes `node_events`, writes `audit_logs`, and appends a
   `refresh_plan` command, all or nothing.
3. Every heartbeat response carries all pending commands. The agent applies them and reports
   their IDs in `acked_commands` with the next heartbeat. Only then are they removed.
4. Delivery is at least once. The command vocabulary is closed and every command is idempotent:
   `pause`, `resume`, `emergency_stop`, `refresh_plan`, `report_capabilities`, `revoked`.
5. Appending and removing must be atomic against concurrent heartbeats. Use one `UPDATE` with a
   JSONB expression or `SELECT ... FOR UPDATE`, never read, modify in memory and write back
   without a lock.

## ClickHouse

### Tables

| Table | Engine | Partition | Sort key | TTL | Content |
|---|---|---|---|---|---|
| `measurements` | MergeTree | day of `started_at` | `(target_id, type, node_id, started_at)` | 7 days | one row per result, all types in one wide table |
| `traceroutes` | MergeTree | day of `started_at` | `(target_id, node_id, started_at)` | 30 days | one row per path with nested hops |
| `node_metrics` | MergeTree | day of `at` | `(node_id, at)` | 30 days | one row per heartbeat |
| `agg_1m` | AggregatingMergeTree | day | `(target_id, type, ip_version, node_country, node_asn, bucket)` | 30 days | rollup per minute |
| `agg_5m` | AggregatingMergeTree | month | same | 90 days | rollup per 5 minutes |
| `agg_1h` | AggregatingMergeTree | month | same | 730 days | rollup per hour |
| `agg_1d` | AggregatingMergeTree | year | same | none | rollup per day |
| `agg_node_1h` | AggregatingMergeTree | month | `(node_id, type, bucket)` | 730 days | per node, for node pages, trust and contributor statistics |
| `agg_global_1m` | AggregatingMergeTree | month | `(type, bucket)` | 400 days | platform throughput, by `received_at` |
| `routing_events` | MergeTree | day | `(prefix, at)` | 7 days | raw BGP updates |
| `routing_stats_1m` | AggregatingMergeTree | month | `(collector, ip_version, bucket)` | 730 days | announcements and withdrawals per minute |
| `routing_notable` | MergeTree | month | `(at, kind, prefix)` | none | notable routing events |
| `coverage_snapshots` | MergeTree | month | `(country, network_type, at)` | 1825 days | state of the measurement network every 5 minutes |
| `incident_snapshots` | MergeTree | month | `(incident_id, at)` | none | incident state over time, for replay |
| `agg_node_target_1m` (0002) | SummingMergeTree | day | `(bucket, target_id, node_id)` | 2 days | success counts per node and target, by `received_at`, for the node state machine |
| `agg_perspective_1m` (0005) | AggregatingMergeTree | day | `(bucket, target_id, type, ip_version, node_id, node_country, node_asn)` | 3 days | per node perspective, with low-quality rows counted apart, for the detectors |
| `throughputs` (0007) | MergeTree | month of `started_at` | `(direction, node_country, node_asn, started_at, node_id)` | 400 days | one row per throughput result: direction, bytes, Mbit/s (null on failure), handshake times, retransmits, node country, ASN, network type, trust, quality (`throughput.md`) |

Every rollup on measurements has its own materialized view that reads from `measurements`. No
rollup is built from another rollup. An insert into `measurements` therefore feeds eight views.

### Why these keys

The sort key decides which queries are cheap. The partition key decides how cheaply old data is
dropped.

| Query pattern | Table | Why it is cheap |
|---|---|---|
| Time series of one target and type (target page, resolver table) | `agg_*` | `target_id, type` is the key prefix. The rows of one series sit together and end with `bucket` |
| One target split by IP version, country or network | `agg_*` | the split columns follow in the key, so the read stays in the target's range |
| Last results of one node for one target (assignment detail) | `measurements` | `(target_id, type, node_id, started_at)` |
| All recent results of one node (node page, admin live view) | `measurements` | not a key prefix. The bloom filter index `idx_node` skips granules. For anything longer than hours use `agg_node_1h` |
| Is this result ID already stored (deduplication check) | `measurements` | bloom filter index `idx_result`, limited to the day partitions the result can be in |
| Statistics of one node over 30 days (trust, contributor dashboard) | `agg_node_1h` | `node_id` is the key prefix |
| Measurements per second, per day (overview) | `agg_global_1m` | tiny table, key `(type, bucket)` |
| History of one prefix | `routing_events` | key `(prefix, at)` |
| Drop data older than the retention | all | TTL by day or month partition. Whole parts expire together |

Known weak spot: a query by country or by ASN across all targets (country page, network page) is
not a key prefix in the rollups. It reads the whole time range. At the first stage that is small.
`scalability.md` lists the mitigation (a second rollup or a projection keyed by country).

Daily partitions on tables with a TTL in days mean that a part expires as a whole. The table
setting `ttl_only_drop_parts = 1` makes ClickHouse drop such parts instead of rewriting them. It
is not set in 0001. Setting it is recommended and is a one-line additive migration
(`ALTER TABLE ... MODIFY SETTING ttl_only_drop_parts = 1`, checked against ClickHouse 26.8).

### Querying AggregatingMergeTree states

The rollup columns hold aggregation states, not numbers. Read them with the `-Merge` form of the
function that wrote them, and always `GROUP BY` what you want to see. The statements below were
run against ClickHouse 26.8 with the 0001 schema.

| Column | Written with | Read with |
|---|---|---|
| `total` | `countState()` | `countMerge(total)` |
| `ok` | `countIfState(success)` | `countIfMerge(ok)` |
| `latency` | `quantilesTDigestState(0.5, 0.9, 0.95, 0.99)(latency_ms)` | `quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency)` returns an array of four values |
| `latency_sum`, `latency_count` | `sumState`, `countState` | `sumMerge(latency_sum) / countMerge(latency_count)` for the mean |
| `loss` | `avgState(loss_pct)` | `avgMerge(loss)` |
| `nodes` | `uniqState(node_id)` | `uniqMerge(nodes)` |
| `errors` | `sumMapState([error_class], [1])` | `sumMapMerge(errors)` returns keys and counts |

```sql
SELECT
    bucket,
    countMerge(total)                                             AS measurements,
    countIfMerge(ok) / countMerge(total)                          AS availability,
    quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency)[1]       AS p50_ms,
    quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(latency)[3]       AS p95_ms,
    uniqMerge(nodes)                                              AS nodes_reporting
FROM agg_5m
WHERE target_id = {target:UUID} AND type = 'dns' AND bucket >= now() - INTERVAL 24 HOUR
GROUP BY bucket
ORDER BY bucket
```

Three rules that are easy to get wrong:

1. The parameters of `quantilesTDigestMerge` must be exactly those of the state:
   `(0.5, 0.9, 0.95, 0.99)` for `agg_1m` to `agg_1d`, `(0.5, 0.95)` for `agg_node_1h`. A
   different list fails with `ILLEGAL_TYPE_OF_ARGUMENT`. Pick the value by array index. The
   example in the comment of `0001_init.sql` (`quantilesTDigestMerge(0.5, 0.95)(latency)`) does
   not run against `agg_1m`.
2. Do not give a result the name of a state column. `countMerge(total) AS total` makes the next
   use of `total` in the same query refer to the number, and the query fails. Use another alias.
3. Never read a state column without `-Merge` and `GROUP BY`. Before a merge, one key can have
   several rows. A plain `SELECT` returns partial states.

Honesty rules in the rollups:

- The latency and loss states take `Nullable` input. A failed measurement has `latency_ms = NULL`
  and is skipped. A failure never counts as 0 ms.
- A bucket without rows is absent. The API returns `null` for it, not 0.
- `uniqMerge(nodes)` is an estimate, exact enough for small counts.
- The rollups `agg_1m` to `agg_1d` only contain rows with `quality >= 50`. `agg_node_1h` and
  `agg_global_1m` contain all rows. That is intended: a node under validation must still be
  visible to the trust engine and to its owner.

### Timestamps

A measurement passes five points in time. Four are stored per row. One exists only on the wire.

| Name | Meaning | Clock | Stored |
|---|---|---|---|
| `scheduled_at` | when the run was due | agent | `measurements.scheduled_at` |
| `started_at` | when the module started | agent, corrected by the node's known clock offset during ingestion | `measurements.started_at`, partition and TTL column |
| `sent_at` | when the agent sent the batch | agent | not stored. `ResultBatch.SentAt`, used with `received_at` to estimate the clock offset and the buffering delay |
| `received_at` | when the API accepted the batch | controller | `measurements.received_at`, `traceroutes.received_at` |
| `processed_at` | when the ingest worker wrote the row | controller | `measurements.processed_at`, default `now64(3)` |

What the differences mean:

| Difference | Reads as |
|---|---|
| `started_at - scheduled_at` | scheduling delay on the node: overload or a local limit |
| `received_at - started_at` | buffering on the node plus the upload interval. Large after a controller outage |
| `processed_at - received_at` | ingest lag: the queue between API and ClickHouse |

Results older than 24 hours or more than 2 minutes in the future (after offset correction) are
rejected at the API. All rollups bucket by `started_at`, so late results land in the bucket they
belong to. `agg_global_1m` buckets by `received_at`, because it answers "what is the platform
doing right now".

The end of a measurement is not stored. It is `started_at + duration_ms`.

### The quality column

`measurements.quality` is 0 to 100, default 100. The ingest worker lowers it for clock drift, low
node trust and late arrival. Rows are always stored. Rows below 50 are left out of the public
rollups by the `WHERE quality >= 50` of the materialized views. The trust part of the value is
defined in `../trust.md`, the rest in `data-quality.md`.

Because the filter sits in the materialized views, it is applied at insert time. Changing the
quality of a row later does not change the rollups. A node that is quarantined today keeps the
rollup contribution it made yesterday. Removing it would need a rebuild of the affected rollup
partitions from raw data, which is only possible within the raw retention (7 days).

### Enrichment columns

`node_country`, `node_continent`, `node_region`, `node_asn`, `node_network_type`,
`node_ownership`, `node_trust`, `target_category`, `target_provider`, `target_country` and
`bucket` are copied into each row by the ingest worker as of processing time. They make the
measurement self-contained: a node that moves later does not rewrite history. They also mean
that ClickHouse never needs a join with PostgreSQL.

`resolved_ip` is the address of the target, not of the node. No column in ClickHouse holds a
node address. `traceroutes.hops.addr` holds router addresses on the path, and the first hops of
a residential node are inside its provider's network (see `../privacy.md`). Agents do not report
hop addresses that are not global (`TracerouteHop.masked` carries their class instead). Such a
hop has an empty `hops.addr` with its replies and round trip time, and counts as AS 0 in
`as_path`, as before.
