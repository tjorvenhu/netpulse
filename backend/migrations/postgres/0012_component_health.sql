-- The health checks of every server process (internal/observability/healthboard). Each process
-- writes the result of its checks here every 30 seconds, so the operations center of any process
-- shows the components of all roles. A process deletes its rows when it stops; rows of a process
-- that died are shown as stale and deleted after a day.

CREATE TABLE component_health (
  instance   text NOT NULL,                      -- host name and process id
  component  text NOT NULL,                      -- name in the health registry
  state      text NOT NULL CHECK (state IN ('ok','degraded','failing','unknown')),
  detail     text NOT NULL DEFAULT '',
  metrics    jsonb NOT NULL DEFAULT '{}',
  checked_at timestamptz NOT NULL,
  PRIMARY KEY (instance, component)
);
CREATE INDEX component_health_checked_idx ON component_health (checked_at);
