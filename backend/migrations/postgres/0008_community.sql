-- Community and contributor system.
-- Participation is voluntary. A profile is private until its owner publishes
-- it, and everything public is pseudonymous by default: a handle, never an
-- email address, never a node address or a place more precise than a country.

-- One row per operator account that takes part in the community features.
-- Authoritative for public identity; users.public_profile and
-- users.public_handle from 0001 are not used.
CREATE TABLE contributor_profiles (
  user_id         uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  handle          citext NOT NULL UNIQUE,       -- pseudonym, 3..30 chars, [a-z0-9-]
  display_name    text NOT NULL DEFAULT '',     -- optional, shown instead of the handle
  bio             text NOT NULL DEFAULT '',     -- plain text, max 280 chars
  website         text NOT NULL DEFAULT '',     -- https only, rel=nofollow
  -- Publication switches. All default to the private choice.
  is_public       boolean NOT NULL DEFAULT false,  -- profile page exists publicly
  on_leaderboard  boolean NOT NULL DEFAULT false,  -- listed in rankings
  show_countries  boolean NOT NULL DEFAULT false,  -- list of countries with nodes
  show_networks   boolean NOT NULL DEFAULT false,  -- list of ASNs with nodes
  show_since      boolean NOT NULL DEFAULT true,   -- "contributing since" month
  -- Sequential number among contributors with at least one validated node,
  -- assigned once and never reused. Basis of the founding distinction.
  member_number   integer UNIQUE,
  first_node_at   timestamptz,
  -- Moderation.
  hidden_by_admin boolean NOT NULL DEFAULT false,
  hidden_reason   text NOT NULL DEFAULT '',
  handle_changed_at timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT contributor_profiles_handle_format CHECK (handle ~ '^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$')
);
CREATE SEQUENCE contributor_member_seq;

-- Handles that cannot be chosen (brand names, roles, routes).
CREATE TABLE reserved_handles (
  handle      citext PRIMARY KEY,
  reason      text NOT NULL DEFAULT ''
);

-- Current contribution score per contributor. Formula: docs/community/contribution-score.md
CREATE TABLE contributor_scores (
  user_id       uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  score         real NOT NULL DEFAULT 0,        -- 0..1000
  -- {"reliability":{"value":0.93,"points":280,"max":300,"explanation":"..."}, ...}
  components    jsonb NOT NULL DEFAULT '{}',
  perspectives  integer NOT NULL DEFAULT 0,     -- independent vantage points (deduplicated nodes)
  nodes_counted integer NOT NULL DEFAULT 0,
  nodes_total   integer NOT NULL DEFAULT 0,
  countries     integer NOT NULL DEFAULT 0,
  asns          integer NOT NULL DEFAULT 0,
  rank_overall  integer,                        -- among contributors on the leaderboard
  rank_reliability integer,
  rank_coverage integer,
  eligible      boolean NOT NULL DEFAULT false, -- meets the minimum age and validation rules
  computed_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX contributor_scores_rank_idx ON contributor_scores (rank_overall) WHERE rank_overall IS NOT NULL;

-- Daily history for the dashboard charts and the monthly rankings.
CREATE TABLE contributor_stats_daily (
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  day           date NOT NULL,
  nodes_total   integer NOT NULL DEFAULT 0,
  nodes_online  integer NOT NULL DEFAULT 0,
  uptime_ratio  real,                           -- mean over the operator's nodes, NULL without data
  measurements  bigint NOT NULL DEFAULT 0,
  measurements_ok bigint NOT NULL DEFAULT 0,
  traffic_bytes bigint NOT NULL DEFAULT 0,
  countries     integer NOT NULL DEFAULT 0,
  asns          integer NOT NULL DEFAULT 0,
  ipv6_nodes    integer NOT NULL DEFAULT 0,
  score         real,
  PRIMARY KEY (user_id, day)
);

-- Per-node contribution facts, recomputed with the score. Owner-only data.
CREATE TABLE node_contributions (
  node_id       uuid PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  owner_user_id uuid REFERENCES users(id) ON DELETE CASCADE,
  uptime_30d    real,
  measurements_30d bigint NOT NULL DEFAULT 0,
  success_rate_30d real,
  traffic_bytes_30d bigint NOT NULL DEFAULT 0,
  -- How rare this vantage point is, 0..1: country, network and access type
  -- scarcity among validated nodes. See the score document.
  rarity        real NOT NULL DEFAULT 0,
  rarity_reasons jsonb NOT NULL DEFAULT '[]',   -- [{"code":"only_node_in_country","text":"..."}]
  -- Nodes that share an ASN and a city or a /24 form one perspective. The
  -- best node of the group is the representative, the others add little.
  perspective_key text NOT NULL DEFAULT '',
  is_representative boolean NOT NULL DEFAULT true,
  counted       boolean NOT NULL DEFAULT false, -- false while pending, quarantined, too young
  not_counted_reason text NOT NULL DEFAULT '',
  closes_need_ids uuid[] NOT NULL DEFAULT '{}',
  computed_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX node_contributions_owner_idx ON node_contributions (owner_user_id);

-- Awarded distinctions. Definitions live in code (key, name, criteria,
-- grades); this table records who holds what.
CREATE TABLE contributor_achievements (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  achievement_key text NOT NULL,                -- founding_contributor, early_adopter, network_pioneer, ipv6_pioneer, ...
  grade         smallint NOT NULL DEFAULT 0,    -- 0 for single-grade distinctions, 1..3 for graded ones
  awarded_at    timestamptz NOT NULL DEFAULT now(),
  origin        text NOT NULL DEFAULT 'automatic' CHECK (origin IN ('automatic','manual')),
  awarded_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  node_id       uuid REFERENCES nodes(id) ON DELETE SET NULL,
  -- Facts behind the award, shown on the profile: {"country":"MN","asn":17882}
  context       jsonb NOT NULL DEFAULT '{}',
  note          text NOT NULL DEFAULT '',
  revoked_at    timestamptz,
  revoked_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  revoked_reason text NOT NULL DEFAULT '',
  UNIQUE (user_id, achievement_key, grade)
);
CREATE INDEX contributor_achievements_user_idx ON contributor_achievements (user_id) WHERE revoked_at IS NULL;
CREATE INDEX contributor_achievements_key_idx ON contributor_achievements (achievement_key) WHERE revoked_at IS NULL;

-- Where the measurement network needs nodes. Recomputed periodically from the
-- coverage analysis; rows are updated in place so that IDs stay stable for
-- links and pledges.
CREATE TABLE coverage_needs (
  id            uuid PRIMARY KEY,
  scope_type    text NOT NULL CHECK (scope_type IN ('country','region','asn','access_type','ipv6')),
  -- Natural key of the gap, e.g. "country:MN", "region:BR-AM", "asn:DE:3320",
  -- "access_type:JP:MOB", "ipv6:IN".
  scope_key     text NOT NULL UNIQUE,
  country       char(2),
  region_code   text NOT NULL DEFAULT '',
  region_name   text NOT NULL DEFAULT '',
  asn           bigint,
  as_name       text NOT NULL DEFAULT '',
  network_type  text NOT NULL DEFAULT '',
  priority      smallint NOT NULL DEFAULT 0 CHECK (priority BETWEEN 0 AND 100),
  level         text NOT NULL DEFAULT 'low' CHECK (level IN ('low','medium','high','critical')),
  nodes_current integer NOT NULL DEFAULT 0,
  nodes_wanted  integer NOT NULL DEFAULT 1,
  reason_code   text NOT NULL DEFAULT '',       -- no_nodes, too_few_nodes, no_residential, no_mobile, no_ipv6, major_network_missing, single_network
  latitude      double precision,               -- marker position (country or region centroid)
  longitude     double precision,
  status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open','closed')),
  opened_at     timestamptz NOT NULL DEFAULT now(),
  closed_at     timestamptz,
  closed_by_node_id uuid REFERENCES nodes(id) ON DELETE SET NULL,
  computed_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX coverage_needs_open_idx ON coverage_needs (priority DESC) WHERE status = 'open';
CREATE INDEX coverage_needs_country_idx ON coverage_needs (country) WHERE status = 'open';

-- A contributor states the intention to close a gap. Private to the user and
-- the platform; public output only shows the number of pledges per gap.
CREATE TABLE coverage_pledges (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  need_id       uuid NOT NULL REFERENCES coverage_needs(id) ON DELETE CASCADE,
  status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open','fulfilled','withdrawn','expired')),
  created_at    timestamptz NOT NULL DEFAULT now(),
  fulfilled_at  timestamptz,
  fulfilled_node_id uuid REFERENCES nodes(id) ON DELETE SET NULL,
  UNIQUE (user_id, need_id)
);

-- Public community feed: milestones of the network and of contributors who
-- opted in ("first node in Mongolia", "1,000 validated nodes").
CREATE TABLE community_events (
  id            uuid PRIMARY KEY,
  at            timestamptz NOT NULL DEFAULT now(),
  kind          text NOT NULL,                  -- network_milestone, country_first, need_closed, achievement
  user_id       uuid REFERENCES users(id) ON DELETE SET NULL,  -- NULL or shown only if the profile is public
  message_key   text NOT NULL,                  -- i18n key, rendered by the frontend
  params        jsonb NOT NULL DEFAULT '{}',
  public        boolean NOT NULL DEFAULT true
);
CREATE INDEX community_events_at_idx ON community_events (at DESC) WHERE public;

INSERT INTO reserved_handles (handle, reason) VALUES
  ('admin','role'),('administrator','role'),('root','role'),('system','role'),('support','role'),
  ('netpulse','brand'),('staff','role'),('moderator','role'),('official','role'),('security','role'),
  ('api','route'),('me','route'),('new','route'),('settings','route'),('leaderboard','route'),
  ('anonymous','reserved'),('null','reserved'),('undefined','reserved');
