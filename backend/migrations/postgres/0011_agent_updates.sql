-- Agent self-update: which node fetched which rollout and how it ended.
-- See docs/security-concept.md (agent updates) and backend/internal/releases.

-- One row per node that fetched the release of a rollout from
-- GET /agent/v1/release. The state follows the agent's update reports
-- (protocol.UpdateReport): fetched, staged, updated, failed. rolled_back is
-- stored as failed, error keeps the reason class the agent sent.
CREATE TABLE agent_rollout_nodes (
  rollout_id  uuid NOT NULL REFERENCES agent_rollouts(id) ON DELETE CASCADE,
  node_id     uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  state       text NOT NULL DEFAULT 'fetched' CHECK (state IN ('fetched','staged','updated','failed')),
  error       text NOT NULL DEFAULT '',
  fetched_at  timestamptz NOT NULL DEFAULT now(),
  changed_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (rollout_id, node_id)
);
CREATE INDEX agent_rollout_nodes_node_idx ON agent_rollout_nodes (node_id);

-- agent_rollouts.group_id is ON DELETE SET NULL, and NULL means "all nodes".
-- group_scoped remembers that a rollout was meant for a group, so that
-- deleting the group stops the rollout instead of widening it to every node.
ALTER TABLE agent_rollouts ADD COLUMN group_scoped boolean NOT NULL DEFAULT false;
UPDATE agent_rollouts SET group_scoped = true WHERE group_id IS NOT NULL;

CREATE INDEX agent_rollouts_running_idx ON agent_rollouts (release_id) WHERE status = 'running';
