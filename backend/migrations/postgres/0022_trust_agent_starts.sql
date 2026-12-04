-- Trust indicator I5, correlated behaviour (docs/trust.md). Additive only.

-- Agent starts as the trust engine observed them: at every run it takes the
-- last heartbeat of a node (time received minus the uptime the agent
-- reported) and keeps a row when that start is new. after_update marks a
-- start with another agent version than the start before it: a release
-- restarts the agents of many operators within seconds, which says nothing
-- about who runs them. Rows older than trust.correlated_days are deleted,
-- except the newest of each node.
CREATE TABLE node_agent_starts (
  node_id       uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  started_at    timestamptz NOT NULL,
  agent_version text NOT NULL DEFAULT '',
  after_update  boolean NOT NULL DEFAULT false,
  PRIMARY KEY (node_id, started_at)
);
CREATE INDEX node_agent_starts_started_idx ON node_agent_starts (started_at);
