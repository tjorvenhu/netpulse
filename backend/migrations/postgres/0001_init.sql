-- NetPulse control plane schema (PostgreSQL 17+).
-- Conventions: UUID primary keys (uuidv7 generated in the application),
-- timestamptz in UTC, snake_case, text + CHECK instead of enum types so that
-- adding a value is a plain migration. Measurement data lives in ClickHouse.

CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- ---------------------------------------------------------------------------
-- Identity and access
-- ---------------------------------------------------------------------------

CREATE TABLE users (
  id              uuid PRIMARY KEY,
  email           citext NOT NULL UNIQUE,
  display_name    text NOT NULL DEFAULT '',
  password_hash   text,                         -- argon2id, NULL for OIDC/passkey-only accounts
  role            text NOT NULL DEFAULT 'contributor'
                  CHECK (role IN ('contributor','analyst','operator','administrator','super_administrator')),
  status          text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled','pending_verification')),
  email_verified_at timestamptz,
  totp_secret_enc bytea,                        -- encrypted with the server secret key
  totp_enabled_at timestamptz,
  recovery_codes_hash text[] NOT NULL DEFAULT '{}',
  locale          text NOT NULL DEFAULT 'en',
  public_profile  boolean NOT NULL DEFAULT false,
  public_handle   citext UNIQUE,
  last_login_at   timestamptz,
  failed_logins   integer NOT NULL DEFAULT 0,
  locked_until    timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  deleted_at      timestamptz
);

CREATE TABLE sessions (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  token_hash    bytea NOT NULL UNIQUE,          -- SHA-256 of the session token
  scope         text NOT NULL DEFAULT 'web' CHECK (scope IN ('web','admin')),
  mfa_verified  boolean NOT NULL DEFAULT false,
  ip            inet,
  user_agent    text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_seen_at  timestamptz NOT NULL DEFAULT now(),
  expires_at    timestamptz NOT NULL,
  revoked_at    timestamptz
);
CREATE INDEX sessions_user_idx ON sessions (user_id) WHERE revoked_at IS NULL;

CREATE TABLE webauthn_credentials (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  credential_id bytea NOT NULL UNIQUE,
  public_key    bytea NOT NULL,
  sign_count    bigint NOT NULL DEFAULT 0,
  transports    text[] NOT NULL DEFAULT '{}',
  name          text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_used_at  timestamptz
);

CREATE TABLE user_tokens (                      -- email verification, password reset
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose     text NOT NULL CHECK (purpose IN ('verify_email','reset_password')),
  token_hash  bytea NOT NULL UNIQUE,
  expires_at  timestamptz NOT NULL,
  used_at     timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE organizations (
  id          uuid PRIMARY KEY,
  slug        citext NOT NULL UNIQUE,
  name        text NOT NULL,
  kind        text NOT NULL DEFAULT 'community' CHECK (kind IN ('platform','community','enterprise')),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE organization_members (
  organization_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role            text NOT NULL DEFAULT 'member' CHECK (role IN ('owner','admin','member')),
  created_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (organization_id, user_id)
);

CREATE TABLE api_keys (
  id            uuid PRIMARY KEY,
  user_id       uuid REFERENCES users(id) ON DELETE CASCADE,
  organization_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
  name          text NOT NULL,
  prefix        text NOT NULL UNIQUE,           -- first characters, shown in the UI
  key_hash      bytea NOT NULL UNIQUE,          -- SHA-256 of the full key
  scopes        text[] NOT NULL DEFAULT '{read}',
  rate_limit_per_min integer NOT NULL DEFAULT 120,
  last_used_at  timestamptz,
  expires_at    timestamptz,
  revoked_at    timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_logs (
  id          uuid PRIMARY KEY,
  at          timestamptz NOT NULL DEFAULT now(),
  actor_type  text NOT NULL CHECK (actor_type IN ('user','api_key','system','node')),
  actor_id    uuid,
  actor_label text NOT NULL DEFAULT '',
  action      text NOT NULL,                    -- e.g. node.quarantine, target.approve
  entity_type text NOT NULL DEFAULT '',
  entity_id   text NOT NULL DEFAULT '',
  ip          inet,
  details     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_logs_at_idx ON audit_logs (at DESC);
CREATE INDEX audit_logs_entity_idx ON audit_logs (entity_type, entity_id, at DESC);
CREATE INDEX audit_logs_actor_idx ON audit_logs (actor_id, at DESC);

CREATE TABLE system_settings (
  key         text PRIMARY KEY,
  value       jsonb NOT NULL,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE controller_keys (                  -- plan signing keys
  key_id        text PRIMARY KEY,
  public_key    bytea NOT NULL,
  private_key_enc bytea NOT NULL,               -- encrypted with the server secret key
  active        boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now(),
  not_after     timestamptz
);

-- ---------------------------------------------------------------------------
-- Reference data: networks and providers
-- ---------------------------------------------------------------------------

CREATE TABLE providers (
  id            uuid PRIMARY KEY,
  slug          citext NOT NULL UNIQUE,
  name          text NOT NULL,
  kind          text NOT NULL DEFAULT 'other'
                CHECK (kind IN ('isp','cloud','cdn','dns','hosting','transit','ixp_operator','content','research','other')),
  website       text NOT NULL DEFAULT '',
  status_page_url text NOT NULL DEFAULT '',
  status_api_url  text NOT NULL DEFAULT '',
  status_api_kind text NOT NULL DEFAULT '',     -- statuspage_io, instatus, custom, ''
  country       char(2),
  source        text NOT NULL DEFAULT 'seed',
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE autonomous_systems (
  asn           bigint PRIMARY KEY,
  name          text NOT NULL DEFAULT '',
  org_name      text NOT NULL DEFAULT '',
  country       char(2),
  rir           text NOT NULL DEFAULT '',
  network_type  text NOT NULL DEFAULT 'UNK' CHECK (network_type IN ('DC','RES','MOB','ENT','EDU','UNK')),
  network_type_source text NOT NULL DEFAULT '', -- peeringdb, heuristic, manual
  peeringdb_id  integer,
  peeringdb_info_type text NOT NULL DEFAULT '',
  provider_id   uuid REFERENCES providers(id) ON DELETE SET NULL,
  website       text NOT NULL DEFAULT '',
  prefixes_v4   integer,
  prefixes_v6   integer,
  source        text NOT NULL DEFAULT '',
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX autonomous_systems_name_trgm ON autonomous_systems USING gin (name gin_trgm_ops);

-- ---------------------------------------------------------------------------
-- Nodes
-- ---------------------------------------------------------------------------

CREATE TABLE enrollment_tokens (
  id            uuid PRIMARY KEY,
  token_hash    bytea NOT NULL UNIQUE,
  label         text NOT NULL DEFAULT '',
  organization_id uuid REFERENCES organizations(id) ON DELETE CASCADE,
  owner_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
  ownership     text NOT NULL DEFAULT 'platform' CHECK (ownership IN ('platform','community','enterprise')),
  auto_approve  boolean NOT NULL DEFAULT true,
  is_anchor     boolean NOT NULL DEFAULT false,
  default_tags  text[] NOT NULL DEFAULT '{}',
  max_uses      integer,
  uses          integer NOT NULL DEFAULT 0,
  expires_at    timestamptz,
  revoked_at    timestamptz,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE nodes (
  id              uuid PRIMARY KEY,             -- immutable internal identity
  name            text NOT NULL UNIQUE,         -- automatic name, e.g. DE-FRA-DC-001
  display_name    text NOT NULL DEFAULT '',     -- optional operator-chosen name
  public_id       text NOT NULL UNIQUE,         -- anonymized public identifier
  status          text NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending','online','degraded','offline','maintenance','updating','quarantined','revoked','retired')),
  status_reason   text NOT NULL DEFAULT '',
  status_changed_at timestamptz NOT NULL DEFAULT now(),
  health          text NOT NULL DEFAULT 'unknown'  -- finer-grained than status
                  CHECK (health IN ('ok','measurements_failing','overloaded','stale_config','suspicious','unknown')),

  ownership       text NOT NULL DEFAULT 'community' CHECK (ownership IN ('platform','community','enterprise')),
  owner_user_id   uuid REFERENCES users(id) ON DELETE SET NULL,
  organization_id uuid REFERENCES organizations(id) ON DELETE SET NULL,
  enrollment_token_id uuid REFERENCES enrollment_tokens(id) ON DELETE SET NULL,
  role            text NOT NULL DEFAULT 'probe' CHECK (role IN ('probe','anchor')),
  trust_level     text NOT NULL DEFAULT 'pending' CHECK (trust_level IN ('pending','trusted','reduced','quarantined','revoked')),
  trust_score     real NOT NULL DEFAULT 0,      -- 0..100, see docs/trust.md
  public_visibility text NOT NULL DEFAULT 'aggregate' CHECK (public_visibility IN ('aggregate','hidden')),
  tags            text[] NOT NULL DEFAULT '{}',

  -- Current location (history in node_locations).
  country         char(2),
  continent       char(2),
  region_code     text NOT NULL DEFAULT '',     -- ISO 3166-2 subdivision without country prefix
  region_name     text NOT NULL DEFAULT '',
  city            text NOT NULL DEFAULT '',
  location_code   text NOT NULL DEFAULT 'UNK',  -- naming component, e.g. FRA
  latitude        double precision,
  longitude       double precision,
  geo_accuracy_km integer,
  geo_confidence  real NOT NULL DEFAULT 0,      -- 0..1
  geo_source      text NOT NULL DEFAULT '',
  geo_updated_at  timestamptz,
  location_override boolean NOT NULL DEFAULT false, -- operator corrected the location
  timezone        text NOT NULL DEFAULT '',

  -- Current network (history in node_networks).
  network_type    text NOT NULL DEFAULT 'UNK' CHECK (network_type IN ('DC','RES','MOB','ENT','EDU','UNK')),
  asn             bigint,
  as_name         text NOT NULL DEFAULT '',
  isp             text NOT NULL DEFAULT '',
  ipv4            inet,                         -- last seen public source address, never public
  ipv6            inet,
  prefix_v4       cidr,
  prefix_v6       cidr,
  has_ipv4        boolean NOT NULL DEFAULT false,
  has_ipv6        boolean NOT NULL DEFAULT false,

  -- Agent.
  agent_version   text NOT NULL DEFAULT '',
  agent_os        text NOT NULL DEFAULT '',
  agent_os_family text NOT NULL DEFAULT '',
  agent_arch      text NOT NULL DEFAULT '',
  agent_runtime   text NOT NULL DEFAULT '',
  agent_channel   text NOT NULL DEFAULT 'stable',
  agent_auto_update boolean NOT NULL DEFAULT false,
  profile         text NOT NULL DEFAULT 'balanced' CHECK (profile IN ('minimal','balanced','high_performance','anchor','custom')),
  protocol_version integer NOT NULL DEFAULT 1,
  capabilities    jsonb NOT NULL DEFAULT '{}',  -- protocol.Capabilities
  capabilities_hash text NOT NULL DEFAULT '',
  local_limits    jsonb NOT NULL DEFAULT '{}',  -- protocol.LocalLimits
  agent_state     text NOT NULL DEFAULT '',
  last_metrics    jsonb NOT NULL DEFAULT '{}',  -- protocol.NodeMetrics of the last heartbeat
  clock_offset_ms bigint,

  -- Sync state.
  plan_version          text NOT NULL DEFAULT '',  -- version the controller wants
  plan_version_reported text NOT NULL DEFAULT '',  -- version the agent runs
  plan_generated_at     timestamptz,
  paused                boolean NOT NULL DEFAULT false,
  paused_reason         text NOT NULL DEFAULT '',
  pending_commands      jsonb NOT NULL DEFAULT '[]', -- []protocol.Command not yet acknowledged

  registered_at   timestamptz NOT NULL DEFAULT now(),
  approved_at     timestamptz,
  first_result_at timestamptz,
  last_heartbeat_at timestamptz,
  last_result_at  timestamptz,
  last_ip_change_at timestamptz,
  online_since    timestamptz,
  retired_at      timestamptz,
  updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX nodes_status_idx ON nodes (status);
CREATE INDEX nodes_country_idx ON nodes (country);
CREATE INDEX nodes_asn_idx ON nodes (asn);
CREATE INDEX nodes_owner_idx ON nodes (owner_user_id);
CREATE INDEX nodes_heartbeat_idx ON nodes (last_heartbeat_at);
CREATE INDEX nodes_tags_idx ON nodes USING gin (tags);
CREATE INDEX nodes_search_trgm ON nodes USING gin ((name || ' ' || display_name || ' ' || as_name || ' ' || city) gin_trgm_ops);

CREATE TABLE node_identities (
  id            uuid PRIMARY KEY,
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  public_key    bytea NOT NULL UNIQUE,          -- Ed25519, 32 bytes
  fingerprint   text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_used_at  timestamptz,
  revoked_at    timestamptz,
  revoked_reason text NOT NULL DEFAULT ''
);
CREATE INDEX node_identities_node_idx ON node_identities (node_id);

-- Race-free allocation of the running number in node names:
-- INSERT ... ON CONFLICT (country, location_code, network_type)
--   DO UPDATE SET next_seq = node_name_sequences.next_seq + 1 RETURNING next_seq - 1
CREATE TABLE node_name_sequences (
  country       text NOT NULL,
  location_code text NOT NULL,
  network_type  text NOT NULL,
  next_seq      integer NOT NULL DEFAULT 2,
  PRIMARY KEY (country, location_code, network_type)
);

CREATE TABLE node_name_history (
  id          uuid PRIMARY KEY,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  name        text NOT NULL,
  valid_from  timestamptz NOT NULL,
  valid_to    timestamptz,
  reason      text NOT NULL DEFAULT ''          -- registered, location_change, network_change, manual
);
CREATE INDEX node_name_history_node_idx ON node_name_history (node_id, valid_from DESC);
CREATE INDEX node_name_history_name_idx ON node_name_history (name);

CREATE TABLE node_locations (
  id            uuid PRIMARY KEY,
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  observed_at   timestamptz NOT NULL DEFAULT now(),
  country       char(2),
  continent     char(2),
  region_code   text NOT NULL DEFAULT '',
  region_name   text NOT NULL DEFAULT '',
  city          text NOT NULL DEFAULT '',
  latitude      double precision,
  longitude     double precision,
  accuracy_km   integer,
  confidence    real NOT NULL DEFAULT 0,
  source        text NOT NULL DEFAULT '',       -- dbip, maxmind, ipinfo, ripestat, operator
  timezone      text NOT NULL DEFAULT ''
);
CREATE INDEX node_locations_node_idx ON node_locations (node_id, observed_at DESC);

CREATE TABLE node_networks (
  id            uuid PRIMARY KEY,
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  observed_at   timestamptz NOT NULL DEFAULT now(),
  ip_version    smallint NOT NULL CHECK (ip_version IN (4,6)),
  ip            inet NOT NULL,
  prefix        cidr,
  asn           bigint,
  as_name       text NOT NULL DEFAULT '',
  isp           text NOT NULL DEFAULT '',
  network_type  text NOT NULL DEFAULT 'UNK',
  source        text NOT NULL DEFAULT ''
);
CREATE INDEX node_networks_node_idx ON node_networks (node_id, observed_at DESC);

CREATE TABLE node_events (
  id          uuid PRIMARY KEY,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  at          timestamptz NOT NULL DEFAULT now(),
  kind        text NOT NULL,   -- registered, status_change, network_change, location_change, renamed,
                               -- config_change, capabilities_change, update, security, admin_action, claim
  severity    text NOT NULL DEFAULT 'info' CHECK (severity IN ('info','warning','critical')),
  message     text NOT NULL DEFAULT '',
  details     jsonb NOT NULL DEFAULT '{}',
  actor_user_id uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX node_events_node_idx ON node_events (node_id, at DESC);
CREATE INDEX node_events_at_idx ON node_events (at DESC);

CREATE TABLE node_trust_scores (
  id          uuid PRIMARY KEY,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  computed_at timestamptz NOT NULL DEFAULT now(),
  score       real NOT NULL,
  level       text NOT NULL,
  components  jsonb NOT NULL DEFAULT '{}'       -- per-factor scores, see docs/trust.md
);
CREATE INDEX node_trust_scores_node_idx ON node_trust_scores (node_id, computed_at DESC);

CREATE TABLE node_claims (
  id          uuid PRIMARY KEY,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  code_hash   bytea NOT NULL UNIQUE,            -- SHA-256 of the one-time claim code
  expires_at  timestamptz NOT NULL,
  claimed_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  claimed_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX node_claims_node_idx ON node_claims (node_id);

CREATE TABLE node_groups (
  id          uuid PRIMARY KEY,
  slug        citext NOT NULL UNIQUE,
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  kind        text NOT NULL DEFAULT 'static' CHECK (kind IN ('static','dynamic')),
  -- Dynamic groups: rule tree, e.g.
  -- {"all":[{"field":"country","op":"in","value":["DE","AT"]},{"field":"network_type","op":"eq","value":"RES"}]}
  rules       jsonb NOT NULL DEFAULT '{}',
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE node_group_members (               -- static members and the materialized dynamic members
  group_id    uuid NOT NULL REFERENCES node_groups(id) ON DELETE CASCADE,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  source      text NOT NULL DEFAULT 'static' CHECK (source IN ('static','rule')),
  added_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (group_id, node_id)
);
CREATE INDEX node_group_members_node_idx ON node_group_members (node_id);

CREATE TABLE node_policies (
  id          uuid PRIMARY KEY,
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  group_id    uuid REFERENCES node_groups(id) ON DELETE CASCADE,  -- NULL: applies to all nodes
  priority    integer NOT NULL DEFAULT 100,     -- higher wins per setting
  enabled     boolean NOT NULL DEFAULT true,
  -- Settings: limits, allowed types/categories, bucket shares, intervals,
  -- update channel and rollout policy. See docs/architecture/scheduler.md.
  settings    jsonb NOT NULL DEFAULT '{}',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Infrastructure registry and measurement targets
-- ---------------------------------------------------------------------------

CREATE TABLE external_sources (
  id            text PRIMARY KEY,               -- peeringdb, ripestat, ris_live, dbip, iana_root, ...
  name          text NOT NULL,
  kind          text NOT NULL DEFAULT 'registry',
  url           text NOT NULL DEFAULT '',
  license       text NOT NULL DEFAULT '',
  license_url   text NOT NULL DEFAULT '',
  attribution   text NOT NULL DEFAULT '',
  commercial_use text NOT NULL DEFAULT 'unknown' CHECK (commercial_use IN ('allowed','restricted','forbidden','unknown')),
  enabled       boolean NOT NULL DEFAULT false,
  sync_interval_sec integer NOT NULL DEFAULT 86400,
  config        jsonb NOT NULL DEFAULT '{}',    -- non-secret settings; secrets come from the environment
  health        text NOT NULL DEFAULT 'unknown' CHECK (health IN ('ok','degraded','failing','disabled','unknown')),
  last_sync_at  timestamptz,
  last_success_at timestamptz,
  last_error    text NOT NULL DEFAULT '',
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE source_sync_runs (
  id          uuid PRIMARY KEY,
  source_id   text NOT NULL REFERENCES external_sources(id) ON DELETE CASCADE,
  started_at  timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  status      text NOT NULL DEFAULT 'running' CHECK (status IN ('running','success','partial','failed')),
  items_seen    integer NOT NULL DEFAULT 0,
  items_created integer NOT NULL DEFAULT 0,
  items_updated integer NOT NULL DEFAULT 0,
  error       text NOT NULL DEFAULT '',
  details     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX source_sync_runs_source_idx ON source_sync_runs (source_id, started_at DESC);

-- Things that exist on the Internet. An entity is NOT measurable by itself.
CREATE TABLE infrastructure_entities (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL CHECK (kind IN (
                'dns_resolver','dns_root','dns_tld','dns_authoritative','isp','cloud_provider','cloud_region',
                'cloud_zone','datacenter','ixp','transit','cdn','service','anchor','submarine_cable','status_page')),
  slug        citext NOT NULL,
  name        text NOT NULL,
  provider_id uuid REFERENCES providers(id) ON DELETE SET NULL,
  parent_id   uuid REFERENCES infrastructure_entities(id) ON DELETE SET NULL,
  asn         bigint,
  country     char(2),
  continent   char(2),
  region_name text NOT NULL DEFAULT '',
  city        text NOT NULL DEFAULT '',
  latitude    double precision,
  longitude   double precision,
  geo_accuracy_km integer,
  website     text NOT NULL DEFAULT '',
  external_ids jsonb NOT NULL DEFAULT '{}',     -- {"peeringdb_ix": 26, "peeringdb_fac": 60}
  attributes  jsonb NOT NULL DEFAULT '{}',
  tags        text[] NOT NULL DEFAULT '{}',
  source_id   text REFERENCES external_sources(id) ON DELETE SET NULL,
  source_ref  text NOT NULL DEFAULT '',
  license     text NOT NULL DEFAULT '',
  active      boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (kind, slug)
);
CREATE INDEX infrastructure_entities_kind_idx ON infrastructure_entities (kind, country);
CREATE INDEX infrastructure_entities_name_trgm ON infrastructure_entities USING gin (name gin_trgm_ops);

-- Measurable endpoints. Every row needs a documented origin and a basis for
-- being measured at all.
CREATE TABLE targets (
  id            uuid PRIMARY KEY,
  slug          citext NOT NULL UNIQUE,
  name          text NOT NULL,
  category      text NOT NULL CHECK (category IN (
                  'dns_resolver','dns_root','dns_tld','dns_authoritative','cloud','cdn','ixp','isp',
                  'service','anchor','ntp','reference','test')),
  entity_id     uuid REFERENCES infrastructure_entities(id) ON DELETE SET NULL,
  provider_id   uuid REFERENCES providers(id) ON DELETE SET NULL,
  host          text NOT NULL,                  -- hostname or IP literal
  ip_version    smallint NOT NULL DEFAULT 0 CHECK (ip_version IN (0,4,6)),
  asn           bigint,
  country       char(2),                        -- NULL for anycast / global
  continent     char(2),
  region_name   text NOT NULL DEFAULT '',
  city          text NOT NULL DEFAULT '',
  latitude      double precision,
  longitude     double precision,
  geo_accuracy_km integer,
  scope         text NOT NULL DEFAULT 'regional' CHECK (scope IN ('global','continental','regional','local')),
  anycast       boolean NOT NULL DEFAULT false,
  is_anchor     boolean NOT NULL DEFAULT false,
  anchor_node_id uuid REFERENCES nodes(id) ON DELETE SET NULL,

  -- What may be measured and how often.
  protocols     text[] NOT NULL DEFAULT '{}',   -- subset of measurement types
  ports         integer[] NOT NULL DEFAULT '{}',
  -- Per-type parameters and intervals:
  -- {"dns":{"params":{...},"interval_sec":120},"ping":{"interval_sec":60}}
  measurement_config jsonb NOT NULL DEFAULT '{}',
  priority      integer NOT NULL DEFAULT 50 CHECK (priority BETWEEN 0 AND 100),
  -- Global budget across all nodes.
  max_requests_per_min integer NOT NULL DEFAULT 60,
  max_nodes     integer NOT NULL DEFAULT 50,
  min_nodes     integer NOT NULL DEFAULT 3,

  -- Provenance and approval.
  status        text NOT NULL DEFAULT 'pending_review'
                CHECK (status IN ('pending_review','approved','rejected','disabled','opted_out')),
  approval_basis text NOT NULL DEFAULT ''
                CHECK (approval_basis IN ('','public_service','operator_documented','own_infrastructure','explicit_permission','community_submitted')),
  approval_note text NOT NULL DEFAULT '',
  source_id     text REFERENCES external_sources(id) ON DELETE SET NULL,
  source_ref    text NOT NULL DEFAULT '',
  source_url    text NOT NULL DEFAULT '',
  license       text NOT NULL DEFAULT '',
  enabled       boolean NOT NULL DEFAULT true,
  last_validated_at timestamptz,
  validation_status text NOT NULL DEFAULT 'unknown' CHECK (validation_status IN ('ok','failing','unknown')),
  validation_detail text NOT NULL DEFAULT '',
  tags          text[] NOT NULL DEFAULT '{}',
  merged_into   uuid REFERENCES targets(id) ON DELETE SET NULL,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX targets_category_idx ON targets (category, status);
CREATE INDEX targets_country_idx ON targets (country);
CREATE INDEX targets_search_trgm ON targets USING gin ((name || ' ' || host) gin_trgm_ops);

CREATE TABLE target_reviews (
  id          uuid PRIMARY KEY,
  target_id   uuid NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
  at          timestamptz NOT NULL DEFAULT now(),
  reviewer_id uuid REFERENCES users(id) ON DELETE SET NULL,
  action      text NOT NULL CHECK (action IN ('submitted','approved','rejected','disabled','enabled','edited','merged','opted_out','validated')),
  note        text NOT NULL DEFAULT '',
  changes     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX target_reviews_target_idx ON target_reviews (target_id, at DESC);

-- Opt-outs and the immediate blocklist. Entries end up in every plan's
-- blocklist and are enforced by controller and agent.
CREATE TABLE target_blocklist (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL CHECK (kind IN ('cidr','hostname','domain_suffix','asn')),
  value       text NOT NULL,
  reason      text NOT NULL DEFAULT '',
  requested_by text NOT NULL DEFAULT '',        -- contact of the requester, for opt-outs
  origin      text NOT NULL DEFAULT 'admin' CHECK (origin IN ('admin','opt_out','abuse_report','system')),
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz,
  UNIQUE (kind, value)
);

-- ---------------------------------------------------------------------------
-- Measurement planning
-- ---------------------------------------------------------------------------

-- A plan template: which targets, measured how, by which nodes.
CREATE TABLE measurement_plans (
  id            uuid PRIMARY KEY,
  name          text NOT NULL,
  description   text NOT NULL DEFAULT '',
  status        text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','active','paused','archived')),
  measurement_type text NOT NULL,
  config_version integer NOT NULL DEFAULT 1,
  params        jsonb NOT NULL DEFAULT '{}',
  interval_sec  integer NOT NULL DEFAULT 300,
  timeout_ms    integer NOT NULL DEFAULT 10000,
  priority      integer NOT NULL DEFAULT 50,
  bucket        text NOT NULL DEFAULT 'regional'
                CHECK (bucket IN ('regional','global_reference','supra_regional','diagnostic','node_to_node')),
  -- Selectors: {"categories":["dns_resolver"],"target_ids":[],"tags":[],"countries":[]}
  target_selector jsonb NOT NULL DEFAULT '{}',
  -- {"group_ids":[],"countries":[],"network_types":[],"min_trust":"pending","require_ipv6":false}
  node_selector jsonb NOT NULL DEFAULT '{}',
  nodes_per_target integer NOT NULL DEFAULT 5,
  min_distinct_asns integer NOT NULL DEFAULT 2,
  max_distance_km integer,                      -- NULL: no geographic limit
  ip_versions   smallint[] NOT NULL DEFAULT '{4,6}',
  built_in      boolean NOT NULL DEFAULT false, -- shipped default, editable but not deletable
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);

-- The scheduler's output: node X measures target Y with plan Z.
CREATE TABLE measurement_assignments (
  id            uuid PRIMARY KEY,               -- task ID in the agent plan
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  target_id     uuid NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
  plan_id       uuid NOT NULL REFERENCES measurement_plans(id) ON DELETE CASCADE,
  measurement_type text NOT NULL,
  ip_version    smallint NOT NULL DEFAULT 0,
  params        jsonb NOT NULL DEFAULT '{}',
  interval_sec  integer NOT NULL,
  timeout_ms    integer NOT NULL,
  priority      integer NOT NULL DEFAULT 50,
  bucket        text NOT NULL,
  score         real NOT NULL DEFAULT 0,
  -- Why this node got this measurement: ordered list of
  -- {"code":"regional_coverage","text":"Target is within the regional coverage area.","weight":0.3}
  reasons       jsonb NOT NULL DEFAULT '[]',
  distance_km   integer,
  active        boolean NOT NULL DEFAULT true,
  scheduler_run_id uuid,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (node_id, target_id, plan_id, ip_version)
);
CREATE INDEX measurement_assignments_node_idx ON measurement_assignments (node_id) WHERE active;
CREATE INDEX measurement_assignments_target_idx ON measurement_assignments (target_id) WHERE active;

CREATE TABLE scheduler_runs (
  id            uuid PRIMARY KEY,
  started_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz,
  trigger       text NOT NULL DEFAULT 'interval', -- interval, node_change, target_change, plan_change, manual, incident
  status        text NOT NULL DEFAULT 'running' CHECK (status IN ('running','success','failed')),
  nodes_considered integer NOT NULL DEFAULT 0,
  targets_considered integer NOT NULL DEFAULT 0,
  assignments_total integer NOT NULL DEFAULT 0,
  assignments_added integer NOT NULL DEFAULT 0,
  assignments_removed integer NOT NULL DEFAULT 0,
  rate_limited  integer NOT NULL DEFAULT 0,     -- assignments not made because of a target budget
  stats         jsonb NOT NULL DEFAULT '{}',
  error         text NOT NULL DEFAULT ''
);
CREATE INDEX scheduler_runs_started_idx ON scheduler_runs (started_at DESC);

CREATE TABLE measurement_campaigns (
  id            uuid PRIMARY KEY,
  name          text NOT NULL,
  kind          text NOT NULL DEFAULT 'manual' CHECK (kind IN ('manual','diagnostic','regional','global')),
  status        text NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled','running','paused','completed','cancelled','expired')),
  incident_id   uuid,
  measurement_type text NOT NULL,
  params        jsonb NOT NULL DEFAULT '{}',
  target_ids    uuid[] NOT NULL DEFAULT '{}',
  node_selector jsonb NOT NULL DEFAULT '{}',
  starts_at     timestamptz NOT NULL DEFAULT now(),
  ends_at       timestamptz NOT NULL,
  max_jobs      integer NOT NULL DEFAULT 200,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE measurement_jobs (                 -- one-off jobs with a lease
  id            uuid PRIMARY KEY,
  campaign_id   uuid REFERENCES measurement_campaigns(id) ON DELETE CASCADE,
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  target_id     uuid NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
  measurement_type text NOT NULL,
  config_version integer NOT NULL DEFAULT 1,
  params        jsonb NOT NULL DEFAULT '{}',
  ip_version    smallint NOT NULL DEFAULT 0,
  priority      integer NOT NULL DEFAULT 70,
  timeout_ms    integer NOT NULL DEFAULT 10000,
  repeat        integer NOT NULL DEFAULT 1,
  max_retries   integer NOT NULL DEFAULT 0,
  status        text NOT NULL DEFAULT 'queued'
                CHECK (status IN ('queued','leased','completed','failed','expired','cancelled')),
  not_before    timestamptz NOT NULL DEFAULT now(),
  not_after     timestamptz NOT NULL,
  leased_at     timestamptz,
  completed_at  timestamptz,
  results_received integer NOT NULL DEFAULT 0,
  idempotency_key text UNIQUE,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX measurement_jobs_node_idx ON measurement_jobs (node_id, status);
CREATE INDEX measurement_jobs_campaign_idx ON measurement_jobs (campaign_id);

-- ---------------------------------------------------------------------------
-- Intelligence and incidents
-- ---------------------------------------------------------------------------

CREATE TABLE anomalies (
  id            uuid PRIMARY KEY,
  detected_at   timestamptz NOT NULL DEFAULT now(),
  window_start  timestamptz NOT NULL,
  window_end    timestamptz NOT NULL,
  kind          text NOT NULL,  -- latency_shift, loss, dns_failure, http_failure, tls_failure, unreachable,
                                -- path_change, bgp_origin_change, bgp_mass_withdrawal, bgp_leak_suspected,
                                -- rpki_invalid, node_dropout, ipv6_divergence, external_status
  metric        text NOT NULL DEFAULT '',
  scope_type    text NOT NULL,  -- target, provider, asn, country, region, prefix, global
  scope_id      text NOT NULL,
  dimension     jsonb NOT NULL DEFAULT '{}',    -- {"ip_version":6,"node_country":"DE"}
  observed      double precision,
  baseline      double precision,
  deviation     double precision,               -- robust z-score
  severity      text NOT NULL DEFAULT 'minor' CHECK (severity IN ('informational','minor','moderate','major','critical')),
  nodes_affected integer NOT NULL DEFAULT 0,
  nodes_observing integer NOT NULL DEFAULT 0,
  asns_affected integer NOT NULL DEFAULT 0,     -- independent perspectives
  countries_affected integer NOT NULL DEFAULT 0,
  status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed','dismissed')),
  closed_at     timestamptz,
  incident_id   uuid,
  fingerprint   text NOT NULL,                  -- dedup key: kind + scope + dimension
  details       jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX anomalies_open_idx ON anomalies (fingerprint) WHERE status = 'open';
CREATE INDEX anomalies_detected_idx ON anomalies (detected_at DESC);
CREATE INDEX anomalies_incident_idx ON anomalies (incident_id);

CREATE TABLE incidents (
  id            uuid PRIMARY KEY,
  public_id     text NOT NULL UNIQUE,           -- e.g. NP-2026-000123
  title         text NOT NULL,
  summary       text NOT NULL DEFAULT '',
  category      text NOT NULL CHECK (category IN (
                  'global_internet_outage','regional_internet_outage','isp_outage','cloud_region_outage',
                  'datacenter_connectivity','dns_resolver_outage','authoritative_dns_issue','cdn_degradation',
                  'routing_anomaly','ipv6_connectivity','ipv4_connectivity','tls_infrastructure','service_outage',
                  'elevated_latency','packet_loss','potential_bgp_hijack','measurement_infrastructure')),
  status        text NOT NULL DEFAULT 'suspected'
                CHECK (status IN ('suspected','investigating','confirmed','monitoring','resolved','false_positive')),
  severity      text NOT NULL DEFAULT 'minor' CHECK (severity IN ('informational','minor','moderate','major','critical')),
  impact        text NOT NULL DEFAULT 'degraded' CHECK (impact IN ('degraded','outage','unknown')),
  confidence    real NOT NULL DEFAULT 0,        -- 0..1
  visibility    text NOT NULL DEFAULT 'public' CHECK (visibility IN ('public','internal')),
  origin        text NOT NULL DEFAULT 'automatic' CHECK (origin IN ('automatic','manual')),
  started_at    timestamptz NOT NULL,
  detected_at   timestamptz NOT NULL DEFAULT now(),
  confirmed_at  timestamptz,
  recovering_since timestamptz,                 -- start of the recovery window
  resolved_at   timestamptz,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  -- Denormalized for list views; the normalized form is incident_entities.
  affected_countries text[] NOT NULL DEFAULT '{}',
  affected_asns bigint[] NOT NULL DEFAULT '{}',
  affected_providers text[] NOT NULL DEFAULT '{}',
  affected_targets uuid[] NOT NULL DEFAULT '{}',
  -- Coverage at detection time, shown with the incident.
  nodes_affected integer NOT NULL DEFAULT 0,
  nodes_observing integer NOT NULL DEFAULT 0,
  asns_affected integer NOT NULL DEFAULT 0,
  -- Facts, hypotheses and confirmed causes are kept apart.
  analysis      jsonb NOT NULL DEFAULT '{}',    -- {"observations":[],"hypotheses":[],"confirmed_cause":null,"explanation":[]}
  correlation_key text NOT NULL DEFAULT '',     -- dedup key of the correlator
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL
);
CREATE INDEX incidents_status_idx ON incidents (status, started_at DESC);
CREATE INDEX incidents_started_idx ON incidents (started_at DESC);
CREATE UNIQUE INDEX incidents_open_key_idx ON incidents (correlation_key)
  WHERE correlation_key <> '' AND status NOT IN ('resolved','false_positive');
CREATE SEQUENCE incident_public_seq;

CREATE TABLE incident_events (                  -- timeline
  id          uuid PRIMARY KEY,
  incident_id uuid NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
  at          timestamptz NOT NULL DEFAULT now(),
  kind        text NOT NULL CHECK (kind IN ('detected','status_change','severity_change','evidence_added','diagnosis',
                                            'note','external_status','recovery_started','resolved','reopened','merged')),
  from_value  text NOT NULL DEFAULT '',
  to_value    text NOT NULL DEFAULT '',
  message     text NOT NULL DEFAULT '',
  public      boolean NOT NULL DEFAULT true,
  actor_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
  details     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX incident_events_incident_idx ON incident_events (incident_id, at);

CREATE TABLE incident_evidence (
  id          uuid PRIMARY KEY,
  incident_id uuid NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
  at          timestamptz NOT NULL DEFAULT now(),
  kind        text NOT NULL CHECK (kind IN ('anomaly','measurement_summary','bgp_event','traceroute_change',
                                            'external_status','diagnostic_result','node_dropout','manual')),
  classification text NOT NULL DEFAULT 'observation' CHECK (classification IN ('observation','hypothesis','confirmed')),
  anomaly_id  uuid REFERENCES anomalies(id) ON DELETE SET NULL,
  summary     text NOT NULL,
  weight      real NOT NULL DEFAULT 1,
  data        jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX incident_evidence_incident_idx ON incident_evidence (incident_id, at);

CREATE TABLE incident_entities (
  incident_id uuid NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
  entity_type text NOT NULL CHECK (entity_type IN ('country','region','asn','provider','target','entity','prefix')),
  entity_id   text NOT NULL,
  label       text NOT NULL DEFAULT '',
  role        text NOT NULL DEFAULT 'affected' CHECK (role IN ('affected','suspected_origin','related')),
  PRIMARY KEY (incident_id, entity_type, entity_id)
);
CREATE INDEX incident_entities_entity_idx ON incident_entities (entity_type, entity_id);

-- Prefixes the routing observatory watches (targets, node networks, manual).
CREATE TABLE routing_watchlist (
  id          uuid PRIMARY KEY,
  prefix      cidr NOT NULL UNIQUE,
  expected_origins bigint[] NOT NULL DEFAULT '{}',
  label       text NOT NULL DEFAULT '',
  origin      text NOT NULL DEFAULT 'auto' CHECK (origin IN ('auto','manual')),
  entity_type text NOT NULL DEFAULT '',
  entity_id   text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE external_status_events (           -- official status pages
  id          uuid PRIMARY KEY,
  provider_id uuid NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
  external_id text NOT NULL,
  title       text NOT NULL,
  status      text NOT NULL DEFAULT '',
  impact      text NOT NULL DEFAULT '',
  url         text NOT NULL DEFAULT '',
  started_at  timestamptz,
  resolved_at timestamptz,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  raw         jsonb NOT NULL DEFAULT '{}',
  UNIQUE (provider_id, external_id)
);

-- ---------------------------------------------------------------------------
-- Agent releases
-- ---------------------------------------------------------------------------

CREATE TABLE agent_releases (
  id          uuid PRIMARY KEY,
  version     text NOT NULL UNIQUE,
  channel     text NOT NULL DEFAULT 'stable' CHECK (channel IN ('stable','beta','canary')),
  min_protocol integer NOT NULL DEFAULT 1,
  released_at timestamptz NOT NULL DEFAULT now(),
  notes       text NOT NULL DEFAULT '',
  manifest    jsonb NOT NULL DEFAULT '{}',      -- artifacts with URL, sha256, size
  manifest_signature text NOT NULL DEFAULT '',
  status      text NOT NULL DEFAULT 'available' CHECK (status IN ('available','withdrawn')),
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agent_rollouts (
  id          uuid PRIMARY KEY,
  release_id  uuid NOT NULL REFERENCES agent_releases(id) ON DELETE CASCADE,
  group_id    uuid REFERENCES node_groups(id) ON DELETE SET NULL,
  status      text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','running','paused','completed','aborted')),
  percent     integer NOT NULL DEFAULT 0 CHECK (percent BETWEEN 0 AND 100),
  max_failure_pct integer NOT NULL DEFAULT 10,  -- abort threshold
  started_at  timestamptz,
  finished_at timestamptz,
  stats       jsonb NOT NULL DEFAULT '{}',
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------------------
-- Notifications
-- ---------------------------------------------------------------------------

CREATE TABLE notification_channels (
  id          uuid PRIMARY KEY,
  owner_user_id uuid REFERENCES users(id) ON DELETE CASCADE,  -- NULL: platform channel
  name        text NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('email','webhook','discord','slack','matrix')),
  config_enc  bytea NOT NULL,                   -- encrypted JSON (URLs and tokens are secrets)
  enabled     boolean NOT NULL DEFAULT true,
  verified_at timestamptz,
  last_success_at timestamptz,
  last_error  text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE notification_rules (
  id          uuid PRIMARY KEY,
  owner_user_id uuid REFERENCES users(id) ON DELETE CASCADE,
  channel_id  uuid NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
  name        text NOT NULL,
  enabled     boolean NOT NULL DEFAULT true,
  -- {"events":["incident.created","incident.resolved"],"min_severity":"moderate","categories":[],
  --  "countries":[],"asns":[],"providers":[]}
  filter      jsonb NOT NULL DEFAULT '{}',
  cooldown_sec integer NOT NULL DEFAULT 900,
  digest      text NOT NULL DEFAULT 'immediate' CHECK (digest IN ('immediate','hourly','daily')),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE notification_deliveries (
  id          uuid PRIMARY KEY,
  rule_id     uuid REFERENCES notification_rules(id) ON DELETE SET NULL,
  channel_id  uuid NOT NULL REFERENCES notification_channels(id) ON DELETE CASCADE,
  event_type  text NOT NULL,
  dedup_key   text NOT NULL,
  subject     text NOT NULL DEFAULT '',
  payload     jsonb NOT NULL DEFAULT '{}',
  status      text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','suppressed','digested')),
  attempts    integer NOT NULL DEFAULT 0,
  next_attempt_at timestamptz,
  error       text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  sent_at     timestamptz,
  UNIQUE (channel_id, dedup_key)
);
CREATE INDEX notification_deliveries_pending_idx ON notification_deliveries (next_attempt_at) WHERE status = 'pending';

-- ---------------------------------------------------------------------------
-- Community
-- ---------------------------------------------------------------------------

CREATE TABLE abuse_reports (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL CHECK (kind IN ('opt_out','abuse','data_removal','other')),
  status      text NOT NULL DEFAULT 'open' CHECK (status IN ('open','in_progress','resolved','rejected')),
  contact     text NOT NULL DEFAULT '',
  subject     text NOT NULL DEFAULT '',             -- host, prefix or node concerned
  message     text NOT NULL DEFAULT '',
  resolution  text NOT NULL DEFAULT '',
  handled_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE saved_views (                      -- saved table filters and Explore queries
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  scope       text NOT NULL,                    -- admin.nodes, admin.targets, explore
  name        text NOT NULL,
  query       jsonb NOT NULL DEFAULT '{}',
  shared      boolean NOT NULL DEFAULT false,
  created_at  timestamptz NOT NULL DEFAULT now()
);
