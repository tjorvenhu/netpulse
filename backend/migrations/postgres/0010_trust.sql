-- Trust engine (docs/trust.md, backend/internal/trust). Additive only.

-- A row of node_trust_scores is either the hourly snapshot of a node or a
-- level change. Level changes are kept longer (docs/architecture/data-retention.md),
-- so the row says which one it is.
ALTER TABLE node_trust_scores
  ADD COLUMN previous_level text NOT NULL DEFAULT '',  -- level before the change, '' for an hourly snapshot
  ADD COLUMN rule           text NOT NULL DEFAULT '';  -- rule that changed the level, '' for a snapshot
CREATE INDEX node_trust_scores_computed_idx ON node_trust_scores (computed_at);

-- What the transition rules carry from one run of the engine to the next:
-- consecutive runs below a threshold, since when a reduced node has been
-- within standard, when the last hourly snapshot was written. inputs holds
-- the raw figures of the last run (agreement, windows, clock offset, Sybil
-- indicators) for the operations center and the node owner.
CREATE TABLE node_trust_state (
  node_id               uuid PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
  evaluated_at          timestamptz NOT NULL,
  score                 real NOT NULL,
  below_demote_runs     integer NOT NULL DEFAULT 0,
  below_quarantine_runs integer NOT NULL DEFAULT 0,
  standard_since        timestamptz,
  history_at            timestamptz,
  sybil                 text NOT NULL DEFAULT '' CHECK (sybil IN ('', 'soft', 'hard')),
  inputs                jsonb NOT NULL DEFAULT '{}'
);
