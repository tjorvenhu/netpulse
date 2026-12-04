-- Community system, additions to 0008. Code: backend/internal/community.

-- State of an operator account that must outlive the optional profile:
-- the member number (assigned once, when the first node is validated) and
-- moderation decisions. contributor_profiles mirrors member_number,
-- first_node_at and hidden_by_admin while a profile exists.
CREATE TABLE contributor_accounts (
  user_id         uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  member_number   integer UNIQUE,
  first_node_at   timestamptz,
  hidden_by_admin boolean NOT NULL DEFAULT false,
  hidden_reason   text NOT NULL DEFAULT '',
  leaderboard_excluded boolean NOT NULL DEFAULT false,
  leaderboard_excluded_reason text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Handles that were given up (profile deleted, handle changed, reset by an
-- administrator). Nobody else can take them before available_at.
CREATE TABLE handle_quarantine (
  handle        citext PRIMARY KEY,
  user_id       uuid REFERENCES users(id) ON DELETE SET NULL,
  reason        text NOT NULL DEFAULT 'profile_deleted',
  released_at   timestamptz NOT NULL DEFAULT now(),
  available_at  timestamptz NOT NULL
);

-- Heartbeat history per node and day, copied from ClickHouse node_metrics
-- (which keeps 30 days) so that 90-day uptime can be computed.
-- A slot is a 5-minute interval; slots_up counts slots with a heartbeat.
CREATE TABLE node_uptime_daily (
  node_id         uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  day             date NOT NULL,
  slots_expected  integer NOT NULL,
  slots_up        integer NOT NULL,
  heartbeats      integer NOT NULL DEFAULT 0,
  heartbeats_late integer NOT NULL DEFAULT 0,   -- gap to the previous heartbeat above 150 s
  interruptions   integer NOT NULL DEFAULT 0,   -- gap above 10 minutes
  PRIMARY KEY (node_id, day)
);
CREATE INDEX node_uptime_daily_day_idx ON node_uptime_daily (day);

-- Who was first: the first validated node in a country ("country:MN"), in a
-- network ("asn:17882"), the first IPv6 node of a country ("ipv6:MN"), and
-- IPv6 nodes that arrived while IPv6 was rare in their country
-- ("ipv6_early:<node id>"). Written once, never updated.
CREATE TABLE coverage_firsts (
  kind        text NOT NULL CHECK (kind IN ('country','asn','ipv6','ipv6_early')),
  scope_key   text NOT NULL,
  node_id     uuid REFERENCES nodes(id) ON DELETE SET NULL,
  user_id     uuid REFERENCES users(id) ON DELETE SET NULL,
  at          timestamptz NOT NULL,
  context     jsonb NOT NULL DEFAULT '{}',
  PRIMARY KEY (kind, scope_key)
);
CREATE INDEX coverage_firsts_user_idx ON coverage_firsts (user_id);

CREATE TABLE community_runs (
  id            uuid PRIMARY KEY,
  started_at    timestamptz NOT NULL,
  finished_at   timestamptz NOT NULL,
  trigger       text NOT NULL DEFAULT 'interval',
  status        text NOT NULL CHECK (status IN ('success','failed')),
  duration_ms   integer NOT NULL DEFAULT 0,
  stats         jsonb NOT NULL DEFAULT '{}',
  error         text NOT NULL DEFAULT ''
);
CREATE INDEX community_runs_started_idx ON community_runs (started_at DESC);

ALTER TABLE node_contributions
  ADD COLUMN validated_at       timestamptz,    -- first time the node was seen validated
  ADD COLUMN contributing_since timestamptz,    -- start of the current unbroken contribution
  ADD COLUMN last_counted_at    timestamptz,
  ADD COLUMN trusted_since      timestamptz,    -- start of the current unbroken period at trust level trusted
  ADD COLUMN ipv6_since         timestamptz,
  ADD COLUMN uptime_90d         real,
  ADD COLUMN uptime_days_90     integer NOT NULL DEFAULT 0, -- days with heartbeat history inside the 90-day window
  ADD COLUMN heartbeat_stability real,          -- share of heartbeats that arrived on time, 30 days
  ADD COLUMN interruptions_30d  integer,
  ADD COLUMN agreement          real,           -- 0..1, success rate compared with other nodes on the same targets
  ADD COLUMN agreement_at       timestamptz,
  ADD COLUMN node_points        real NOT NULL DEFAULT 0;  -- what the node would score alone

ALTER TABLE contributor_scores
  ADD COLUMN flags              jsonb NOT NULL DEFAULT '[]',   -- [{"code":"prefix_cluster","text":"..."}]
  ADD COLUMN not_eligible_code  text NOT NULL DEFAULT '',
  ADD COLUMN not_eligible_reason text NOT NULL DEFAULT '',
  ADD COLUMN uptime_30d         real,
  ADD COLUMN ipv6_nodes         integer NOT NULL DEFAULT 0,
  ADD COLUMN listed             boolean NOT NULL DEFAULT false; -- takes part in the rankings

ALTER TABLE contributor_stats_daily
  ADD COLUMN has_measurements   boolean NOT NULL DEFAULT false, -- false: measurement columns are unknown, not zero
  ADD COLUMN reliability_value  real,
  ADD COLUMN coverage_points    real;

ALTER TABLE coverage_needs
  ADD COLUMN cleared_since      timestamptz,    -- the condition stopped holding at this time (hysteresis)
  ADD COLUMN cleared_by_node_id uuid REFERENCES nodes(id) ON DELETE SET NULL,
  ADD COLUMN origin             text NOT NULL DEFAULT 'computed' CHECK (origin IN ('computed','coverage_engine')),
  ADD COLUMN population         bigint;

ALTER TABLE community_events
  ADD COLUMN dedup_key          text UNIQUE,
  ADD COLUMN node_id            uuid REFERENCES nodes(id) ON DELETE SET NULL;

CREATE INDEX coverage_pledges_need_idx ON coverage_pledges (need_id) WHERE status = 'open';
CREATE INDEX contributor_stats_daily_day_idx ON contributor_stats_daily (day);
