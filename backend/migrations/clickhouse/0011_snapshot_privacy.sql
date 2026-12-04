-- Privacy of the fleet history (docs/api/privacy-aggregation.md, threat B8-2).
-- GET /replay publishes old snapshots through the same group rule as live
-- data: a group needs k community nodes of k distinct operators. A snapshot
-- therefore records, per row and per 1 degree cell, how many of its nodes
-- are community nodes and which operators they belong to. Operators are
-- stored as tokens: a keyed hash whose key is drawn anew for every snapshot
-- and never stored, so a token links the cells of one operator within one
-- snapshot and nothing across snapshots. Every statement is idempotent.

-- 0: written before this migration. Replay publishes no cells and no node
-- counts per country from such a row, because it cannot tell operators apart.
ALTER TABLE coverage_snapshots ADD COLUMN IF NOT EXISTS privacy_version UInt8 DEFAULT 0;

-- Community nodes of the row (members of the fleet that the platform does
-- not own) and the tokens of their distinct operators.
ALTER TABLE coverage_snapshots ADD COLUMN IF NOT EXISTS community_nodes UInt32 DEFAULT 0;
ALTER TABLE coverage_snapshots ADD COLUMN IF NOT EXISTS operators Array(UInt64) DEFAULT [];

-- Parallel to cells: community nodes and operator tokens per cell.
ALTER TABLE coverage_snapshots ADD COLUMN IF NOT EXISTS cell_community Array(UInt16) DEFAULT [];
ALTER TABLE coverage_snapshots ADD COLUMN IF NOT EXISTS cell_operators Array(Array(UInt64)) DEFAULT [];
