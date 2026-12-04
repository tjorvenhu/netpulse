-- Core additions: state the controller needs to rename nodes in a controlled
-- way and to notice agents that do not pick up their plan.

ALTER TABLE nodes
  -- Name prefix (CC-LOC-TYPE) the node would get from its latest observed
  -- location and network, when that differs from its current name. The node
  -- is renamed only after the candidate stayed the same for the debounce time,
  -- so a flapping GeoIP result never renames a node back and forth.
  ADD COLUMN pending_name_key   text NOT NULL DEFAULT '',
  ADD COLUMN pending_name_since timestamptz,
  -- Since when the agent reports another plan version than the controller
  -- wants. NULL while in sync. Drives the health value stale_config.
  ADD COLUMN plan_stale_since   timestamptz;
