-- Purpose of an enrollment token. '' is an ordinary token. 'local_node' is the
-- token of the measurement node that runs inside the server stack
-- (docs/operations/deployment.md, "Built-in node"). The server creates it at
-- start from NETPULSE_LOCAL_NODE_TOKEN (backend/internal/localnode). The agent
-- API accepts it only on the internal agent listener, and only while no other
-- node enrolled with such a token is active.
ALTER TABLE enrollment_tokens
  ADD COLUMN purpose text NOT NULL DEFAULT '' CHECK (purpose IN ('', 'local_node'));

CREATE INDEX enrollment_tokens_purpose_idx ON enrollment_tokens (purpose) WHERE purpose <> '';
