-- Core additions (see 0001_init.sql for the statement rules).
--
-- Per node and target success counts per minute. The node state machine reads
-- the last 15 minutes to find nodes whose measurements mostly fail while other
-- nodes succeed against the same targets. The sort key starts with the time
-- bucket, so that read touches only the newest parts. All rows count here,
-- whatever their quality, because the question is about the node itself.

CREATE TABLE IF NOT EXISTS agg_node_target_1m
(
    bucket           DateTime('UTC'),
    target_id        UUID,
    node_id          UUID,
    total            UInt64,
    ok               UInt64
)
ENGINE = SummingMergeTree
PARTITION BY toDate(bucket)
ORDER BY (bucket, target_id, node_id)
TTL bucket + INTERVAL 2 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_node_target_1m_mv TO agg_node_target_1m AS
SELECT
    toStartOfMinute(received_at) AS bucket,
    target_id, node_id,
    count() AS total,
    countIf(success = 1) AS ok
FROM measurements
GROUP BY bucket, target_id, node_id;
