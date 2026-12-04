# Data quality: states, thresholds, freshness

How the APIs decide what they may claim. The rules are code in `backend/internal/chq`
(`StateOf`, `CoverageOf`, `FreshnessOf`, `Pick`); this file states them for readers of the API.
Changing a number means changing the constant there and this file in the same commit.

## Principles

- A number that is not known is `null`. It is never `0`, never a guess and never the last known value.
- A bucket of a time series without measurements has `v: null`. Charts must draw a gap.
- `unknown` and `insufficient_data` are regular states. A client must render them, not hide them.
- Every aggregate response says how old its data is (`meta.freshness`) and what it rests on
  (`meta.coverage`).
- A problem of the platform is reported as a problem of the platform (`Overview.platform`), not as an
  outage of the Internet.

## Observed state

For one aggregate (a target, a country, a network, a combination of filters) over a time window:

| Condition, checked in this order | State |
|---|---|
| no measurement in the window | `unknown` |
| fewer than 3 reporting nodes, or fewer than 2 ASNs | `insufficient_data` |
| success rate below 0.50 | `outage` |
| success rate below 0.95, or packet loss above 5 % | `degraded` |
| otherwise | `operational` |

"Reporting nodes" and "ASNs" are the distinct nodes and the distinct source networks whose results are
in the window. The second row comes before the numbers on purpose: two nodes in one network that both
fail are a statement about that network, not about the target. In that case the measured numbers are
still returned where the response has fields for them, and the state says that they do not carry a
conclusion.

Success rate is `ok / total` of the measurement results. Packet loss is the average loss of the
measurement types that report one (ping).

## Coverage level (`meta.coverage.level`)

| Condition | Level |
|---|---|
| fewer than 3 nodes or fewer than 2 ASNs | `insufficient` |
| fewer than 10 nodes or fewer than 5 ASNs | `limited` |
| otherwise | `enough` |

`meta.coverage` also carries the counts themselves (`nodes_reporting`, `asns`, `countries`).

## Freshness (`meta.freshness`)

The age of the newest measurement in ClickHouse at the time the response was built. The newest
measurement is read from the global one minute rollup, so its precision is one minute.

| Lag | State |
|---|---|
| no measurement at all | `no_data` (`newest_data_at` and `lag_sec` are `null`) |
| up to 180 s | `live` |
| up to 900 s | `delayed` |
| more | `stale` |

## Platform and observed state in the overview

`Overview.platform` describes the measurement platform itself: ingest freshness (table above) and
mass-offline conditions (the share of nodes that went offline within the last minutes). When the
platform is not operational, `Overview.observed` does not report an outage on the basis of missing
data. `Overview.observed.state` is derived from the open public incidents and from coverage, and
`basis` says in a sentence what the state rests on.

## Resolution of time series

The server chooses the resolution and reports it. It picks the finest rollup that

1. yields at most 500 points for the requested window, and
2. still holds the start of the window (default retention: 1 minute rollup 30 days, 5 minute rollup
   90 days, 1 hour rollup 730 days, 1 day rollup kept).

| Window | Resolution |
|---|---|
| up to about 8 hours | `1m` |
| up to about 41 hours | `5m` |
| up to about 20 days | `1h` |
| longer | `1d` |

A window that lies further back than the retention of a rollup is answered from the next coarser one.

## Query limits

Every ClickHouse query of the APIs runs with `max_execution_time`, `max_memory_usage`,
`max_rows_to_read` and a cap on result rows. A query over a cap is answered with a `validation`
problem that asks for a narrower request, not with a partial result.

| | Public API | Admin API |
|---|---|---|
| execution time | 10 s | 30 s |
| memory | 1 GiB | 2 GiB |
| rows read | 200 million | 1 billion |
| result rows | 20 000 | 100 000 |

Public routes read rollups only, never single measurement rows. Per series at most 500 points, per
response at most 20 series.

## Demo mode

With demo mode switched on, every response carries `meta.demo: true`. The API never generates demo
data itself: it marks whatever the databases hold.
