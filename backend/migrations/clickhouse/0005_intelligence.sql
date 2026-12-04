-- Intelligence engine: per-node perspective rollup.
--
-- The rollups of 0001 (agg_1m and friends) aggregate away the node, so they
-- cannot answer "which nodes, in which networks, saw the problem". The
-- detectors need exactly that to judge independence (distinct ASNs, nodes that
-- share a /24, trust level of each node). The raw table is ordered by target
-- first, which makes "all nodes of one country in the last five minutes" a
-- scan of a whole day. This table is ordered by time first and kept for three
-- days only, so a window scan is cheap.
--
-- Unlike agg_1m, low-quality rows are kept here in their own counters
-- (lq_total, lq_ok) so that a node that only delivers low-quality data stays
-- visible as a weak observer. total and ok count rows with quality >= 50 only
-- and therefore add up to the numbers in agg_1m. Diagnostic jobs (job_id set)
-- are left out because they are aimed at the affected area on purpose.
--
-- loss_sum and loss_count cover successful pings only. A failed ping is an
-- availability failure and is counted in total minus ok. Its 100 % loss would
-- otherwise make every failing node look like a node with packet loss.

CREATE TABLE IF NOT EXISTS agg_perspective_1m
(
    bucket           DateTime('UTC'),
    target_id        UUID,
    type             LowCardinality(String),
    ip_version       UInt8,
    node_id          UUID,
    node_country     LowCardinality(String),
    node_asn         UInt32,
    total            SimpleAggregateFunction(sum, UInt64),
    ok               SimpleAggregateFunction(sum, UInt64),
    lq_total         SimpleAggregateFunction(sum, UInt64),
    lq_ok            SimpleAggregateFunction(sum, UInt64),
    latency_sum      SimpleAggregateFunction(sum, Float64),
    latency_count    SimpleAggregateFunction(sum, UInt64),
    loss_sum         SimpleAggregateFunction(sum, Float64),
    loss_count       SimpleAggregateFunction(sum, UInt64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toDate(bucket)
ORDER BY (bucket, target_id, type, ip_version, node_id, node_country, node_asn)
TTL bucket + INTERVAL 3 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_perspective_1m_mv TO agg_perspective_1m AS
SELECT
    toStartOfMinute(started_at) AS bucket,
    target_id, type, ip_version, node_id, node_country, node_asn,
    countIf(quality >= 50) AS total,
    countIf(quality >= 50 AND success = 1) AS ok,
    countIf(quality < 50) AS lq_total,
    countIf(quality < 50 AND success = 1) AS lq_ok,
    sumIf(toFloat64(assumeNotNull(latency_ms)), quality >= 50 AND isNotNull(latency_ms)) AS latency_sum,
    countIf(quality >= 50 AND isNotNull(latency_ms)) AS latency_count,
    sumIf(toFloat64(assumeNotNull(loss_pct)), quality >= 50 AND success = 1 AND isNotNull(loss_pct)) AS loss_sum,
    countIf(quality >= 50 AND success = 1 AND isNotNull(loss_pct)) AS loss_count
FROM measurements
WHERE job_id = toUUID('00000000-0000-0000-0000-000000000000')
GROUP BY bucket, target_id, type, ip_version, node_id, node_country, node_asn;
