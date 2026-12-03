-- NetPulse measurement store (ClickHouse 25+).
-- The migrator splits this file at lines that end with a semicolon, so no
-- statement may contain a semicolon anywhere else.
-- All times are UTC. Retention defaults follow docs/architecture/data-retention.md
-- and can be changed at runtime with ALTER TABLE ... MODIFY TTL by the retention
-- manager (settings: retention.raw_days and friends).
--
-- Timestamp semantics (see docs/architecture/overview.md):
--   scheduled_at  when the run was due on the agent
--   started_at    when the measurement started (agent clock, corrected by the
--                 node's known clock offset during ingestion)
--   received_at   when the controller accepted the batch
--   processed_at  when the ingest worker wrote the row

CREATE TABLE IF NOT EXISTS measurements
(
    result_id        UUID,
    node_id          UUID,
    target_id        UUID,
    task_id          UUID,
    job_id           UUID,
    type             LowCardinality(String),

    scheduled_at     DateTime64(3, 'UTC'),
    started_at       DateTime64(3, 'UTC'),
    received_at      DateTime64(3, 'UTC'),
    processed_at     DateTime64(3, 'UTC') DEFAULT now64(3),

    duration_ms      Float32,
    success          UInt8,
    error_class      LowCardinality(String),
    error_detail     String CODEC(ZSTD(3)),
    ip_version       UInt8,
    resolved_ip      String,

    -- Enrichment added during ingestion (node and target as of processing time).
    node_country     LowCardinality(String),
    node_continent   LowCardinality(String),
    node_region      LowCardinality(String),
    node_asn         UInt32,
    node_network_type LowCardinality(String),
    node_ownership   LowCardinality(String),
    node_trust       LowCardinality(String),
    target_category  LowCardinality(String),
    target_provider  LowCardinality(String),
    target_country   LowCardinality(String),
    bucket           LowCardinality(String),
    -- 0..100. Lowered for clock drift, low node trust or late arrival. Rows
    -- below the configured threshold are stored but excluded from aggregates.
    quality          UInt8 DEFAULT 100,

    -- The headline latency of the measurement, by type: ping avg RTT, DNS
    -- resolve time, HTTP total, TCP connect, TLS handshake, QUIC handshake,
    -- NTP delay. NULL when the measurement produced no latency.
    latency_ms       Nullable(Float32),
    loss_pct         Nullable(Float32),

    ping_sent        UInt8,
    ping_received    UInt8,
    ping_min_ms      Nullable(Float32),
    ping_median_ms   Nullable(Float32),
    ping_max_ms      Nullable(Float32),
    ping_stddev_ms   Nullable(Float32),
    ping_jitter_ms   Nullable(Float32),

    dns_transport    LowCardinality(String),
    dns_qname        String,
    dns_qtype        LowCardinality(String),
    dns_rcode        LowCardinality(String),
    dns_answers      Array(String),
    dns_min_ttl      UInt32,
    dns_response_size UInt16,
    dns_ad           UInt8,
    dns_nsid         String,
    dns_expected_match Nullable(UInt8),

    http_status      UInt16,
    http_version     LowCardinality(String),
    http_dns_ms      Nullable(Float32),
    http_connect_ms  Nullable(Float32),
    http_tls_ms      Nullable(Float32),
    http_ttfb_ms     Nullable(Float32),
    http_redirects   UInt8,
    http_body_bytes  UInt32,
    failed_phase     LowCardinality(String),

    tls_version      LowCardinality(String),
    tls_cipher       LowCardinality(String),
    tls_alpn         LowCardinality(String),
    tls_chain_valid  UInt8,
    tls_hostname_valid UInt8,
    tls_days_remaining Int32,
    tls_not_after    DateTime('UTC'),
    tls_issuer       String,
    tls_fingerprint  String,

    ntp_stratum      UInt8,
    ntp_offset_ms    Nullable(Float32),

    quic_version     LowCardinality(String),
    h3_status        UInt16,

    bytes_sent       UInt32,
    bytes_received   UInt32,

    INDEX idx_node node_id TYPE bloom_filter(0.01) GRANULARITY 4,
    INDEX idx_result result_id TYPE bloom_filter(0.01) GRANULARITY 4
)
ENGINE = MergeTree
PARTITION BY toDate(started_at)
ORDER BY (target_id, type, node_id, started_at)
TTL toDateTime(started_at) + INTERVAL 7 DAY
SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS traceroutes
(
    result_id        UUID,
    node_id          UUID,
    target_id        UUID,
    task_id          UUID,
    job_id           UUID,
    started_at       DateTime64(3, 'UTC'),
    received_at      DateTime64(3, 'UTC'),
    ip_version       UInt8,
    method           LowCardinality(String),
    reached          UInt8,
    hop_count        UInt8,
    path_hash        String,
    -- AS path derived from hop addresses during ingestion, consecutive
    -- duplicates removed, 0 for an unmapped hop.
    as_path          Array(UInt32),
    as_path_hash     String,
    hops Nested
    (
        ttl          UInt8,
        addr         String,
        asn          UInt32,
        rtt_ms       Float32,
        replies      UInt8,
        country      LowCardinality(String)
    ),
    node_country     LowCardinality(String),
    node_asn         UInt32,
    target_category  LowCardinality(String)
)
ENGINE = MergeTree
PARTITION BY toDate(started_at)
ORDER BY (target_id, node_id, started_at)
TTL toDateTime(started_at) + INTERVAL 30 DAY;

CREATE TABLE IF NOT EXISTS node_metrics
(
    node_id          UUID,
    at               DateTime64(3, 'UTC'),
    status           LowCardinality(String),
    agent_state      LowCardinality(String),
    agent_version    LowCardinality(String),
    cpu_percent      Float32,
    memory_rss_mb    Float32,
    queue_results    UInt32,
    queue_dropped    UInt64,
    measurements_total UInt64,
    measurements_ok  UInt64,
    measurements_fail UInt64,
    measurements_skip UInt64,
    traffic_bytes_hour UInt64,
    traffic_bytes_day UInt64,
    clock_offset_ms  Nullable(Int32),
    heartbeat_gap_ms UInt32,
    plan_in_sync     UInt8
)
ENGINE = MergeTree
PARTITION BY toDate(at)
ORDER BY (node_id, at)
TTL toDateTime(at) + INTERVAL 30 DAY;

-- ---------------------------------------------------------------------------
-- Rollups. One target table and one materialized view per resolution, all fed
-- from the raw table. Rows with quality below 50 are left out. Latency and loss
-- states take Nullable input, so measurements without a value are skipped and
-- a failed measurement never counts as 0 ms.
-- Query with -Merge combinators, e.g.
--   SELECT bucket, countMerge(total), countIfMerge(ok), quantilesTDigestMerge(0.5, 0.95)(latency)
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS agg_1m
(
    bucket           DateTime('UTC'),
    target_id        UUID,
    type             LowCardinality(String),
    ip_version       UInt8,
    node_country     LowCardinality(String),
    node_asn         UInt32,
    total            AggregateFunction(count),
    ok               AggregateFunction(countIf, UInt8),
    latency          AggregateFunction(quantilesTDigest(0.5, 0.9, 0.95, 0.99), Nullable(Float32)),
    latency_sum      AggregateFunction(sum, Nullable(Float32)),
    latency_count    AggregateFunction(count, Nullable(Float32)),
    loss             AggregateFunction(avg, Nullable(Float32)),
    nodes            AggregateFunction(uniq, UUID),
    errors           AggregateFunction(sumMap, Array(String), Array(UInt64))
)
ENGINE = AggregatingMergeTree
PARTITION BY toDate(bucket)
ORDER BY (target_id, type, ip_version, node_country, node_asn, bucket)
TTL bucket + INTERVAL 30 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_1m_mv TO agg_1m AS
SELECT
    toStartOfMinute(started_at) AS bucket,
    target_id, type, ip_version, node_country, node_asn,
    countState() AS total,
    countIfState(success) AS ok,
    quantilesTDigestState(0.5, 0.9, 0.95, 0.99)(latency_ms) AS latency,
    sumState(latency_ms) AS latency_sum,
    countState(latency_ms) AS latency_count,
    avgState(loss_pct) AS loss,
    uniqState(node_id) AS nodes,
    sumMapState([error_class], [toUInt64(1)]) AS errors
FROM measurements
WHERE quality >= 50
GROUP BY bucket, target_id, type, ip_version, node_country, node_asn;

CREATE TABLE IF NOT EXISTS agg_5m AS agg_1m
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(bucket)
ORDER BY (target_id, type, ip_version, node_country, node_asn, bucket)
TTL bucket + INTERVAL 90 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_5m_mv TO agg_5m AS
SELECT
    toStartOfFiveMinutes(started_at) AS bucket,
    target_id, type, ip_version, node_country, node_asn,
    countState() AS total,
    countIfState(success) AS ok,
    quantilesTDigestState(0.5, 0.9, 0.95, 0.99)(latency_ms) AS latency,
    sumState(latency_ms) AS latency_sum,
    countState(latency_ms) AS latency_count,
    avgState(loss_pct) AS loss,
    uniqState(node_id) AS nodes,
    sumMapState([error_class], [toUInt64(1)]) AS errors
FROM measurements
WHERE quality >= 50
GROUP BY bucket, target_id, type, ip_version, node_country, node_asn;

CREATE TABLE IF NOT EXISTS agg_1h AS agg_1m
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(bucket)
ORDER BY (target_id, type, ip_version, node_country, node_asn, bucket)
TTL bucket + INTERVAL 730 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_1h_mv TO agg_1h AS
SELECT
    toStartOfHour(started_at) AS bucket,
    target_id, type, ip_version, node_country, node_asn,
    countState() AS total,
    countIfState(success) AS ok,
    quantilesTDigestState(0.5, 0.9, 0.95, 0.99)(latency_ms) AS latency,
    sumState(latency_ms) AS latency_sum,
    countState(latency_ms) AS latency_count,
    avgState(loss_pct) AS loss,
    uniqState(node_id) AS nodes,
    sumMapState([error_class], [toUInt64(1)]) AS errors
FROM measurements
WHERE quality >= 50
GROUP BY bucket, target_id, type, ip_version, node_country, node_asn;

CREATE TABLE IF NOT EXISTS agg_1d AS agg_1m
ENGINE = AggregatingMergeTree
PARTITION BY toYear(bucket)
ORDER BY (target_id, type, ip_version, node_country, node_asn, bucket);

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_1d_mv TO agg_1d AS
SELECT
    toStartOfDay(started_at) AS bucket,
    target_id, type, ip_version, node_country, node_asn,
    countState() AS total,
    countIfState(success) AS ok,
    quantilesTDigestState(0.5, 0.9, 0.95, 0.99)(latency_ms) AS latency,
    sumState(latency_ms) AS latency_sum,
    countState(latency_ms) AS latency_count,
    avgState(loss_pct) AS loss,
    uniqState(node_id) AS nodes,
    sumMapState([error_class], [toUInt64(1)]) AS errors
FROM measurements
WHERE quality >= 50
GROUP BY bucket, target_id, type, ip_version, node_country, node_asn;

-- Per-node rollup for node detail pages, trust scoring and contributor stats.
CREATE TABLE IF NOT EXISTS agg_node_1h
(
    bucket           DateTime('UTC'),
    node_id          UUID,
    type             LowCardinality(String),
    total            AggregateFunction(count),
    ok               AggregateFunction(countIf, UInt8),
    latency          AggregateFunction(quantilesTDigest(0.5, 0.95), Nullable(Float32)),
    targets          AggregateFunction(uniq, UUID),
    bytes            AggregateFunction(sum, UInt64)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(bucket)
ORDER BY (node_id, type, bucket)
TTL bucket + INTERVAL 730 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_node_1h_mv TO agg_node_1h AS
SELECT
    toStartOfHour(started_at) AS bucket,
    node_id, type,
    countState() AS total,
    countIfState(success) AS ok,
    quantilesTDigestState(0.5, 0.95)(latency_ms) AS latency,
    uniqState(target_id) AS targets,
    sumState(toUInt64(bytes_sent) + toUInt64(bytes_received)) AS bytes
FROM measurements
GROUP BY bucket, node_id, type;

-- Platform-wide throughput counters (measurements per second, per day).
CREATE TABLE IF NOT EXISTS agg_global_1m
(
    bucket           DateTime('UTC'),
    type             LowCardinality(String),
    total            AggregateFunction(count),
    ok               AggregateFunction(countIf, UInt8),
    nodes            AggregateFunction(uniq, UUID),
    targets          AggregateFunction(uniq, UUID)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(bucket)
ORDER BY (type, bucket)
TTL bucket + INTERVAL 400 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS agg_global_1m_mv TO agg_global_1m AS
SELECT
    toStartOfMinute(received_at) AS bucket,
    type,
    countState() AS total,
    countIfState(success) AS ok,
    uniqState(node_id) AS nodes,
    uniqState(target_id) AS targets
FROM measurements
GROUP BY bucket, type;

-- ---------------------------------------------------------------------------
-- Routing observatory
-- ---------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS routing_events
(
    at               DateTime64(3, 'UTC'),
    source           LowCardinality(String),
    collector        LowCardinality(String),
    peer_asn         UInt32,
    peer_ip          String,
    type             LowCardinality(String),
    prefix           String,
    prefix_len       UInt8,
    ip_version       UInt8,
    origin_asn       UInt32,
    as_path          Array(UInt32),
    as_path_len      UInt8,
    communities      Array(String),
    next_hop         String,
    rpki             LowCardinality(String),
    watched          UInt8
)
ENGINE = MergeTree
PARTITION BY toDate(at)
ORDER BY (prefix, at)
TTL toDateTime(at) + INTERVAL 7 DAY;

CREATE TABLE IF NOT EXISTS routing_stats_1m
(
    bucket           DateTime('UTC'),
    collector        LowCardinality(String),
    ip_version       UInt8,
    announcements    SimpleAggregateFunction(sum, UInt64),
    withdrawals      SimpleAggregateFunction(sum, UInt64),
    prefixes         AggregateFunction(uniq, String),
    origins          AggregateFunction(uniq, UInt32),
    peers            AggregateFunction(uniq, UInt32)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(bucket)
ORDER BY (collector, ip_version, bucket)
TTL bucket + INTERVAL 730 DAY;

CREATE MATERIALIZED VIEW IF NOT EXISTS routing_stats_1m_mv TO routing_stats_1m AS
SELECT
    toStartOfMinute(at) AS bucket,
    collector, ip_version,
    sum(toUInt64(type = 'announcement')) AS announcements,
    sum(toUInt64(type = 'withdrawal')) AS withdrawals,
    uniqState(prefix) AS prefixes,
    uniqState(origin_asn) AS origins,
    uniqState(peer_asn) AS peers
FROM routing_events
GROUP BY bucket, collector, ip_version;

-- Notable routing events kept long term (origin changes, suspected leaks,
-- mass withdrawals, RPKI-invalid announcements of watched prefixes).
CREATE TABLE IF NOT EXISTS routing_notable
(
    at               DateTime64(3, 'UTC'),
    kind             LowCardinality(String),
    prefix           String,
    ip_version       UInt8,
    origin_asn       UInt32,
    previous_origin_asn UInt32,
    as_path          Array(UInt32),
    collectors       Array(String),
    peers_seen       UInt16,
    rpki             LowCardinality(String),
    severity         LowCardinality(String),
    summary          String,
    details          String CODEC(ZSTD(3))
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(at)
ORDER BY (at, kind, prefix);

-- ---------------------------------------------------------------------------
-- Snapshots for history and replay
-- ---------------------------------------------------------------------------

-- Written every 5 minutes by the coverage engine. One row per country and
-- network type. Public history of the measurement network itself.
CREATE TABLE IF NOT EXISTS coverage_snapshots
(
    at               DateTime('UTC'),
    country          LowCardinality(String),
    continent        LowCardinality(String),
    network_type     LowCardinality(String),
    nodes_online     UInt32,
    nodes_total      UInt32,
    nodes_ipv6       UInt32,
    asns             UInt32,
    cells            Array(UInt32),
    cell_counts      Array(UInt16)
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(at)
ORDER BY (country, network_type, at)
TTL at + INTERVAL 1825 DAY;

-- Incident state over time, for replay and analytics.
CREATE TABLE IF NOT EXISTS incident_snapshots
(
    at               DateTime('UTC'),
    incident_id      UUID,
    status           LowCardinality(String),
    severity         LowCardinality(String),
    category         LowCardinality(String),
    confidence       Float32,
    nodes_affected   UInt32,
    nodes_observing  UInt32,
    asns_affected    UInt32,
    countries        Array(String),
    asns             Array(UInt32)
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(at)
ORDER BY (incident_id, at);
