-- Intelligence and incident engines (see docs/architecture/intelligence.md and
-- docs/architecture/incidents.md).

-- One open anomaly per fingerprint. The detectors upsert on this index.
CREATE UNIQUE INDEX anomalies_open_fingerprint_uidx ON anomalies (fingerprint) WHERE status = 'open';

-- Persisted baselines, one row per evaluated series. model is the compact
-- binary form of all metrics of the series (stats.Seasonal per metric), so a
-- restart does not have to relearn three weeks of history before the first
-- detector pass.
CREATE TABLE intelligence_baselines (
  series_key    text PRIMARY KEY,               -- scope kind and dimensions, see intelligence.SeriesKey
  scope_kind    text NOT NULL,
  built_at      timestamptz NOT NULL,
  first_seen_at timestamptz,                    -- oldest bucket with data, drives the warm-up period
  samples       integer NOT NULL DEFAULT 0,
  model         bytea NOT NULL
);
CREATE INDEX intelligence_baselines_built_idx ON intelligence_baselines (built_at);

-- Last state of every engine loop (detector, baseline builder, correlator).
-- Written after each run so the operations UI can read it from any process.
CREATE TABLE intelligence_loop_state (
  name          text PRIMARY KEY,
  instance      text NOT NULL DEFAULT '',
  last_run_at   timestamptz,
  last_success_at timestamptz,
  duration_ms   integer NOT NULL DEFAULT 0,
  items         integer NOT NULL DEFAULT 0,
  errors        bigint NOT NULL DEFAULT 0,
  last_error    text NOT NULL DEFAULT '',
  details       jsonb NOT NULL DEFAULT '{}',
  updated_at    timestamptz NOT NULL DEFAULT now()
);
