# Network intelligence engine

Package `backend/internal/intelligence`. It learns baselines from the rollups, evaluates the last
complete one-minute buckets every minute and writes anomalies. The statistics are in
`backend/internal/stats` (pure functions, no database, no clock). The evaluation core
(`evaluate.go`, `independence.go`, `corroboration.go`, the builder in `baseline.go`) works on plain
data. Only `engine.go` and `queries.go` touch the databases.

Input:

| Source | Store | Used for |
|---|---|---|
| `agg_1m` | ClickHouse | the evaluation window of every series, one scan per pass |
| `agg_5m` | ClickHouse | trailing baseline and expected volume |
| `agg_1h` | ClickHouse | seasonal baselines |
| `agg_perspective_1m` (new in `0005_intelligence.sql`, with `agg_perspective_1m_mv`) | ClickHouse | per-node view of firing series, latency reference per node, node totals |
| `agg_global_1m` | ClickHouse | ingest lag, only when `PlatformHealth` is not wired |
| `traceroutes` | ClickHouse | AS path changes (scheduled traceroutes only, `job_id` zero) |
| `routing_notable` | ClickHouse | notable routing events |
| `nodes`, `targets`, `providers`, `autonomous_systems`, `routing_watchlist` | PostgreSQL | context of a pass |
| `external_status_events` | PostgreSQL | unresolved status page events |
| `external_signals`, `external_sources` | PostgreSQL | outage signals of external observatories (IODA, Cloudflare Radar) |
| `incidents` | PostgreSQL | time ranges of confirmed incidents, left out of the baselines |
| `system_settings` | PostgreSQL | `intelligence.*` settings |

Output: rows in `anomalies` (one open row per fingerprint, unique index
`anomalies_open_fingerprint_uidx` from `0005_intelligence.sql`), events on `np.events.anomaly`,
persisted baselines in `intelligence_baselines`, loop state in `intelligence_loop_state`. The
contract with the incident engine is `backend/internal/intelligence/anomaly`.

`agg_perspective_1m` keeps the node, which `agg_1m` aggregates away. It is ordered by time first
and has a TTL of three days. `total` and `ok` count rows with `quality >= 50`, `lq_total` and
`lq_ok` the rest. Diagnostic jobs are left out. `loss_sum` and `loss_count` cover successful pings
only.

## Loop

Two loops, each a `loop.Runner`:

| Loop | Name in `intelligence_loop_state` | Advisory lock | Interval |
|---|---|---|---|
| detector | `intelligence.detector` | `0x4e505f444554` ("NP_DET") | `intelligence.interval_sec` (60 s) |
| baseline builder | `intelligence.baselines` | `0x4e505f42534c` ("NP_BSL") | `intelligence.baseline_rebuild_sec` (6 h) |

A pass runs only while the process holds the PostgreSQL advisory lock (`pg_try_advisory_lock`)
and no other goroutine of the same runner is in a pass. A process that does not get the lock
skips the pass and counts `skipped_locked`. The interval is read before every wait, so a changed
setting takes effect without a restart. An interval of 0 or less waits one minute. Errors of a
pass are logged and counted, they do not stop the loop. After each pass the state is written to
`intelligence_loop_state`.

Settings are loaded at the start of every pass and every rebuild. A value that cannot be decoded
keeps its default and is logged, an unknown key is logged too.

The evaluation window ends `watermark_sec` (90 s) before now, truncated to the minute, and is
`window_sec` (300 s) long. The recent part is the last `recent_sec` (120 s) of the window. A pass
at 12:00:30 evaluates 11:54:00 to 11:59:00, the recent part starts at 11:57:00.

`Run` starts both loops. The detector builds the first baselines itself, so the builder waits one
`baseline_rebuild_sec` before its first run.

One detector pass:

1. Load settings and the world (nodes that are not `revoked` or `retired`, targets with provider,
   AS names).
2. Make sure there are baselines (see Baselines).
3. Load the open anomalies.
4. Read all series of the window from `agg_1m` in one scan.
5. Assess the platform. If it is impaired: write only the `measurement_infrastructure` signal and
   hold everything else (see Missing data). Otherwise:
6. Evaluate the series, read node perspectives of what fired, decide which anomalies should
   exist (independence), add provider, category, node and coverage anomalies.
7. Corroborate: node dropout, path change bursts, routing events, status page events.
8. Reconcile: hysteresis, insert or update, close, publish events.

### Engine API

```go
func New(deps Deps) *Engine
func (e *Engine) Run(ctx context.Context) error
func (e *Engine) RunOnce(ctx context.Context) (PassResult, error)
func (e *Engine) RebuildBaselines(ctx context.Context) (BaselineResult, error)
func (e *Engine) Status() loop.Status         // detector loop
func (e *Engine) BaselineStatus() loop.Status // baseline loop
func (e *Engine) Config() Config              // settings of the last pass
func (e *Engine) Baselines() *Baselines       // current set, nil before the first build

type Deps struct {
	Pool       *pgxpool.Pool
	ClickHouse driver.Conn
	Logger     *slog.Logger     // nil: slog.Default()
	Now        func() time.Time // nil: time.Now
	Events     EventPublisher   // optional
	Platform   PlatformHealth   // optional, derived from data when nil
	Instance   string
}

type EventPublisher interface {
	Publish(ctx context.Context, subject string, v any) error
}

type PlatformHealth interface {
	IngestLagSec() float64
	MassOfflineActive() bool
}
```

`New` starts nothing. `RunOnce` and `RebuildBaselines` return a zero result and no error when
another process or goroutine holds the lock. When `Events` is nil, no events are published. When
`Platform` is nil, ingest lag and mass offline are derived from data. The server wires `Events`
and leaves `Platform` nil.

`PassResult` holds the window, `SeriesEvaluated`, `Truncated` (scope kinds cut at
`max_series_per_scope`), `Candidates`, `Suppressed` (firing signals not raised, by reason),
`Opened`, `Updated`, `Closed`, `OpenAnomalies`, `Paused`, `PausedReasons` and `Queries`
(ClickHouse queries). `BaselineResult` holds `Series`, `Skipped`, `Excluded` (history buckets left
out because of confirmed incidents) and `Queries`.

`loop.Status` holds `name`, `instance`, `running`, `last_run_at`, `last_success_at`,
`last_duration_ns`, `items`, `runs`, `errors`, `skipped_locked`, `last_error` and `details`. For the
detector, `details` contains `window_end`, `series`, `truncated`, `candidates`, `suppressed`,
`opened`, `updated`, `closed`, `open_anomalies`, `paused`, `paused_reasons`, `clickhouse_queries`
and `baseline_series`. For the builder: `series`, `skipped`, `excluded_buckets`,
`clickhouse_queries`, `exclusions`.

### Event

Subject `np.events.anomaly`, payload `AnomalyEvent`: `action` (`opened`, `updated`, `closed`),
`id`, `kind`, `scope_type`, `scope_id`, `dimension`, `severity`, `status`, `detected_at`,
`closed_at`, `nodes_affected`, `nodes_observing`, `asns_affected`, `fingerprint`, `close_reason`.
`updated` is sent only when severity or kind changed. Events are sent after the rows are written.
A failed publish is logged and does not fail the pass.

### In the server

Role `intelligence` (`backend/cmd/netpulse-server/modules.go`) builds this engine and the incident
engine with the shared pool, ClickHouse connection, clock and bus (`Events`), and runs both. Each
loop is a health component (`intelligence`, `incidents`). The check judges the row in
`intelligence_loop_state`, so a process that never gets the lock reports the passes of the one
that does (`../operations/monitoring.md`). Each loop exports
`netpulse_intelligence_loop_runs_total`, `_errors_total`, `_skipped_locked_total`,
`_last_duration_seconds` and `_items` with label `loop`. `Platform` is not wired: platform
health is derived from the data, which also covers the mass offline state the node monitor writes
to `nodes`.

## Series

| Series kind | Key | Anomaly scope | Dimension | Signals |
|---|---|---|---|---|
| `target` | target, type | `target` | `type` | availability, latency, loss, coverage |
| `target_ipv` | target, type, IP version | `target` | `type`, `ip_version` | IP family divergence |
| `target_country` | target, type, node country | `country` | `type`, `target_id` | availability (informational) |
| `target_asn` | target, type, node ASN | `asn` | `type`, `target_id` | availability (informational) |
| `country` | node country, all targets | `country` | none | availability, coverage |
| `asn` | node ASN, all targets | `asn` | none | availability, coverage |
| `provider` | provider slug, pooled from target rows | `provider` | none | availability |
| `category` | target category, pooled from target rows | `category` | none | availability |
| `global` | everything | none | none | expected volume for the platform gate |

Other scopes come from other rules: `node` (node failure), `prefix` (routing), `provider` (status
page), `global` with id `platform` (platform). The persistent series key is
`target|<uuid>|<type>`, `target_ipv|<uuid>|<type>|<4 or 6>`, `target_country|<uuid>|<type>|<CC>`,
`target_asn|<uuid>|<type>|<asn>`, `country|<CC>`, `asn|<asn>`, `provider|<slug>`,
`category|<name>`, `global`.

Fingerprint: `family|scope_type|scope_id|dimension`, the dimension in canonical order
(`ip_version`, `ref`, `target_id`, `type`, sorted). It uses the family, not the kind, so an
anomaly that escalates from `dns_failure` to `unreachable` stays one row.

### Bounding

- `max_series_per_scope` (20000): the window query returns per scope kind only the largest series
  by volume (`LIMIT n BY` grouping). Kinds that hit the limit are in `PassResult.Truncated` and in
  `details.truncated`, and the pass logs a warning "series beyond max_series_per_scope were
  skipped" with the kinds. The baseline builder applies the same cap per kind, in the order the
  series arrive (not by volume), and counts the rest as `Skipped`, with a warning.
- `max_candidates` (2000): firing series are sorted by kind (`target`, `target_ipv`, `asn`,
  `country`, then the rest) and by volume. Node perspectives are read for the first
  `max_candidates` only. The rest is `insufficient_data` for this pass (it neither opens nor
  closes), counted in `Suppressed["max_candidates"]` and logged as a warning.
- A series the baseline knows (kinds `target`, `country`, `asn`) but that has no row in the window
  is evaluated with an empty window: insufficient data, not healthy.

## Signals

All rates are over the evaluation window. Defaults in parentheses.

| Signal | Kind | Series | Rule |
|---|---|---|---|
| Success rate drop | `success_rate_drop`, `dns_failure`, `http_failure`, `tls_failure`, `unreachable` | `target`, `target_country`, `target_asn`, `country`, `asn`, `provider`, `category` | at least `min_samples` (8) measurements. Bound = `baseline - max(success_min_drop, success_scale_k * max(scale, 0.005))` (0.05, 3). Fires when the upper end of the Wilson interval (z `wilson_z`, 2.58) is below the bound. When the recent part has at least `min_recent_samples` (3) measurements, the upper end of its Wilson interval (z `recent_wilson_z`, 1.64) must be below the bound too. Rule `success_rate_below_baseline` |
| Hard failure | same kinds | same series | no usable success baseline or warm-up. Fires when the success rate is at most `hard_failure_max_success` (0.10), the Wilson upper end is below 0.5 and the recent rate (when known) is at most 0.5. OK when the rate or the recent rate is above 0.5. In between: insufficient data (`no_baseline`). Rule `hard_failure`, `details.warm_up = true` |
| Unreachable | `unreachable` | as above | success rate at most `unreachable_max_success` (0.05). An open anomaly never steps back from `unreachable` |
| DNS failure | `dns_failure` | type `dns` | success rate drop of a DNS series. Error classes are stored in `details.error_classes`. The engine does not choose a kind by DNS error class |
| HTTP and TLS | `http_failure`, `tls_failure` | type `http`, `tls` | type `tls` gives `tls_failure`. Type `http` gives `tls_failure` when error classes starting with `tls_` are at least half of all failures, else `http_failure` |
| Latency level shift | `latency_shift` | `target` | at least `latency_min_samples` (8) latency values and a p50 baseline, not in warm-up. For p50 and p95: robust z at least `latency_z` (4), with the scale floored at `max(mad_floor_abs_ms, mad_floor_rel * baseline)` (0.5 ms, 0.05), relative change at least `latency_min_rel` (0.30) and absolute change at least `latency_min_abs_ms` (5 ms). Metric `latency_p95` when only p95 fires. When the recent part has at least 3 measurements, its quantile must still be at least `latency_min_abs_ms` and `latency_min_rel` above the baseline. Rule `latency_level_shift` |
| Packet loss | `loss` | `target` | at least `min_samples` measurements, a loss baseline, not in warm-up. Loss beyond outright failures (mean `loss_pct` minus 100 times the failed share). Increase at least `loss_min_increase_pct` (5 percentage points) and robust z at least `loss_z` (4), scale floored at 1 point. Masked (`masked_by_availability`) when availability fires on the same series. Rule `packet_loss_increase` |
| IP family divergence | `ipv6_divergence` (IPv6 fails), `ipv4_divergence` (IPv4 fails) | `target_ipv` | the availability rule fires for one family and not for the other, which has at least `min_samples`. Two-proportion z of the working family against the failing one at least `divergence_z` (3), difference at least `divergence_min_diff` (0.10). Rule `ip_family_divergence` |
| Provider, category | `success_rate_drop`, `unreachable` | `provider`, `category` | the pooled series fires and at least `provider_min_targets` (2) or `category_min_targets` (3) of its targets have their own target-level availability anomaly in this pass |
| Node failure | `node_failure` | node over all targets | at least `node_min_samples` (10) measurements to at least `node_min_targets` (3) targets, failure rate at least `node_fail_rate` (0.5), two-proportion z against all other nodes at least `node_fail_z` (4). Rule `node_fails_more_than_rest` |
| Single node pattern | `node_failure` | node | a target or observer signal seen by one node only (or by nodes behind one /24) is moved to the node. Rule `single_node_pattern` |
| Node dropout | `node_dropout` | `asn`, `country` | nodes that went `offline` within `dropout_window_sec` (600 s): at least `dropout_min_nodes` (3) and `dropout_min_share` (0.5) of the active nodes of the ASN or country. A country whose offline nodes all sit in one ASN is reported for the ASN only. Rule `nodes_offline_together` |
| Path change burst | `path_change` | `target`, `asn` (observer) | per node, target and IP version: a pair is changed when the window (`path_change_window_sec`, 900 s) shows an AS path hash not seen in the `path_change_baseline_days` (7) before. Switching between known paths (ECMP) is no change, a pair without history is not judged. Burst: at least `path_change_min_pairs` (5) changed pairs and `path_change_min_share` (0.3) of the observed pairs. A target burst needs changed pairs from at least 2 ASNs, an ASN burst at least 2 targets. Evaluated every `path_change_interval_sec` (300 s), the result is reused in between. Rule `path_change_burst` |
| Routing event | `bgp_origin_change`, `bgp_mass_withdrawal`, `bgp_leak_suspected`, `rpki_invalid`, `bgp_event` | `prefix`, dimension `ref` = routing kind | rows of `routing_notable` from the last `routing_lookback_sec` (1800 s, at most 5000 rows) whose origin or previous origin is the ASN of a monitored target or of a node, or whose prefix overlaps the watchlist or a node prefix. Folded by kind and prefix. Rule `notable_routing_event_on_monitored_network` |
| Status page event | `external_status` | `provider`, dimension `ref` = external id | unresolved events updated within `external_max_age_sec` (7 days) whose start is unknown or not in the future. Rule `unresolved_status_page_event` |
| External observatory signal | `external_signal` | `asn` when the signal names a network, else `country` (source scope `country` or `region`), dimension `ref` = `external_signals.id` | rows of enabled sources that started and are ongoing (only while the source synced successfully within `external_max_age_sec`) or ended within `external_signal_grace_sec` (1800 s), newest first, at most `external_signal_max` (2000). Kept only when the network hosts a monitored target or a node, or the country has nodes. Signals for an origin, the world or an unknown scope are dropped. `details.external_signal` copies source, scope, times, link, license and attribution. Rule `external_observatory_signal` |
| Coverage drop | `coverage_drop` | `target`, `country`, `asn` | expected volume (baseline volume per minute times window minutes) at least `coverage_min_expected` (20) and observed volume below `volume_collapse_ratio` (0.25) of it. All other signals of the series are then insufficient data (`volume_collapsed`). Rule `volume_collapse` |
| Platform | `measurement_infrastructure` | `global`, id `platform` | see Missing data. Rule `platform_health` |

Impact (`details.impact`): `outage` when the failed share is at least `outage_min_failed_share`
(0.5), else `degraded`. Latency and loss are `degraded`. Node, coverage and event anomalies are
`unknown`.

`routing`, `external` and `path` are corroborating families (`Anomaly.IsCorroborating`): they
support an incident and never open one.

Onset: for failure families the onset is found by a backward CUSUM over the per-minute failure
share of the perspective (a stray bad minute before the start does not move it, a good minute
inside the run does not cut it). For a new latency anomaly the onset is the start of an upward
level shift in the per-minute mean latency of the last `latency_onset_minutes` (30), found with
`stats.DetectLevelShift` (segments of at least 2 points, z `latency_z`, half of
`latency_min_rel` and `latency_min_abs_ms`). The onset of an open anomaly does not move.

## Baselines

Built by the baseline loop and whenever a pass finds no baseline at all. Sources:

| Source | Range | Series | Feeds |
|---|---|---|---|
| `agg_5m` | `baseline_trailing_hours` (24) up to now minus the watermark | `target`, `target_ipv`, `country`, `asn`, pooled `provider`, `category`, `global` | trailing level. Expected volume from the last `volume_ref_hours` (6) |
| `agg_1h` | `baseline_days` (28) | `target`, `target_ipv`, `country`, `asn`, pooled `provider`, `category`, `global` | hour-of-week, hour-of-day |
| `agg_1h` | `baseline_cross_days` (28) | `target_country`, `target_asn` | hour-of-week, hour-of-day |

A history bucket counts as a sample when it has at least `baseline_min_bucket_samples` (3)
measurements. Per bucket the builder learns the success rate, p50, p95 and the loss beyond
failures. Pooled series (provider, category, global) learn success rate and volume only.

Each metric gets a `stats.Seasonal` model. Location is the median of a bucket, scale is
1.4826 times its MAD (not floored in the model). Levels, finest first:

| Level | Samples | Condition |
|---|---|---|
| `hour_of_week` | `baseline_min_hour_of_week` (2) per bucket | the hourly samples span at least 14 days (fixed in `stats`). For `target_country` and `target_asn` only when `baseline_cross_days` is at least 14 |
| `hour_of_day` | `baseline_min_hour_of_day` (5) per bucket | samples of that UTC hour from all weekdays |
| `trailing` | `baseline_min_trailing` (6) | the 5-minute samples. With fewer, all hourly samples together |

A lookup takes the hour that contains the middle of the evaluation window and falls through
hour-of-week, hour-of-day, trailing, none. A bucket with too few samples is left empty.

The cross series (`target_country`, `target_asn`) follow the same rules as the others: a target
seen from one country or network can have its own weekly rhythm (a regional peak, a local
maintenance window), and detection compares it with that hour of the week. Cost: the 168 buckets
of a metric are allocated only when at least one bucket has enough samples. A model with all
four metrics at hour-of-week takes about 8 KB in memory and in `intelligence_baselines`, and the
cross history query reads `baseline_cross_days` of `agg_1h`. An installation with very many
cross series can set `baseline_cross_days` below 14; they then stay at hour-of-day.

Exclusions: history of confirmed incidents (`confirmed_at` set, not `false_positive`, not
`measurement_infrastructure`) is not learned, widened by 10 minutes on both sides. Incidents with
key `asn:<asn>` or `country:<CC>` exclude the series of that network or country (`asn`,
`target_asn`, `country`, `target_country`). Other incidents exclude their affected targets (all
target series) and providers. Category and global series are not excluded. Excluded buckets still
count for `first_seen_at` and the expected volume.

Cache and persistence: the set is immutable and swapped as a whole (atomic pointer), so a pass
never sees a half-built state. The builder writes `intelligence_baselines` (one row per series:
`series_key`, `scope_kind`, `built_at`, `first_seen_at`, `samples`, `model` as compact binary) in
one transaction and deletes rows of older builds. Every pass compares `max(built_at)` with the
cached set and loads the persisted one when it is newer (another process rebuilt it, or the
process just started). When there is none at all, the pass builds one. When that fails, the pass
continues and only hard failures can alarm.

Warm-up (`warmup_sec`, 48 h):

| Who | Condition | Effect |
|---|---|---|
| series | no model, or oldest bucket younger than the warm-up | availability uses the hard failure rule, latency and loss are insufficient data |
| target | `created_at` younger than the warm-up | the same for all its series |
| node | first result (or registration) younger than the warm-up | not a reliable node (see Independence) |

## Independence

For every firing series that passes `max_candidates`, the pass reads the per-node rows of the
window from `agg_perspective_1m` and decides who is affected.

A node is reliable when it is known, has trust `trusted`, is not `quarantined`, `revoked` or
`pending`, is out of warm-up and has no more low-quality rows than usable ones. For a node that is
not reliable the low-quality rows count too, and it weighs `low_trust_weight` (0.25).

| Mode | Node is affected when |
|---|---|
| failures | failure share at least `node_affected_fail_rate` (0.3) and at least `node_min_failures` (2) failures, or all measurements failed |
| latency | mean latency at least `latency_min_abs_ms` and `latency_min_rel` above the node's reference: the median of its hourly mean latencies over `latency_ref_hours` (24) before the window |
| loss | mean loss at least `loss_min_increase_pct` above the baseline loss of the series |

Numbers in `details.independence`:

| Field | Meaning |
|---|---|
| `nodes_observing`, `nodes_affected` | all nodes with data, all affected nodes (reliable or not) |
| `weak_nodes_affected` | affected nodes that are not reliable |
| `asns_observing`, `asns_affected`, `affected_asns` | distinct ASNs of observing nodes, of reliable affected nodes |
| `countries_observing`, `countries_affected`, `affected_countries` | the same for countries |
| `affected_share` | weighted share of affected among observing nodes |
| `pattern` | `none`, `weak_only`, `single_node` (one /24 or /48 among reliable affected nodes), `single_asn`, `distributed` |
| `targets_observed`, `targets_affected`, `target_networks`, `affected_targets` | observer side: targets failing from there (at least `node_min_failures` and `node_affected_fail_rate`), how many distinct target ASNs |

Nodes behind the same /24 (IPv4) or /48 (IPv6) count as one node for the pattern.

### Decision rules

Target side (`target`, `target_ipv`):

| Condition | Result |
|---|---|
| pattern `none` | suppressed `no_affected_nodes` |
| pattern `weak_only` | suppressed `low_trust_only` |
| pattern `single_node` | redirected to a `node_failure` anomaly of that node (informational) |
| pattern `single_asn`, or fewer than `min_asns_target` (2) affected ASNs | failures: redirected to an anomaly of scope `asn` for that network and target (informational, rule `single_network_pattern`, numbers of that network only). Latency and loss: suppressed |
| hard failure with fewer than `hard_failure_min_asns` (3) affected ASNs | suppressed `warm_up` |
| otherwise | target anomaly, severity below |

A single node or a single ASN therefore never raises an anomaly on a target. A `target_asn`
anomaly that fired on its own replaces a redirected one with the same fingerprint.

Beyond the dominant network: for failures (target side, `country` and `target_country`), the
dominant network is the ASN with the most failures among reliable affected nodes. When two or more
ASNs are affected, the pattern holds if a reliable node outside the dominant ASN fails clearly on
its own (at least `node_strong_min_failures`, 3, and `node_strong_fail_rate`, 0.5), or if all
observing nodes outside it together have a Wilson upper end below the bound of the series.
Otherwise the assessment is redone with the dominant ASN as the only affected network, which
usually redirects to that ASN.

Observer side (`asn`, `country`, `target_asn`, `target_country`):

| Condition | Result |
|---|---|
| `target_asn`, `target_country` while the target has a target-level availability anomaly of the same type | suppressed `target_fails_everywhere` |
| pattern `none`, `weak_only` | suppressed as above |
| pattern `single_node` | redirected to the node |
| `target_country` with pattern `single_asn` | redirected to the ASN |
| `country` with pattern `single_asn` | suppressed `single_asn` |
| `target_asn`, `target_country` | informational anomaly |
| no affected target left after removing targets that fail everywhere | suppressed `targets_fail_everywhere` |
| hard failure with fewer than `hard_failure_min_asns` affected nodes | suppressed `warm_up` |
| otherwise | observer anomaly, severity below |

A suppressed signal counts as `ok` for an open anomaly with the same fingerprint.

## Missing data

Missing data is not success:

- A signal without enough data is `insufficient_data` (too few samples, no baseline, collapsed
  volume, a known series without rows, a candidate beyond `max_candidates`). It never opens and
  never closes an anomaly, and it resets the recovery timer.
- Failed pings do not count as packet loss, so loss does not repeat the availability signal.
- An anomaly without usable data closes after `stale_close_sec` (6 h) since it last fired, with
  reason `no_data`, not `recovered`.

### Platform gate

Before any series rule the pass checks the platform:

| Reason | Condition |
|---|---|
| `ingest_lag` | ingest lag above `platform_ingest_lag_sec` (300 s) |
| `ingest_stalled` | derived only: no row in `agg_global_1m` in the last 24 hours while an online node has delivered before |
| `mass_offline` | at least `platform_mass_offline_min_nodes` (5) nodes went offline within `platform_mass_offline_window_sec` (600 s), and they are at least `platform_mass_offline_share` (0.3) of the fleet (nodes `online`, `degraded`, `updating` and recently `offline`) |
| `volume_collapse` | target volume of the window below `platform_min_volume_ratio` (0.5) of the expected global volume. Only checked when the global baseline is known, the expected volume is at least `coverage_min_expected` and the `target` kind was not truncated |

With `PlatformHealth` wired, lag and mass offline come from `IngestLagSec()` and
`MassOfflineActive()`, and `details.platform.source` is `platform_health`. Without it, the lag is
the age of the end of the newest minute of `agg_global_1m` (bucketed by `received_at`), mass
offline is computed from `nodes`, and the source is `derived`. The node counts in the details are
always computed from `nodes`.

When a reason applies, the pass pauses: no series is evaluated, nothing is corroborated, and a
single `measurement_infrastructure` anomaly (scope `global`, id `platform`, severity `minor`)
opens at once. All other open anomalies are held with state `paused`: they neither close as
recovered nor as stale.

## Hysteresis

| Step | Rule |
|---|---|
| open | a signal must fire for `open_min_duration_sec` (50 s, two passes at the default cadence) before a row is written. The pending timer is kept in memory of the process and dropped when the signal is missing in a pass. Routing, status page, external signal and platform anomalies open at once |
| update | while firing, the row gets the new window, values, severity, independence counts and details. `details.hysteresis.passes` counts the passes |
| recover | an open anomaly without a candidate needs state `ok` for `recovery_sec` (180 s) without a break. `insufficient_data` or `paused` resets the timer. The start is stored in `details.hysteresis.clear_since` |
| stale | `insufficient_data` (not `paused`) for `stale_close_sec` since `last_firing_at` |

Event families (`dropout`, `routing`, `external`, `path`, `platform`) count as `ok` as soon as the
pass no longer produces them.

Close reasons (`details.close_reason`):

| Reason | When |
|---|---|
| `recovered` | the recovery window passed |
| `event_over` | the recovery window passed for an event family |
| `no_data` | stale close |

## Severity

| Anomaly | Severity |
|---|---|
| target, availability or divergence | `critical`: kind `unreachable`, at least `severity_critical_min_asns` (5) affected ASNs and affected share at least `severity_critical_share` (0.8) (divergence is capped at `major`). `major`: share at least `severity_major_share` (0.5) and at least `severity_min_asns` (3) ASNs. `moderate`: share at least `severity_moderate_share` (0.25) and at least `severity_min_asns` ASNs. Else `minor` |
| target, latency or loss | `moderate` when effect is at least `severity_moderate_effect` (1), share at least `severity_major_share` (0.5) and at least `severity_min_asns` (3) ASNs. Else `minor`. The effect of a latency shift is its relative change (1 = doubled), the effect of loss is the increase in percentage points divided by 100, so loss reaches `moderate` only at +100 points and is `minor` in practice |
| `asn`, `country` (pooled) | `major`: kind `unreachable`, share at least `observer_major_share` (0.8) and at least `observer_min_target_networks` (3) target networks. `moderate`: share at least `observer_moderate_share` (0.5) and at least `observer_min_target_networks` target networks. Else `minor` |
| `target_asn`, `target_country`, redirected to an ASN | `informational` |
| provider | the highest severity of the target availability anomalies of its targets |
| category | `informational` |
| `node_failure` | `minor` for a trusted node, else `informational`. Single node pattern: `informational` |
| `node_dropout` | `minor` |
| `path_change`, routing kinds, `external_status`, `external_signal`, `coverage_drop` | `informational` |
| `measurement_infrastructure` | `minor` |

All thresholds of this table are settings. Severity can rise and fall while an anomaly is open.

## Explainability

Columns: `kind`, `metric`, `observed`, `baseline`, `deviation` (robust z, or minus the
two-proportion z for divergence and node failure), `nodes_affected`, `nodes_observing`,
`asns_affected`, `countries_affected`, `window_start`, `window_end`. Values that are not finite
are `NULL`.

`details`:

| Field | Content |
|---|---|
| `family`, `type`, `rule` | the family, the measurement type, the rule that fired |
| `explanation` | the rule in English sentences with its numbers |
| `thresholds` | the settings the rule used, for the success rule also the computed `bound` |
| `observed` | window length, total, failed, success rate with Wilson low and high, p50, p95, loss, recent total and failed |
| `baseline` | metric, location, scale (floored), samples, level (`hour_of_week`, `hour_of_day`, `trailing`, `none`) |
| `independence` | see Independence |
| `effect` | 0..1: relative drop of the success rate, relative latency change capped at 1, loss increase / 100, and so on |
| `impact` | `outage`, `degraded`, `unknown` |
| `warm_up` | the hard failure rule fired |
| `error_classes` | failures by error class |
| `by_ip_version` | totals and failures per IP version (availability and divergence) |
| `onset_at`, `last_bad_at` | start and last bad minute |
| `cumulative` | total and failed measurements from the onset to the last bad minute, each minute once |
| `peak` | the worst window while open (failure families: failed share, then affected nodes. Other families: highest p50) |
| `latency`, `routing`, `external`, `external_signal`, `path`, `dropout`, `platform` | the numbers of that family (`external` for status page events, `external_signal` for signals of external observatories) |
| `hysteresis` | `last_state` (`firing`, `ok`, `insufficient_data`, `paused`), `last_firing_at`, `clear_since`, `passes` |
| `close_reason` | see Hysteresis |
| `scope_label` | target name, "AS3320 Deutsche Telekom AG", provider name, node name |

## Statistics

`backend/internal/stats`:

| Function | Purpose |
|---|---|
| `Median`, `Quantile`, `MAD`, `RobustScale` | robust location and scale. Scale = `MADConsistency` (1.4826) times the MAD |
| `Floor`, `RobustZ` | the effective scale is `max(scale, Abs, Rel * abs(location))`, so constant series (MAD 0) do not give infinite z. z is bounded at plus or minus 1e6 |
| `EWMA` | exponentially weighted mean and variance |
| `Rolling` | fixed-size window over the last values |
| `SeasonalBuilder`, `Seasonal` | baseline with hour-of-week, hour-of-day and trailing levels, compact binary form |
| `Wilson` | Wilson score interval of a proportion, `(0, 1)` for n = 0 |
| `TwoProportionZ` | pooled two-proportion z, 0 when undefined |
| `DetectLevelShift`, `CompareWindows` | level shift between two windows |
| `Hysteresis` | open after a minimum duration, close after an unbroken recovery window, missing data holds |

Level shifts are found by a robust two-window comparison: the median after a split against the
median before it, in units of the floored robust scale of the part before. Among qualifying splits
the one with the smallest sum of absolute deviations from the two medians wins. CUSUM was not
chosen: it needs a clean sequential stream with known in-control mean and variance, not windowed
quantiles from rollups. It accumulates outliers unless the input is winsorized, while medians and
the MAD ignore single outliers. And it needs a drift parameter per series, while z, minimum
absolute and minimum relative change mean the same for a 2 ms and a 200 ms path.

## Benchmark

`backend/internal/intelligence/benchmark` measures one detector pass at a synthetic volume: 2,000
targets observed from 50 country and network combinations (25 countries, 2 ASNs each, 2 nodes per
ASN). It seeds a throwaway PostgreSQL and ClickHouse database (`testdb`, skipped when they are not
reachable), seven days of history around noon and one row per pair and minute around the test
period. It runs two rounds, `default_limits` and `all_series` (`max_series_per_scope` = 200000),
each with `RebuildBaselines`, a cold start pass and the phases `quiet`, `provider_failure` and
`network_outage`. Per pass it reports wall time, ClickHouse queries (with time and rows per
query), PostgreSQL statements, series and candidates.

It is not part of `go test ./...`. From `backend`:

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
go test ./internal/intelligence/benchmark/ -run '^$' -bench . -benchtime 6x -count=1 -timeout 60m
```

Every phase replays fixed minutes of the seeded data, one minute per iteration, so `-benchtime`
must be an iteration count of at most 6. `NETPULSE_BENCH_TARGETS` (at least 20) lowers the number
of targets for a quick check.

### Results

Run of 2026-12-04 on the development machine (AMD Ryzen 7 3700X, 8 cores, Windows 11, ClickHouse
26.8 and PostgreSQL 18 in Docker Desktop, shared with other work), 2,000 targets, 6 passes per
phase, mean per pass:

| Round | Phase | Wall time | ClickHouse queries | PostgreSQL statements | Series | Candidates |
|---|---|---|---|---|---|---|
| `default_limits` | `quiet` | 1.51 s | 4.2 | 10 | 44,482 | 0 |
| `default_limits` | `provider_failure` | 2.65 s | 6.5 | 30 | 44,482 | 93 |
| `default_limits` | `network_outage` | 1.85 s | 5.2 | 282 | 44,482 | 564 |
| `all_series` | `quiet` | 3.63 s | 5.2 | 11 | 154,482 | 2 |
| `all_series` | `provider_failure` | 6.13 s | 6.5 | 32 | 154,482 | 715 |
| `all_series` | `network_outage` | 5.34 s | 5.2 | 1,677 | 154,482 | 2,000 |

Every pass fits well within the one-minute cadence. The PostgreSQL statements grow with the
number of anomalies written (one upsert each).

## Settings

All under `intelligence.*` in `system_settings` (JSON number). Read at the start of every pass and
every baseline rebuild. Keys ending in `_sec` are seconds.

| Key | Default | Meaning |
|---|---|---|
| `interval_sec` | 60 | cadence of the detector pass |
| `watermark_sec` | 90 | the evaluation window ends this long before now, so late results are included |
| `window_sec` | 300 | length of the evaluation window (complete one-minute buckets) |
| `recent_sec` | 120 | last part of the window that must still show the problem |
| `max_series_per_scope` | 20000 | series evaluated per scope kind, largest volume first |
| `max_candidates` | 2000 | firing series per pass for which node perspectives are read |
| `min_samples` | 8 | measurements a series needs in the window to be evaluated |
| `min_recent_samples` | 3 | measurements needed in the recent part before it is consulted |
| `wilson_z` | 2.58 | z of the Wilson interval for success rates (2.58 is 99 %) |
| `recent_wilson_z` | 1.64 | z of the Wilson interval for the recent part of the window |
| `success_min_drop` | 0.05 | minimum absolute drop of the success rate below the baseline |
| `success_scale_k` | 3 | the drop must also exceed this many robust scales of the baseline |
| `unreachable_max_success` | 0.05 | success rate at or below which the kind is unreachable |
| `outage_min_failed_share` | 0.5 | failed share from which the impact is outage instead of degraded |
| `hard_failure_max_success` | 0.1 | success rate at or below which a series without baseline or in warm-up can alarm |
| `hard_failure_min_asns` | 3 | independent ASNs a hard failure needs (pooled country or ASN series: affected nodes) |
| `latency_z` | 4 | robust z-score of p50 or p95 against the baseline |
| `latency_min_rel` | 0.3 | minimum relative latency change |
| `latency_min_abs_ms` | 5 | minimum absolute latency change in milliseconds |
| `latency_min_samples` | 8 | latency values a series needs in the window |
| `mad_floor_rel` | 0.05 | floor of the robust latency scale relative to the baseline |
| `mad_floor_abs_ms` | 0.5 | absolute floor of the robust latency scale in milliseconds |
| `latency_ref_hours` | 24 | hours of per-node history used as the latency reference of a node |
| `latency_onset_minutes` | 30 | minutes searched for the start of a latency shift |
| `loss_min_increase_pct` | 5 | minimum increase of packet loss in percentage points |
| `loss_z` | 4 | robust z-score of packet loss against the baseline |
| `divergence_min_diff` | 0.1 | minimum difference between the success rates of IPv4 and IPv6 |
| `divergence_z` | 3 | z of the two-proportion test between IPv4 and IPv6 |
| `node_affected_fail_rate` | 0.3 | failure rate from which a node counts as affected |
| `node_min_failures` | 2 | failures a node needs to count as affected, unless all its measurements failed |
| `node_strong_min_failures` | 3 | failures from which a node outside the most affected network proves a second network on its own |
| `node_strong_fail_rate` | 0.5 | failure rate such a node needs as well |
| `node_fail_rate` | 0.5 | failure rate over all targets from which a node raises node_failure |
| `node_fail_z` | 4 | z of the two-proportion test of a node against all other nodes |
| `node_min_samples` | 10 | measurements a node needs in the window for node_failure |
| `node_min_targets` | 3 | distinct targets a node needs in the window for node_failure |
| `min_asns_target` | 2 | independent ASNs a target anomaly needs |
| `low_trust_weight` | 0.25 | weight of nodes with low trust, low data quality or in warm-up |
| `provider_min_targets` | 2 | targets of a provider with their own availability anomaly before the provider anomaly is raised |
| `category_min_targets` | 3 | targets of a category with their own availability anomaly before the category anomaly is raised |
| `severity_critical_min_asns` | 5 | affected ASNs for a critical target anomaly (kind unreachable) |
| `severity_critical_share` | 0.8 | affected share of the observing nodes for a critical target anomaly |
| `severity_major_share` | 0.5 | affected share for a major target availability anomaly |
| `severity_moderate_share` | 0.25 | affected share for a moderate target availability anomaly |
| `severity_min_asns` | 3 | affected ASNs a target anomaly needs above minor |
| `severity_moderate_effect` | 1 | effect a latency or loss anomaly needs for moderate |
| `observer_major_share` | 0.8 | affected share for a major pooled country or ASN anomaly (kind unreachable) |
| `observer_moderate_share` | 0.5 | affected share for a moderate pooled country or ASN anomaly |
| `observer_min_target_networks` | 3 | distinct target networks a pooled country or ASN anomaly needs above minor |
| `warmup_sec` | 172800 | age below which a target, series or node is in warm-up (48 h) |
| `open_min_duration_sec` | 50 | a signal must fire this long before an anomaly opens (two passes at the default cadence) |
| `recovery_sec` | 180 | a signal must be back within bounds this long before the anomaly closes |
| `stale_close_sec` | 21600 | an anomaly without usable data closes after this time with reason no_data (6 h) |
| `volume_collapse_ratio` | 0.25 | share of the expected volume below which a series is insufficient data |
| `coverage_min_expected` | 20 | expected measurements per window a series needs before a collapse is reported |
| `volume_ref_hours` | 6 | hours of history that define the expected volume |
| `baseline_days` | 28 | days of agg_1h history for seasonal baselines |
| `baseline_cross_days` | 28 | days of history for the target by country and target by ASN series. Below 14 they get no hour-of-week level |
| `baseline_trailing_hours` | 24 | hours of agg_5m history for the trailing baseline |
| `baseline_rebuild_sec` | 21600 | interval of the baseline rebuild (6 h) |
| `baseline_min_bucket_samples` | 3 | measurements a history bucket needs to count as a baseline sample |
| `baseline_min_hour_of_week` | 2 | samples an hour-of-week bucket needs |
| `baseline_min_hour_of_day` | 5 | samples an hour-of-day bucket needs |
| `baseline_min_trailing` | 6 | samples the trailing baseline needs |
| `path_change_window_sec` | 900 | window in which traceroute path changes are counted |
| `path_change_interval_sec` | 300 | how often traceroutes are evaluated |
| `path_change_baseline_days` | 7 | days whose AS path hashes count as known |
| `path_change_min_pairs` | 5 | node-target pairs with a new path needed for a burst |
| `path_change_min_share` | 0.3 | share of the observed pairs that must have a new path |
| `dropout_window_sec` | 600 | nodes that went offline within this time count as dropping out together |
| `dropout_min_nodes` | 3 | offline nodes of one country or ASN needed for node_dropout |
| `dropout_min_share` | 0.5 | share of the nodes of the country or ASN that must be offline |
| `platform_ingest_lag_sec` | 300 | ingest lag above which the detectors pause |
| `platform_mass_offline_share` | 0.3 | share of all nodes going offline together that counts as a platform problem |
| `platform_mass_offline_min_nodes` | 5 | minimum number of nodes for the mass offline condition |
| `platform_mass_offline_window_sec` | 600 | status changes to offline within this time count for mass offline |
| `platform_min_volume_ratio` | 0.5 | share of the expected global volume below which the detectors pause |
| `routing_lookback_sec` | 1800 | notable routing events of this age are kept as open anomalies |
| `external_max_age_sec` | 604800 | unresolved status page events older than this are ignored (7 days). An ongoing external signal counts only while its source synced successfully within this time |
| `external_signal_grace_sec` | 1800 | ended signals of external observatories are kept this long, so they can still support an incident they overlapped |
| `external_signal_max` | 2000 | external signals read per pass at most, newest first |
