-- Data rights of contributors and networks (docs/privacy.md).
--
-- 1. Account deletion with a grace period. DELETE /api/v1/me marks the
--    account: deletion_requested_at and deletion_scheduled_at are set, every
--    session ends, the nodes of the account that were measuring are paused
--    (their IDs in deletion_paused_nodes, so that a cancellation resumes only
--    those) and the data rights worker deletes the account once
--    deletion_scheduled_at has passed. Signing in again or the cancel link of
--    the confirmation mail (user_tokens, purpose cancel_deletion) clears the
--    four columns. deletion_erase_measurements asks the final deletion to
--    queue a measurement erasure for every node of the account.
-- 2. Proof by mail. user_tokens purpose step_up holds a short code mailed to
--    the account, for accounts that confirm a deletion without a password.
-- 3. measurement_erasures records each request to delete stored
--    measurements from ClickHouse: all rows of one node (kind node), or all
--    rows about targets of a network that opted out (kind network). The
--    worker deletes table by table and writes each finished table to
--    tables_done, so a crash resumes where it stopped.

ALTER TABLE users ADD COLUMN deletion_requested_at timestamptz;
ALTER TABLE users ADD COLUMN deletion_scheduled_at timestamptz;
ALTER TABLE users ADD COLUMN deletion_erase_measurements boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN deletion_paused_nodes uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE users ADD CONSTRAINT users_deletion_pair CHECK ((deletion_requested_at IS NULL) = (deletion_scheduled_at IS NULL));
CREATE INDEX users_deletion_due_idx ON users (deletion_scheduled_at) WHERE deletion_scheduled_at IS NOT NULL;

ALTER TABLE user_tokens DROP CONSTRAINT user_tokens_purpose_check;
ALTER TABLE user_tokens ADD CONSTRAINT user_tokens_purpose_check
  CHECK (purpose IN ('verify_email','reset_password','step_up','cancel_deletion'));

CREATE TABLE measurement_erasures (
  id            uuid PRIMARY KEY,
  kind          text NOT NULL CHECK (kind IN ('node','network')),
  -- kind node: the node whose rows go. No foreign key: node rows are never
  -- deleted, and the record must outlive a mistake in that rule.
  node_id       uuid,
  -- kind network: the blocklist entry that asked for it (kept as values, the
  -- entry can be removed later), the targets it covered when the request was
  -- made, and the prefixes whose addresses are matched in measurements.resolved_ip.
  blocklist_id  uuid,
  scope_kind    text NOT NULL DEFAULT '',     -- cidr, hostname, domain_suffix, asn
  scope_value   text NOT NULL DEFAULT '',
  target_ids    uuid[] NOT NULL DEFAULT '{}',
  cidrs         text[] NOT NULL DEFAULT '{}',
  -- Rows measured after cutoff stay. NULL: every row, for a node that can
  -- no longer send any.
  cutoff        timestamptz,
  origin        text NOT NULL CHECK (origin IN ('owner','admin','account_deletion','opt_out')),
  requested_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','done','failed')),
  tables        text[] NOT NULL,              -- ClickHouse tables to clear, in order
  tables_done   text[] NOT NULL DEFAULT '{}',
  rows_deleted  bigint NOT NULL DEFAULT 0,    -- rows counted before each table was cleared
  attempts      integer NOT NULL DEFAULT 0,
  last_error    text NOT NULL DEFAULT '',
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  created_at    timestamptz NOT NULL DEFAULT now(),
  started_at    timestamptz,
  finished_at   timestamptz,
  CHECK ((kind = 'node') = (node_id IS NOT NULL))
);
-- One open request per node and per network scope: asking again returns it.
CREATE UNIQUE INDEX measurement_erasures_open_node ON measurement_erasures (node_id)
  WHERE kind = 'node' AND status IN ('pending','running');
CREATE UNIQUE INDEX measurement_erasures_open_network ON measurement_erasures (scope_kind, scope_value)
  WHERE kind = 'network' AND status IN ('pending','running');
CREATE INDEX measurement_erasures_due_idx ON measurement_erasures (next_attempt_at)
  WHERE status IN ('pending','running');
CREATE INDEX measurement_erasures_created_idx ON measurement_erasures (created_at DESC, id DESC);
CREATE INDEX measurement_erasures_node_idx ON measurement_erasures (node_id, created_at DESC);
