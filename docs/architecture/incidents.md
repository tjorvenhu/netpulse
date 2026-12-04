# Incident correlation engine

Package `backend/internal/incidents`. It turns open anomalies into incidents, runs their
lifecycle, writes the timeline and the evidence, generates all texts from templates and asks for
bounded diagnostics. It never calls a language model and never states a cause that was not
confirmed.

Input: the `anomalies` table, written by `backend/internal/intelligence` (contract:
`backend/internal/intelligence/anomaly`). Output: `incidents`, `incident_events`,
`incident_evidence`, `incident_entities` in PostgreSQL, `incident_snapshots` in ClickHouse, and
events on `np.events.incident.created|updated|resolved`.

## Loop

`Engine.Run(ctx)` evaluates every `incidents.interval_sec` (default 30 s). One pass holds the
PostgreSQL advisory lock `0x4e505f494e43` (`pg_try_advisory_lock`), so only one process
correlates at a time. A process that does not get the lock skips the pass. `Engine.Status()`
returns last run, duration, anomalies and incidents evaluated, errors. The same state is written
to `intelligence_loop_state` (row `incidents`).

One pass:

1. Load settings, context (targets, providers), open anomalies, anomalies linked to open
   incidents, open incidents, incidents resolved within the flap window.
2. `Correlate` (pure): group anomalies, pick the correlation key and the category.
3. Per group: find the open incident with that key, or reopen a recently resolved one, or create
   one. Merge incidents that converged.
4. `Assess` (pure): coverage numbers, impact, confidence, severity, visibility.
5. `NextState` (pure): lifecycle transition.
6. Texts (pure): title, summary, analysis.
7. Write the incident, events, evidence, entities. Request diagnostics, fold diagnostic results.
8. Incidents without a group: lifecycle with "no active signal".
9. Snapshots, events to the publisher.

## Which anomalies can carry an incident

| Anomaly | Role |
|---|---|
| family `availability`, `latency`, `loss`, `divergence` with scope `target`, severity `minor` or higher | primary, target side |
| the same families with scope `asn` or `country`, family `dropout` | primary, observer side |
| scope `provider` | primary, provider side |
| family `platform` | primary, platform incident |
| family `routing`, `external`, `path` | corroborating only, never opens an incident |
| scope `node`, scope `category`, family `coverage`, family `node` | never part of an incident |
| severity `informational` | counts only for the observer rules below |

A single timeout cannot create an incident: the detectors need a minimum number of samples, a
Wilson interval below the baseline and at least two passes before an anomaly exists, and a
target anomaly above `informational` needs two independent ASNs.

## Correlation rules

Rules run in this order. The rule that formed the group is stored in `analysis.rule` and
listed in `analysis.explanation`.

| Rule | Condition | Correlation key | Side |
|---|---|---|---|
| `platform` | an open `measurement_infrastructure` anomaly | `platform` | platform |
| `observer_asn` | for one ASN: a pooled anomaly (no `dimension.target_id`) of severity `minor` or higher, or anomalies for at least `incidents.observer_min_targets` (3) distinct targets | `asn:<asn>` | observer |
| `observer_country` | the same for one country | `country:<CC>` | observer |
| `target` | at least one primary target anomaly | `target:<uuid>` | target |
| `provider` | an open provider anomaly, or target groups for at least `incidents.provider_min_targets` (2) targets of one provider that are at least `incidents.provider_min_share` (0.5) of its monitored targets | `provider:<slug>` | target |
| `global` | target groups for at least `incidents.global_min_targets` (10) targets, at least `incidents.global_min_share` (0.5) of all monitored targets, from at least 3 providers | `global` | target |

Rules are sticky: while an incident with key `provider:<slug>`, `asn:<asn>`, `country:<CC>` or
`global` is open, matching anomalies join it even if the threshold is no longer met. This keeps
one incident from splitting when the first target recovers.

Time proximity is given by construction: only open anomalies are grouped, and an anomaly closes
`intelligence.recovery_sec` after its signal ended.

Corroborating anomalies attach to every group they overlap with:

- `external` (status page of provider P): groups with key `provider:P` and target groups whose
  target belongs to P.
- `external`, kind `external_signal` (outage signal of an external observatory, IODA or Cloudflare
  Radar, for a network or a country): an observer ASN group of that network; an observer country
  group of that country, or of a network among the affected ASNs of its primary anomalies; a
  target side group whose target is in that network, or whose primary anomalies list that network
  among the affected ASNs. A country alone does not attach to the target side: a target seen
  failing from many countries is not explained by an outage in one of them. A signal that ended
  before the earliest onset of the group does not attach. `Correlate` never forms a group from
  signals, so a signal alone never opens an incident.
- `routing`: groups with a target listed in `details.routing.related_targets`, a target whose ASN
  is the origin or the previous origin, or an observer group for an ASN in
  `details.routing.related_asns`.
- `path`: the group of the target (or of the observer ASN) the path changes belong to.

### Category

The category is chosen from the families present in the group. The rule is stored in
`analysis.category_rule`.

| Order | Condition | Category | Rule |
|---|---|---|---|
| 1 | platform group | `measurement_infrastructure` | `platform` |
| 2 | global group | `global_internet_outage` | `global` |
| 3 | observer ASN group | `isp_outage` (only latency: `elevated_latency`, only loss: `packet_loss`) | `observer_asn` |
| 4 | observer country group | `regional_internet_outage` (same exceptions) | `observer_country` |
| 5 | corroborating `bgp_origin_change` or `rpki_invalid` on a related prefix | `potential_bgp_hijack` | `origin_change_on_related_prefix` |
| 6 | corroborating `bgp_mass_withdrawal` or `bgp_leak_suspected` | `routing_anomaly` | `routing_event_on_related_prefix` |
| 7 | `ipv6_divergence` present, IPv4 failure share at most `incidents.ip_family_healthy_max_failed` (0.1) | `ipv6_connectivity` | `only_ipv6_affected` |
| 8 | the mirror image for IPv4 | `ipv4_connectivity` | `only_ipv4_affected` |
| 9 | no availability anomaly, loss present | `packet_loss` | `loss_without_failures` |
| 10 | no availability anomaly, only latency | `elevated_latency` | `latency_without_loss` |
| 11 | all availability anomalies are `tls_failure` | `tls_infrastructure` | `tls_failures_only` |
| 12 | by target category: `dns_resolver` gives `dns_resolver_outage`, `dns_root`, `dns_tld`, `dns_authoritative` give `authoritative_dns_issue`, `cdn` gives `cdn_degradation`, `cloud` gives `cloud_region_outage`, `ixp` gives `datacenter_connectivity`, `isp` gives `isp_outage`, everything else `service_outage` | | `target_category` |

Categories 5 and 6 are suspicions. Title and hypotheses say "concurrent routing change", never
"caused by". A category change on an open incident is logged as a `note` event.

## Deduplication, merging, reopening

- One open incident per `correlation_key` (unique index `incidents_open_key_idx`).
- When a group absorbs other keys (a provider group absorbs its target groups, the global group
  absorbs everything on the target side), the oldest open incident among them survives and takes
  the new key. The others are closed with status `resolved`, `visibility = 'internal'`,
  `analysis.merged_into = <public id>`, and both sides get a `merged` event. Anomalies and
  evidence move to the survivor.
- When a group has no open incident but an incident with the same key was resolved less than
  `incidents.flap_window_sec` (1800) ago, that incident is reopened (`reopened` event, status
  `confirmed` if it had been confirmed, else `suspected`). Incidents closed by an operator or by
  a merge are never reopened.
- Anomalies that are still open and linked to an incident an operator closed are ignored until
  they close. Otherwise the same episode would open a new incident a minute later.

## Lifecycle

```
suspected ──diagnostics requested──▶ investigating
suspected | investigating ──duration ≥ confirm_min_duration and independence met, or operator──▶ confirmed
suspected | investigating ──signals gone, age ≤ false_positive_max_age──▶ false_positive (quiet)
suspected | investigating ──signals gone, older──▶ monitoring
confirmed ──signals gone──▶ monitoring (recovering_since = now)
monitoring ──signals back──▶ confirmed (or the unconfirmed state it had)
monitoring ──normal for recovery_window──▶ resolved
resolved ──signals back within flap_window──▶ reopened
```

- "Signals gone" means: no open primary anomaly in the group. The detectors close an anomaly only
  after `intelligence.recovery_sec` of data within bounds. Missing data never closes an anomaly as
  recovered, so missing data never moves an incident towards `resolved`. An anomaly closed with
  `close_reason = no_data` ends the signal, and the recovery event says that data ended, not that
  the service recovered.
- Duration is measured from `started_at`, the earliest `details.onset_at` of the primary anomalies.
- Independence for confirmation: target side and global: at least `incidents.confirm_min_asns`
  (3) independent affected ASNs. Observer side: at least `incidents.observer_min_nodes` (3)
  affected nodes and failing targets in at least `incidents.observer_min_target_networks` (3)
  distinct target networks. Platform: duration only.
- An incident that is not confirmed and has a confidence below
  `incidents.public_confidence_floor` (0.5) has `visibility = 'internal'`. Severity
  `informational` and the category `measurement_infrastructure` are always internal. An incident
  that was public once stays public.
- An automatic `false_positive` is quiet: its event is not public and the visibility stays as it
  was (internal unless it had crossed the floor).
- While a platform incident or a `measurement_infrastructure` anomaly is open, no new incident
  other than the platform incident is created and no other incident changes state automatically.

Every status change writes an `incident_events` row (`detected`, `status_change`,
`recovery_started`, `resolved`, `reopened`), every severity change a `severity_change` row.

## Confidence

```
confidence = 0.40*P + 0.20*E + 0.15*D + 0.10*C + 0.15*Q        (rounded to two decimals)

P  independent perspectives
   target side:   0.6*min(1, A/5) + 0.2*min(1, K/3) + 0.2*(A/O)
                  A = independent affected ASNs (reliable nodes, one per /24)
                  K = affected countries, O = ASNs observing
   observer side: 0.5*min(1, N/5) + 0.5*min(1, T/5)
                  N = affected nodes in the network or country, T = distinct target networks failing
E  effect size: largest details.effect of the primary anomalies (0..1)
D  duration: min(1, seconds since started_at / 600)
C  corroboration: min(1, 0.5*[routing event] + 0.5*[status page event or external signal] + 0.3*[path change burst])
Q  coverage and data quality: min(1, nodes_observing/10) * (reliable affected nodes / affected nodes)
```

Caps: evidence that is only `node_dropout` gives at most 0.40 (offline nodes are missing data).
A group whose primary anomalies are all `informational` gives at most 0.45. The platform incident
has a fixed confidence of 0.90 when `PlatformHealth` reported it and 0.75 when it was derived
from data.

## Severity

```
score = I * (0.4 + 0.6*B) * F

I  impact weight: outage 1.0, degraded availability or IP family divergence 0.6, packet loss
   only 0.4, latency only 0.3 (0.45 when the median at least tripled), dropout only 0.2
B  breadth: share of observing networks affected, max(A/O, countries affected / countries observing)
   observer side: affected nodes / observing nodes of that network or country
F  priority factor: 0.5 + (highest target priority)/100, observer side 1.0

critical >= 0.85, major >= 0.60, moderate >= 0.35, minor >= 0.10, else informational
```

`impact` is `outage` when a primary availability anomaly reports `details.impact = outage`
(failed share of the worst window at least `intelligence.outage_min_failed_share`), `unknown`
when the evidence is only node dropout, else `degraded`. The platform incident is `minor`, or
`moderate` when ingest is stalled or two reasons apply. The four thresholds are settings.

## Records

- `public_id`: `NP-<year>-<6 digits>` from `nextval('incident_public_seq')`, year of `detected_at` in UTC.
- `incident_events`: timeline, one row per state change, severity change, merge, diagnosis and new evidence.
- `incident_evidence`: one row per linked anomaly (kind `anomaly`, `bgp_event`,
  `traceroute_change`, `external_status`, `node_dropout`), updated while the anomaly is open,
  classification `observation`. One row per hypothesis rule (kind `measurement_summary`,
  classification `hypothesis`). Diagnostic findings are `diagnostic_result`. A linked status page
  event that names the cause is `confirmed`. A linked signal of an external observatory is kind
  `external_status` with classification `observation` (somebody else's measurement, not an official
  statement of the provider). Its `data` carries `anomaly_kind = external_signal`, `signal_id`,
  `source_id`, `source`, `license`, `attribution` and `url`. It adds an `evidence_added` timeline
  event, not `external_status`, and it never becomes `analysis.confirmed_cause`.
- `incident_entities`: targets, providers, ASNs, countries, prefixes with role `affected`,
  `suspected_origin` or `related`. On observer incidents the failing targets are `related`, not
  `affected`: the target is not blamed.
- Denormalized arrays on `incidents`: `affected_countries` and `affected_asns` are the countries
  and networks of the nodes that see the problem, `affected_targets` and `affected_providers` are
  filled on the target side only.
- `incident_snapshots` (ClickHouse): one row per open incident every
  `incidents.snapshot_interval_sec` (300) and at every status change.

## Texts

Titles, summaries and `analysis` come from templates in `text.go`. All text is English and
plain. No dashes as punctuation.

- `analysis.observations`: measured facts with numbers and coverage, one per linked anomaly, for
  example "DNS queries to Quad9 failed for 41 % of 112 measurements between 14:02 and 14:09 UTC.
  At the peak, 14 of 31 nodes in 9 networks saw failures." Measurement counts are cumulative
  since the onset, node and network counts are from the worst window.
- `analysis.hypotheses`: possibilities derived from rules, each worded as a suggestion
  ("The pattern is limited to nodes in AS3320, which suggests a problem in or near that network.").
- `analysis.confirmed_cause`: `null` unless an operator set it (`SetConfirmedCause`) or an
  official status page event is linked. Then the title of the event is quoted with its source and
  URL.
- `analysis.explanation`: the rules that fired with their thresholds: the detector rule of every
  primary anomaly (`details.explanation`), the correlation rule, the category rule, the
  confirmation rule, the confidence and severity terms.

Additional keys in `analysis` (additive to the API contract): `rule`, `category_rule`,
`confidence_terms`, `severity_terms`, `diagnostics`, `merged_into`, `closed_by`,
`confirmed_cause_source`.

### Texts in other languages

Every template has a stable key. `title()`, `observationFor()`, `Hypotheses()` and `SummaryText()`
return the English sentence and the same sentence as `loctext.LocalizedText` `{key, params}`
(package `internal/loctext`). The English templates of the keys live in
`packages/i18n/src/messages/en/texts.ts`, the German ones next to it. Params are structured values
(numbers, names, prefixes, codes, RFC 3339 times, nested texts), never parts of a sentence.

- Stored in the `analysis` JSONB, no migration: `title_text`, `summary_text`,
  `observations_text` and `hypotheses_text` (the last two parallel to their English lists). The
  NATS incident event carries `title_text`. The API serves them as described in
  `docs/api/contract.md`, section "Generated sentences as keys".
- A sentence without a key form gets null: an error class or routing kind the dictionary has no
  word for, a routing event stored before it had `summary_text`, a diagnosis finding of an
  incident whose scope label has no key form. A client then shows the English sentence.
  Incidents stored before the keys existed have none at all and stay English until the engine
  writes them again.
- An operator edit of title, summary, observations or hypotheses drops the key form of what it
  changed, so a client does not show the old sentence in another language.
- `analysis.explanation` stays English. It quotes rule names, thresholds and detector
  explanations for operators.
- `testdata/texts.golden.json` holds every sentence of the text tests with its key form
  (`go test ./internal/incidents -update` rewrites it). `packages/i18n/src/texts.test.ts` renders
  each one from the English dictionary and compares it with the English sentence, so the
  templates cannot drift apart. Changing a sentence here means changing the template there.

### Hypothesis rules

| Rule | Condition | Text says |
|---|---|---|
| `limited_to_asn` | observer ASN group | limited to nodes in that AS, suggests a problem in or near that network |
| `limited_to_country` | observer country group | limited to nodes in that country across several networks, suggests a regional problem |
| `seen_from_many_networks` | target side, at least half of the observing ASNs affected | suggests a problem at the target or close to it |
| `partial` | target side, fewer than half affected | suggests a partial or regional problem |
| `ipv6_only`, `ipv4_only` | category rule 7 or 8 | one IP family works, the other fails |
| `latency_without_loss` | category rule 10 | suggests congestion or a longer path, not an outage |
| `provider_wide` | provider group | several targets of one provider at once |
| `dns_timeouts`, `dns_servfail` | DNS failures, one class at least 60 % | resolver not answering, or answering with errors |
| `routing_change`, `origin_change` | corroborating routing anomaly | concurrent routing change, may be related, not confirmed |
| `dropout_only` | only node dropout | offline nodes are missing data, not proof of an outage |
| diagnosis rules | see below | |

## Diagnosis

When an incident is created (and once more when it is reopened), the engine sends one
`DiagnosticsRequest` through the `Diagnostics` interface, if one is wired:

- the affected targets (at most `incidents.diagnostics_max_targets`, 5),
- up to `incidents.diagnostics_max_comparison_targets` (3) healthy targets of the same category
  from other providers (alternative resolvers),
- affected countries and ASNs, so the scheduler can pick nodes inside and outside the area,
- measurement types by category (DNS: `dns`, `ping`, `traceroute`. HTTP and TLS: `tcp`, `tls`,
  `http`, `traceroute`. Latency and loss: `ping`, `traceroute`),
- both IP versions,
- `MaxJobs = incidents.diagnostics_max_jobs` (24).

Caps: `incidents.diagnostics_max_requests_per_incident` (2) and
`incidents.diagnostics_max_requests_per_hour` (30, all incidents). A successful request moves a
`suspected` incident to `investigating`.

Results arrive as normal measurements with `job_id` set. For
`incidents.diagnostics_result_window_sec` (1800) after a request the engine reads job results for
the requested targets from `measurements` and `traceroutes` and derives findings:

| Rule | Condition | Finding |
|---|---|---|
| `tcp_ok_tls_or_http_fails` | TCP connect succeeds at least 80 %, TLS or HTTP fails at least 50 % | points at the TLS or application layer |
| `ipv4_ok_ipv6_fails` (and the mirror) | one family succeeds at least 80 %, the other fails at least 50 % | one IP family works, the other fails |
| `alternatives_ok` | comparison targets succeed at least 80 % from the affected area | points at the target, not at the access networks |
| `alternatives_fail` | comparison targets fail at least 50 % from the affected area | points at the affected networks |
| `inside_fails_outside_ok` | target fails at least 50 % inside, succeeds at least 80 % outside | limited to the affected area |
| `path_changed` | a diagnostic traceroute has an AS path that differs from the last path before the incident | "path changed at AS hop N" |

Every finding needs at least `incidents.diagnostics_min_results` (3) results on each side it
compares. Findings are evidence rows (`diagnostic_result`), a `diagnosis` event and a hypothesis.

## Operator actions

`Confirm`, `MarkFalsePositive`, `Resolve`, `SetConfirmedCause` on the engine write the same rows
an automatic transition writes, with `actor_user_id`. The engine also respects a status that was
changed directly in the table.

## Settings

All under `incidents.*` in `system_settings` (JSON number or boolean). Read at the start of every pass.

| Key | Default | Meaning |
|---|---|---|
| `interval_sec` | 30 | loop interval |
| `confirm_min_duration_sec` | 180 | minimum duration before `confirmed` |
| `confirm_min_asns` | 3 | independent affected ASNs for `confirmed` (target side) |
| `observer_min_targets` | 3 | distinct failing targets for an observer incident without a pooled anomaly |
| `observer_min_nodes` | 3 | affected nodes for confirming an observer incident |
| `observer_min_target_networks` | 3 | distinct target networks for confirming an observer incident |
| `provider_min_targets` | 2 | targets of one provider for a provider incident |
| `provider_min_share` | 0.5 | share of the provider's monitored targets |
| `global_min_targets` | 10 | targets for a global incident |
| `global_min_share` | 0.5 | share of all monitored targets |
| `ip_family_healthy_max_failed` | 0.1 | failure share below which the other IP family counts as healthy |
| `recovery_window_sec` | 600 | time in `monitoring` before `resolved` |
| `flap_window_sec` | 1800 | reopen instead of a new incident within this time after `resolved` |
| `false_positive_max_age_sec` | 900 | unconfirmed incidents whose signals end within this age become `false_positive` |
| `public_confidence_floor` | 0.5 | unconfirmed incidents below it stay internal |
| `severity_critical`, `severity_major`, `severity_moderate`, `severity_minor` | 0.85, 0.60, 0.35, 0.10 | score thresholds |
| `snapshot_interval_sec` | 300 | interval of `incident_snapshots` rows |
| `diagnostics_enabled` | true | request diagnostics at all |
| `diagnostics_max_jobs` | 24 | `MaxJobs` of one request |
| `diagnostics_max_targets` | 5 | affected targets per request |
| `diagnostics_max_comparison_targets` | 3 | comparison targets per request |
| `diagnostics_max_requests_per_incident` | 2 | requests per incident |
| `diagnostics_max_requests_per_hour` | 30 | requests per hour, all incidents |
| `diagnostics_result_window_sec` | 1800 | how long results are folded after a request |
| `diagnostics_min_results` | 3 | results needed on each side of a finding |
