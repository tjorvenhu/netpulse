-- Node key rotation: an agent replaces its Ed25519 key with a request signed
-- by the old key that carries the new key and a proof made with it
-- (POST /agent/v1/rotate-key, backend/internal/agentapi/rotate.go).
--
-- The replaced identity keeps its row in node_identities, revoked with the
-- reason 'rotated' and pointing to its successor. The unique public_key of
-- node_identities keeps every key that was ever used by an existing node from
-- coming back, whether by enrollment or by another rotation.
ALTER TABLE node_identities ADD COLUMN replaced_by uuid REFERENCES node_identities(id) ON DELETE SET NULL;
CREATE INDEX node_identities_replaced_idx ON node_identities (node_id, revoked_at DESC) WHERE replaced_by IS NOT NULL;

-- History of the rotations of each node. The audit log has a row per
-- rotation too (action node.key_rotated); this table is what the agent API
-- reads, for example to space rotations out.
CREATE TABLE node_key_rotations (
  id               uuid PRIMARY KEY,
  node_id          uuid NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
  old_identity_id  uuid REFERENCES node_identities(id) ON DELETE SET NULL,
  new_identity_id  uuid REFERENCES node_identities(id) ON DELETE SET NULL,
  old_fingerprint  text NOT NULL,
  new_fingerprint  text NOT NULL,
  agent_version    text NOT NULL DEFAULT '',
  rotated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX node_key_rotations_node_idx ON node_key_rotations (node_id, rotated_at DESC);
