-- Outage signals of external observatories (internal/discovery: ioda, cloudflare_radar). One row
-- per signal of a source, scoped to a country, a network or a region, not to a provider like
-- external_status_events. The rows are evidence for incident correlation: nothing here is an
-- anomaly or an incident by itself, and nothing is shown publicly without the attribution of
-- its source. license and attribution are copied per row, because a source may change its terms.
-- Each connector deletes its own closed rows after its retention (config retention_days).

CREATE TABLE external_signals (
  id            uuid PRIMARY KEY,
  source_id     text NOT NULL REFERENCES external_sources(id) ON DELETE CASCADE,
  external_id   text NOT NULL,                   -- stable per source, see the connector
  signal_type   text NOT NULL,                   -- outage, traffic_anomaly
  scope_type    text NOT NULL CHECK (scope_type IN ('country','region','asn','asn_region','origin','global','other')),
  scope_code    text NOT NULL DEFAULT '',        -- "DE", "3320", source code of a region
  scope_name    text NOT NULL DEFAULT '',
  country       text,                            -- ISO 3166-1 alpha-2, upper case, when known
  asn           bigint,
  title         text NOT NULL DEFAULT '',
  status        text NOT NULL DEFAULT '',        -- as given by the source, for example VERIFIED
  cause         text NOT NULL DEFAULT '',        -- as given by the source, for example POWER_OUTAGE
  outage_type   text NOT NULL DEFAULT '',        -- as given by the source, for example NATIONWIDE
  datasource    text NOT NULL DEFAULT '',        -- measurement of the source, for example bgp
  score         double precision,
  started_at    timestamptz NOT NULL,
  ended_at      timestamptz,                     -- NULL while ongoing
  url           text NOT NULL DEFAULT '',
  license       text NOT NULL DEFAULT '',
  attribution   text NOT NULL DEFAULT '',
  source_ref    text NOT NULL DEFAULT '',        -- API request that returned the row, without secrets
  first_seen_at timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  raw           jsonb NOT NULL DEFAULT '{}',
  UNIQUE (source_id, external_id),
  CHECK (ended_at IS NULL OR ended_at >= started_at)
);
CREATE INDEX external_signals_open_idx ON external_signals (started_at) WHERE ended_at IS NULL;
CREATE INDEX external_signals_country_idx ON external_signals (country, started_at) WHERE country IS NOT NULL;
CREATE INDEX external_signals_asn_idx ON external_signals (asn, started_at) WHERE asn IS NOT NULL;
CREATE INDEX external_signals_ended_idx ON external_signals (source_id, ended_at) WHERE ended_at IS NOT NULL;
