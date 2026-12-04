-- Data rights (docs/privacy.md, docs/architecture/data-retention.md).
--
-- The data rights worker deletes the rows of one node from every table that
-- carries node_id. Before it deletes, it asks which partitions hold such
-- rows, so that each mutation touches only those partitions. measurements
-- has a skip index on node_id since 0001. traceroutes and throughputs sort by
-- target and country first, so without an index the partition lookup reads
-- the whole node_id column. These indexes cover new parts at once and older
-- parts as they are merged. MATERIALIZE INDEX is left out on purpose: it is a
-- mutation over the whole table and would run on every upgrade.
ALTER TABLE traceroutes ADD INDEX IF NOT EXISTS idx_node node_id TYPE bloom_filter(0.01) GRANULARITY 4;
ALTER TABLE throughputs ADD INDEX IF NOT EXISTS idx_node node_id TYPE bloom_filter(0.01) GRANULARITY 4;
