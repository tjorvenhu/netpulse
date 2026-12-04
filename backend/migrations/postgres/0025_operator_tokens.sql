-- Operator access tokens: a signed-in operator creates them for the own
-- account so that an AI assistant can read the operations center through the
-- MCP endpoint (POST /api/admin/v1/mcp). A token acts with the read
-- permissions of its user only and is accepted nowhere else. Separate from
-- api_keys, which only ever reach the public API.
--
-- The full token is npo_<prefix>_<secret>. Only its SHA-256 is stored. Every
-- token expires (1 to 90 days, enforced by the server).
CREATE TABLE operator_tokens (
  id           uuid PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         text NOT NULL,
  prefix       text NOT NULL UNIQUE,              -- public part, shown in the UI
  token_hash   bytea NOT NULL UNIQUE,             -- SHA-256 of the full token
  expires_at   timestamptz NOT NULL,
  last_used_at timestamptz,
  revoked_at   timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX operator_tokens_user ON operator_tokens (user_id, created_at DESC);
