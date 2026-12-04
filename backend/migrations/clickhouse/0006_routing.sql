-- Routing observatory: additions to 0001 (see docs/architecture/routing.md).
-- Every statement is idempotent.

-- The AS path of an event is stored with AS_SETs flattened. This flag says
-- that the path contained at least one AS_SET, so that as_path_len and
-- origin_asn can be read correctly (origin_asn is 0 if the path ends in a set).
ALTER TABLE routing_events ADD COLUMN IF NOT EXISTS as_set UInt8 DEFAULT 0;

-- Input for pre-aggregated counts. The global tier stores raw rows in
-- routing_events only up to a budget of rows per second. Events beyond the
-- budget are counted in memory per minute and written here as one row per
-- (minute, collector, prefix, origin, peer AS) with the number of
-- announcements and withdrawals. The table stores nothing itself (engine
-- Null), the materialized view below adds the rows to routing_stats_1m.
-- An event is either a raw row in routing_events or part of a row here, never
-- both, so routing_stats_1m counts every event once.
CREATE TABLE IF NOT EXISTS routing_stats_in
(
    bucket           DateTime('UTC'),
    collector        LowCardinality(String),
    ip_version       UInt8,
    prefix           String,
    origin_asn       UInt32,
    peer_asn         UInt32,
    announcements    UInt64,
    withdrawals      UInt64
)
ENGINE = Null;

CREATE MATERIALIZED VIEW IF NOT EXISTS routing_stats_1m_in_mv TO routing_stats_1m AS
SELECT
    bucket,
    collector, ip_version,
    sum(routing_stats_in.announcements) AS announcements,
    sum(routing_stats_in.withdrawals) AS withdrawals,
    uniqState(prefix) AS prefixes,
    uniqState(origin_asn) AS origins,
    uniqState(peer_asn) AS peers
FROM routing_stats_in
GROUP BY bucket, collector, ip_version;
