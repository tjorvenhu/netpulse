-- Throughput measurements (docs/architecture/throughput.md).
--
-- One row per throughput result, written by the ingest worker next to the
-- usual row in measurements. The explore metrics throughput_mbps and
-- throughput_upload_mbps read this table. mbps and the times are NULL when
-- the test moved nothing or failed, never 0. tcp_retransmits is NULL where
-- the agent could not read it (outside Linux).
--
-- Low volume (a few tests per node and day), so partitions are monthly and
-- the rows are kept 400 days for year-on-year comparisons.
CREATE TABLE IF NOT EXISTS throughputs
(
    result_id         UUID,
    node_id           UUID,
    target_id         UUID,
    task_id           UUID,
    job_id            UUID,
    started_at        DateTime64(3, 'UTC'),
    received_at       DateTime64(3, 'UTC'),
    ip_version        UInt8,
    success           UInt8,
    error_class       LowCardinality(String),
    direction         LowCardinality(String),
    http_version      LowCardinality(String),
    streams           UInt8,
    bytes             UInt64,
    transfer_ms       Nullable(Float32),
    mbps              Nullable(Float64),
    ttfb_ms           Nullable(Float32),
    connect_ms        Nullable(Float32),
    tls_ms            Nullable(Float32),
    tcp_retransmits   Nullable(UInt32),
    limited_by        LowCardinality(String),
    failed_phase      LowCardinality(String),
    node_country      LowCardinality(String),
    node_continent    LowCardinality(String),
    node_asn          UInt32,
    node_network_type LowCardinality(String),
    node_trust        LowCardinality(String),
    quality           UInt8
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(started_at)
ORDER BY (direction, node_country, node_asn, started_at, node_id)
TTL toDateTime(started_at) + INTERVAL 400 DAY;
