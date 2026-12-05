# HTTP API contract

Three API surfaces are served by the same `netpulse-server` binary.

| Surface | Prefix | Audience | Auth |
|---|---|---|---|
| Agent API | `/agent/v1` | measurement agents | Ed25519 request signatures (`protocol/`) |
| Public API | `/api/v1` | website, third parties | none, optional API key, session cookie for `/me` |
| Admin API | `/api/admin/v1` | operations center | session cookie with role and MFA |
| MCP endpoint | `/api/admin/v1/mcp` | AI assistants (Claude Code), read only | operator access token `npo_...`, see `mcp.md` |

JSON shapes: `packages/api-client/src/types.ts` (public and admin), `protocol/` (agent).
The machine readable form is `backend/api/openapi.yaml`, served at `/api/v1/openapi.json`.

## Conventions

- Success: `200` with `Envelope<T>` (`{data, meta, page?}`). Create returns `201`. Delete returns `204`.
- Error: `application/problem+json` with `Problem`. Codes: `validation` 400, `unauthenticated` 401,
  `mfa_required` 401, `forbidden` 403, `not_found` 404, `conflict` 409, `too_large` 413,
  `rate_limited` 429 (with `Retry-After`), `unavailable` 503.
- Lists: `?limit=` (default 50, max 200) and `?cursor=`. Lists that sort on request take
  `?sort=field` or `?sort=-field`. The accepted values and the default of each list are the
  `enum` and `default` of its `sort` parameter in `backend/api/openapi.yaml`; an unknown value is
  `400 validation` with the field `sort`. Rows without a value come last in both directions, ties
  are broken by the row ID, and a cursor belongs to the order it was issued for (another order
  answers `400`). Which lists keep a fixed order is listed under "Additions" below.
  `/countries` and `/discovery/sources` are not paginated. Filters are plain query parameters, repeated or comma separated for several values,
  where the route documents it; the community needs filters take one value each.
- Time ranges: `?range=24h` (`1h, 6h, 24h, 7d, 30d, 90d`) or `?from=&to=` in RFC 3339. The server
  picks the resolution and reports it. Public queries are capped: at most 500 points per series,
  at most 20 series, 10 s query timeout, 1 GB memory per query.
- Caching: public GET responses carry `Cache-Control: public, max-age=N` (N between 5 and 300)
  and an `ETag`.
- Rate limits: per IP for anonymous callers, per key for API keys. Headers `RateLimit-Limit`,
  `RateLimit-Remaining`, `RateLimit-Reset`.
- Sessions: cookie `np_session`, in the admin API `np_admin_session` (path `/`, HttpOnly, Secure, SameSite=Lax). Every mutating request must carry
  `X-NP-CSRF: 1` and an `Origin` that matches a configured site URL.
- API keys: `Authorization: Bearer np_<prefix>_<secret>`.
- Public responses never contain node IP addresses, hostnames, exact coordinates of community
  nodes, owner data or internal node names. Public node data is aggregated (`ProbeCell`).
- Minimum group: a breakdown by country, region, continent, network or network type leaves out
  groups below `NETPULSE_PRIVACY_MIN_GROUP` community nodes or operators. `meta.privacy =
  {min_group, suppressed}` says how many groups an answer withheld. `CountryState.suppressed` and
  `NetworkSummary.suppressed` mark entries that are listed without their numbers: their counts are
  0 and mean withheld, never "no nodes" (`privacy-aggregation.md`).
- Field errors of a `Problem` may carry a `code` for messages that clients translate, today
  `reserved_name` and `name_not_allowed` for handles and display names.

## Public API (`/api/v1`)

| Method and path | Returns | Notes |
|---|---|---|
| GET `/meta` | `SiteMeta` | brand, URLs, install data, attributions |
| GET `/status` | `{platform, observed}` of `Overview` | cheap, cached 5 s |
| GET `/overview` | `Overview` | |
| GET `/globe?layers=` | `GlobeData` | layers: `nodes,anchors,incidents,links,facilities,countries,bgp` |
| GET `/stream` | SSE of `StreamEvent` | |
| GET `/timeseries/{metric}` | `TimeseriesResponse` | metric: `availability, latency, loss, measurements, nodes, dns_latency`. Filters: `target, category, country, asn, ip_version, type` |
| GET `/incidents` | `IncidentSummary[]` | filters: `status, severity, category, country, asn, from, to` |
| GET `/incidents/{id}` | `IncidentDetail` | id or public_id |
| GET `/incidents.rss` | RSS | |
| GET `/countries` | `CountrySummary[]` | |
| GET `/countries/{code}` | `CountryDetail` | |
| GET `/networks` | `NetworkSummary[]` | `?q=` search |
| GET `/networks/{asn}` | `NetworkDetail` | |
| GET `/dns` | `TargetStats[]` | resolvers, roots, TLD servers |
| GET `/dns/{slug}` | `TargetDetail` | |
| GET `/cloud` | `{provider, regions: TargetStats[]}[]` | |
| GET `/services` | `TargetStats[]` | |
| GET `/targets/{slug}` | `TargetDetail` | any public target |
| GET `/ixps`, `/ixps/{slug}` | registry entity with observations | `RegistryEntity` (types-public.ts) |
| GET `/coverage` | `CoverageReport` | |
| GET `/probes` | `ProbeCell[]` | aggregated |
| GET `/anchors` | `GlobePoint[]` | |
| GET `/routing/events` | `RoutingEventSummary[]` | |
| GET `/routing/stats` | `TimeseriesResponse` | announcements and withdrawals per minute |
| GET `/measurements` | aggregated rows | Explore backend: `group_by`, `metric`, filters, CSV with `Accept: text/csv`. `ExploreResult` (types-public.ts). Metrics `throughput_mbps` and `throughput_upload_mbps`: median Mbit/s of throughput tests, coverage judged on those tests alone (`privacy-aggregation.md`) |
| GET `/latency-matrix` | matrix of regions | `LatencyMatrix` (types-public.ts): `regions` plus one `MatrixCell` per measured pair (`from`, `to`), no 2D array |
| GET `/replay?at=` | `GlobeData` plus `Overview.stats` as of a past time | `Replay` (types-public.ts): `{at, snapshot_at, globe, stats}`. `snapshot_at: null` means no snapshot: node counts are not known |
| POST `/auth/register`, `/auth/login`, `/auth/logout`, `/auth/mfa/verify`, `/auth/password/forgot`, `/auth/password/reset` | `SessionInfo` where applicable | rate limited |
| GET `/me` | `SessionInfo` | |
| GET `/me/nodes`, GET/PATCH/DELETE `/me/nodes/{id}`, POST `/me/nodes/claim` | contributor view of own nodes | claim with one-time code |
| GET/POST/DELETE `/me/api-keys` | | |
| GET/POST/PATCH/DELETE `/me/notifications/channels`, `/me/notifications/rules` | | |
| POST `/me/notifications/channels/{id}/verify`, POST `/me/notifications/channels/{id}/confirm` | `VerifyChannelResult`, `Channel` | own channels only. 10 attempts per hour and account. `503` without the role `notify` in the process |
| GET `/me/export`, DELETE `/me` | data export and account deletion | the export carries the website saved views as `website_saved_views` (`UserSavedView[]`). DELETE: see "Data rights" below |
| GET `/me/deletion`, POST `/me/deletion/code`, POST `/account/deletion/cancel` | `AccountDeletionOptions`, `DeletionStatus` | see "Data rights" below |
| GET `/me/erasures`, POST `/me/nodes/{id}/erase-measurements` | `MeasurementErasure` | see "Data rights" below |
| GET/POST `/me/saved-views`, PATCH/DELETE `/me/saved-views/{id}` | `UserSavedView` | saved Explore views of the signed-in account. `?scope=` (today `explore`), `?sort=` (`name`, `created_at`, `updated_at`, default `name`). Name 1 to 80 characters on one line, unique per account and scope without regard to case (`409`). `query` is a JSON object of at most 8 KiB whose keys are the Explore parameters plus `view`, values a string (at most 200 characters) or a list of at most 100 strings. At most 50 views per account (`409`). Another account's view is `404`. Deleted with the account |
| GET/POST `/me/organizations`, GET/PATCH/DELETE `/me/organizations/{id}` and the routes below it, GET `/me/organization-invitations`, POST `/me/organization-invitations/{id}/accept`, `/decline` | organizations of the account | `api/organizations.md` |
| GET `/organizations`, `/organizations/{slug}` | `PublicOrganization` | only organizations that chose to show their name |
| POST `/reports` | opt-out and abuse reports | rate limited |
| GET `/install.sh`, `/install.ps1`, `/install/manifest.json` | install scripts generated from configuration (`install.sh` for Linux, `install.ps1` for Windows PowerShell, UTF-8 with byte order mark); newest available release of `?channel=` (stable, beta, canary) | `?format=text&os=&arch=` (`os` is `linux` or `windows`) returns `version`, `url`, `sha256`, `size` as `key=value` lines for the script. 404 `no_release` without a release. Only https artifacts with a valid SHA-256 are listed |

## Admin API (`/api/admin/v1`)

All routes need a session with scope `admin`. Administrators and super administrators need a
verified second factor. Every mutation writes an audit log entry.

| Area | Routes |
|---|---|
| Session | POST `/auth/login`, `/auth/mfa/verify`, `/auth/logout`. GET `/session`. POST `/auth/password/change`, `/auth/mfa/setup`, `/auth/mfa/enable`, `/auth/mfa/recovery-codes` (client: `adminApi.auth.passwordChange`, `mfaSetup`, `mfaEnable`, `mfaRecoveryCodes`, same shapes as on the public API) |
| Overview | GET `/overview` (`AdminOverview`, alert code `instance_silent` for a server process that stopped reporting), GET `/system/health` (`SystemHealth`, with `instances`: one `ServerInstance` per server process that wrote health reports, state `reporting`, `late` or `silent`, its components, last report and `silent_since`), POST `/system/instances/{instance}/retire` (`settings.write`: deletes the reports of a process that does not report any more and ends its problem; 404 unknown, 409 while it reports; returns the `ServerInstance`), GET `/stream` (SSE), GET `/search?q=` (`SearchResponse`, q 2 to 100 characters) |
| Nodes | GET `/nodes` (filters: `q, status, health, country, asn, network_type, ownership, role, trust_level, tag, version, group, ipv6`), GET `/nodes/{id}` (`AdminNodeDetail`), POST `/nodes/{id}/actions` (`NodeAction`), POST `/nodes/bulk` (`{ids, action}`), GET `/nodes/{id}/events`, `/nodes/{id}/assignments`, `/nodes/{id}/measurements`, `/nodes/{id}/metrics?range=`, GET `/nodes/{id}/commands` (`NodeCommand[]`: commands queued for the node that it has not fetched yet, oldest first, one page), GET `/nodes/{id}/networks` (`NodeNetworkObservation[]`, address history) and `/nodes/{id}/locations` (`NodeLocationObservation[]`), both newest first with cursor, GET `/nodes/{id}/explain?target=` (`NodeExplanation`: why the scheduler gives the node the target or not, planned now without writing), GET `/nodes/export.csv`, GET `/geo/cities?q=&country=&limit=` (`GeoCity[]`, gazetteer for `set_location`) |
| Enrollment | GET/POST/DELETE `/enrollment-tokens` |
| Groups and policies | CRUD `/node-groups`, GET `/node-groups/{id}/members`, POST `/node-groups/preview` (evaluate rules), CRUD `/policies` |
| Coverage | GET `/coverage` (`CoverageReport` with internal detail), GET `/regions`, `/networks` |
| Measurements | GET `/measurements` (live results, filters), CRUD `/plans`, POST `/plans/simulate` (`PlanSimulation`), POST `/plans/{id}/activate`, `/plans/{id}/pause`, GET `/scheduler` (`SchedulerStatus`), POST `/scheduler/run`, POST `/scheduler/emergency-stop`, `/scheduler/resume`, GET `/assignments` (filters `node, target, plan`), GET/POST `/jobs`, POST `/jobs/{id}/cancel`, CRUD `/campaigns` |
| Targets | CRUD `/targets`, GET `/targets/pending`, POST `/targets/{id}/review` (`{action, note}`), POST `/targets/{id}/validate`, POST `/targets/merge`, GET `/targets/{id}/history`, `/targets/{id}/nodes`, CRUD `/providers`, GET `/entities`, CRUD `/blocklist`, GET `/discovery/sources`, PATCH `/discovery/sources/{id}` (`{enabled}`, `settings.write`), POST `/discovery/sources/{id}/sync`, GET `/discovery/runs`, GET `/discovery/credentials` (`SourceCredential[]`, `settings.read`: one entry per credential slot of a source with `origin` `stored`, `environment` or `unset`, `hint` with at most the last four characters of a secret, `value` only for settings that are not secret), PUT `/discovery/sources/{id}/credentials/{key}` (`SourceCredentialInput` `{value}`, `settings.write`, write-only: returns `SourceCredentialChange` `{credential, sync_started}`, 400 with field `value` for an empty value, a length outside 8 to 1024 or whitespace in a secret, 404 unknown slot, 503 without a usable `NETPULSE_SECRET_KEY`), DELETE `/discovery/sources/{id}/credentials/{key}` (`settings.write`, 204, idempotent: the environment variable applies again). Set and clear are audited as `discovery.credential.set` and `discovery.credential.clear` without the value |
| Intelligence | GET `/incidents`, GET `/incidents/{id}`, POST `/incidents` (manual), PATCH `/incidents/{id}`, POST `/incidents/{id}/events` (note, status change), GET `/anomalies`, GET `/correlation` (engine state and rules), GET `/routing/events`, `/routing/watchlist` CRUD, GET `/external-status` |
| Operations | CRUD `/releases`, CRUD `/rollouts`, GET `/pipeline`, `/queues`, `/storage` (retention, sizes, growth), PATCH `/storage/retention`, GET `/logs`, GET/POST `/system/update` (server update through the host updater, see "Server updates" below) |
| Community | GET `/contributors`, `/registrations`, GET/PATCH `/reports`, GET `/trust` (score distribution, suspicious clusters, `sybil_groups`: the groups the trust engine flagged in its last run with members and evidence per indicator, `SybilGroup` in `types-admin.ts`) |
| Organizations | GET `/organizations` (`q, status, kind`), GET `/organizations/{id}`, PATCH `/organizations/{id}` (name, kind, public flag, suspend with reason, reinstate), DELETE `/organizations/{id}` (`{reason}`). Read `community.read`, change `community.write` |
| Data rights | GET `/account-deletions` (`PendingDeletion[]`), POST `/account-deletions/{id}/cancel`, `/account-deletions/{id}/execute` (`AccountDeletionExecuted`), GET `/erasures` (`kind, status, node`, cursor), GET `/erasures/{id}` (`MeasurementErasure`), POST `/nodes/{id}/erase-measurements`, POST `/blocklist/{id}/erase-measurements` |
| Administration | CRUD `/users`, GET `/roles`, CRUD `/api-keys`, GET `/audit-logs`, CRUD `/notifications/channels`, `/notifications/rules`, GET/PATCH `/settings`, CRUD `/saved-views` (`SavedView`, `scope` such as `admin.nodes`, table state in `query`) |
| Access tokens | GET `/operator-tokens` (`OperatorToken[]`, own tokens, newest first, at most 100), POST `/operator-tokens` (`OperatorTokenCreate` `{name, expires_in_days?, scope?}` 1 to 90, default 30, scope `read` (default) or `write`, returns `CreatedOperatorToken` with the token once, 409 at 10 active), DELETE `/operator-tokens/{id}` (own token only). Every staff role, session with second factor; scope `write` needs one of the permissions of the changing tools and a second factor on the account. The token works through `POST /mcp` only (`mcp.md`) |

## Roles

| Role | Can |
|---|---|
| anonymous | read the public API |
| contributor | manage own nodes, keys, notifications |
| analyst | read everything in the admin API, no mutations |
| operator | analyst plus node actions, target review, plans, incidents, campaigns |
| administrator | operator plus users (below administrator), settings, releases, enrollment tokens. MFA required |
| super_administrator | everything including roles, emergency stop reset, key rotation, server update. MFA required |

## Additions made while implementing the APIs

Nothing above was changed. What follows was added by the implementation of `/api/v1` and
`/api/admin/v1`; the complete and authoritative route list with request and response schemas is
`backend/api/openapi.yaml`, which is generated from the routes the server mounts.

Related documents: `docs/api/authentication.md` (sessions, second factor, roles, first
administrator), `docs/api/data-quality.md` (states, thresholds, freshness, query limits),
`docs/api/privacy-aggregation.md` (grid cells of the public API).

### Conventions

- Problem code `password_change_required` (403): the session must change its password before
  anything else (first login of the bootstrap administrator). `SessionInfo` carries the optional
  field `password_change_required: true` in that state. It is absent otherwise.
- `SessionInfo.mfa_setup_required: true` (optional, additive): admin scope only, the role
  requires a second factor (administrator and up) and the account has none yet. Every admin
  route except the session routes answers `mfa_required` (401) until a factor exists. Absent
  otherwise. The operations center sends such a session, and one with
  `password_change_required`, to `/setup`: new password first, then TOTP or a passkey, then the
  recovery codes. The session routes `POST /auth/password/change`, `/auth/mfa/setup` and
  `/auth/mfa/enable` work in that state.
- Requests whose result is delivered by mail answer `202` with `{status}`
  (`POST /auth/register`, `POST /auth/password/forgot`) and say the same for known and unknown
  addresses. Requests that only change state answer `204` (`POST /auth/logout`,
  `POST /auth/verify-email`, `POST /auth/password/reset`).
- A route that depends on a component that is not connected answers `503 unavailable` with a detail
  that names the component. In the OpenAPI document such routes carry `x-needs`.
- Every admin route names its permission in the OpenAPI document (`x-permission`).
- `?sort=` on lists. Server-side sorting with keyset pagination (`httpx.Keyset`: whitelisted
  SQL expressions only, the cursor carries order, sort key and row ID) is implemented for:
  - Admin: `/nodes`, `/nodes/export.csv`, `/node-groups`, `/node-groups/{id}/members`,
    `/nodes/{id}/events`, `/nodes/{id}/assignments`, `/policies`, `/enrollment-tokens`,
    `/regions`, `/networks`, `/targets`, `/targets/pending`, `/targets/{id}/nodes`,
    `/providers`, `/entities`, `/blocklist`, `/plans`, `/jobs`, `/assignments`, `/campaigns`,
    `/discovery/runs`, `/incidents`, `/anomalies`, `/external-status`, `/routing/watchlist`,
    `/releases`, `/rollouts`, `/users`, `/api-keys`, `/audit-logs`,
    `/notifications/deliveries`, `/organizations`, `/registrations`, `/reports`, `/saved-views`
    (not paginated, no default: without `sort` it keeps scope, then name).
  - Public: `/incidents`, `/networks`, `/ixps`, `/dns`, `/services`, `/measurements` (Explore,
    directional values only), `/me/saved-views`.
  - Community (`contract-community.md`): `/community/contributors`, public and admin
    `/community/needs`.

  The default of every list is its former fixed order, with two exceptions:
  `/nodes/{id}/assignments` now defaults to `target` (before: assignment ID, which carried no
  meaning), `/notifications/deliveries` to `-created_at` (before: ID, the same order unless the
  clocks disagree). Severities and statuses of incidents, anomalies, releases and rollouts sort
  by rank, not alphabetically; `/routing/watchlist` sorts prefixes in address order. Public
  `/networks` sorts a network withheld by the minimum group as if it had no nodes, so the order
  reveals nothing; measured values (state, latency, loss) of public lists are not sortable.
  Cursors issued before this change for these lists are refused (`400`).

  Fixed order, `sort` has no effect: time streams from ClickHouse (admin `/measurements`,
  `/nodes/{id}/measurements`, `/routing/events` in both APIs), `/logs` (two tables merged by
  time), `/nodes/{id}/networks`, `/nodes/{id}/locations`, `/targets/{id}/history` (chronologies),
  and the lists that are not paginated (`/nodes/{id}/commands`, `/notifications/channels`,
  `/notifications/rules`, `/countries`, `/cloud`, `/community/leaderboard`, the public
  `/organizations`, by name).
- `Overview.observed` (also in `GET /status`) carries `basis_code` and
  `reporting {nodes, networks, countries, window_min}` next to `basis`. `basis` stays the English
  sentence; the codes `platform_not_operational`, `no_measurements`, `insufficient_coverage`,
  `no_incidents` and `open_incidents` let a client phrase it in its own language.
- Each `AdminOverview.alerts` entry carries `code` and `params` next to the English `title` and
  `detail`. Codes and their params: `nodes_quarantined`, `nodes_pending`, `targets_pending_review`
  `{count}`; `nodes_offline` `{count, percent}`; `scheduler_failed` `{error}`; `scheduler_stale`,
  `results_missing`, `results_late` `{minutes}`; `emergency_stop`, `clickhouse_down` `{}`;
  `incident` `{public_id, status, severity}` (the title stays the incident title); `feed_failing`,
  `feed_degraded` `{name}`; `component_down`, `component_degraded` `{name, detail}`. A client that
  does not know a code shows `title` and `detail`.

### Signals of other observatories on incidents

`IncidentDetail.external_signals` (additive, `IncidentExternalSignal[]`) lists the outage signals
of external observatories (IODA, Cloudflare Radar) that the correlator linked to the incident as
supporting evidence: source, signal type, scope (network or country), start, end (null while
ongoing), link, `license`, `license_url` and `attribution`. A client shows a signal only together
with its attribution and license. The public API leaves out signals of sources that are switched
off and signals without attribution, and the evidence rows that name them. A signal never opens an
incident and is never a confirmed cause. `AdminIncidentDetail.external_signals` lists all linked
signals with `public` (false when the public page leaves the signal out). Clients of servers
before the field existed treat it as empty.

### Generated sentences as keys

The server writes incident titles, summaries, observations and hypotheses and the summaries of
routing events as English sentences. Next to each of them it sends the same sentence as a
`LocalizedText` `{key, params}`, so a client can phrase it in its own language. All fields are
optional and additive; the English fields are unchanged.

| English field | Key form | Where |
|---|---|---|
| `title` | `title_text` | `IncidentSummary` (lists, detail, network and target pages, admin), `GlobeIncident` (globe, replay), `TimeseriesResponse.annotations[]` |
| `summary` | `summary_text` | `IncidentDetail`, `AdminIncidentDetail` |
| `analysis.observations[i]` | `analysis.observations_text[i]` | `IncidentDetail`, `AdminIncidentDetail` |
| `analysis.hypotheses[i]` | `analysis.hypotheses_text[i]` | `IncidentDetail`, `AdminIncidentDetail` |
| `summary` | `summary_text` | `RoutingEventSummary` (public and admin) |

- `params` holds structured values only: numbers, values that are not words (names of targets and
  providers, prefixes, codes, UTC times in RFC 3339), booleans, a nested `LocalizedText`, or a list
  of nested texts that a client joins with a comma. Never a part of an English sentence.
- The keys are those of `packages/i18n` (namespace `texts`, for example `incident.title.elevated`
  or `routing.origin_change`). A client shows the English field when the key form is absent or
  null, or when it does not know the key or a nested key.
- `observations_text` and `hypotheses_text` have the length of their English lists. An entry is
  null when that sentence has no key form (an unknown error class or routing kind, a sentence
  stored before the keys existed). A stored list that does not match the English list is sent as
  nulls.
- An operator edit of `title`, `summary`, `analysis.observations` or `analysis.hypotheses`
  (`PATCH /api/admin/v1/incidents/{id}`) drops the key form of what it changed.
- Not localised: `analysis.explanation`, `analysis.confirmed_cause`, timeline messages, evidence
  summaries (a client may match them against the observations), the RSS feed and the admin
  overview alerts.

### Session routes (both APIs)

In addition to the routes in the tables: `POST /auth/mfa/setup` and `POST /auth/mfa/enable` also on
the public API, `POST /auth/password/change`, `GET /auth/sessions`, `DELETE /auth/sessions/{id}`.
Public API only: `POST /auth/verify-email`.

`POST /auth/mfa/recovery-codes {code}` replaces all recovery codes after a TOTP code (a recovery
code is refused) and returns the new ones once. `POST /auth/mfa/disable {password, code}` turns
the own second factor off; the code may be a recovery code, so that a lost device can be
replaced. Roles that require a second factor (administrator and above) get `409`. Both routes
exist in both scopes. Renewing the codes ends no session, turning the factor off ends every other
session of the account.

Passkeys (both scopes, `api/authentication.md`). The request body of
`POST /auth/mfa/recovery-codes` is `RecoveryCodesRequest {code, challenge_id?, credential?}`: with
`challenge_id` and `credential` from a passkey check the code may be empty. `POST /auth/mfa/disable`
is allowed for roles that require a factor while the account keeps a passkey.

| Route | Body | Answer |
|---|---|---|
| GET `/auth/mfa` | | `MFAStatus {totp, passkeys, passkeys_here, recovery_codes, passkey_site, required}`. Works before the second factor |
| POST `/auth/mfa/passkey/begin` | | `PasskeyOptions {challenge_id, public_key, expires_at}` |
| POST `/auth/mfa/passkey/verify` | `PasskeyAssertion {challenge_id, credential}` | `SessionInfo`, new cookie |
| POST `/auth/passkeys/login/begin` | | `PasskeyOptions`, no session needed, rate limited |
| POST `/auth/passkeys/login/finish` | `PasskeyAssertion` | `SessionInfo` with `mfa_verified: true`, cookie |
| GET `/auth/passkeys` | | `Passkey[] {id, name, site, usable_here, transports, synced, created_at, last_used_at, clone_warning_at}` |
| POST `/auth/passkeys/register/begin` | `{password}` | `PasskeyOptions` |
| POST `/auth/passkeys/register/finish` | `{challenge_id, name, credential}` | `201 PasskeyRegistered {passkey, recovery_codes, session}` |
| PATCH `/auth/passkeys/{id}` | `{name}` | `Passkey` |
| DELETE `/auth/passkeys/{id}` | `{password}` | `204`, new cookie when the last factor went |

`public_key` is the JSON form of the WebAuthn options (binary fields base64url), `credential` the
JSON form of the browser's answer (`PublicKeyCredential.toJSON()`). The account export
(`ExportPasskey`) gained `site` and `synced`.

### Routes that moved to the community package

`GET /me/nodes`, `GET/PATCH/DELETE /me/nodes/{id}` and `POST /me/nodes/claim` are not served under
these paths. The contributor area lives under `/api/v1/me/contributor/*` and the admin view of
contributors under `/api/admin/v1/community/*` (`docs/api/contract-community.md`).
`GET /api/admin/v1/contributors` does not exist.

### Routes added to the tables

- Public: `POST /me/api-keys/{id}/rotate`, `GET /openapi.json`.
- Admin, access tokens (2026-12): `GET/POST /operator-tokens`, `DELETE /operator-tokens/{id}`
  (`OperatorToken`, `CreatedOperatorToken`, `OperatorTokenCreate` in `types.ts`) and the read-only MCP
  endpoint `POST /mcp` (JSON-RPC, not an envelope route, not in `openapi.yaml`; `mcp.md`).
- Admin, MCP write scope (2026-12): `OperatorToken.scope` and `OperatorTokenCreate.scope`
  (`OperatorTokenScope`, `read` or `write`), and `PATCH /discovery/sources/{id}`
  (`DiscoverySourceUpdate` `{enabled}`, answers `DiscoverySource`, `settings.write`), used by the MCP
  tool `set_source_enabled`.
- Admin, nodes (2026-12): `GET /geo/cities?q=&country=&limit=` (`GeoCity[]` in `types.ts`,
  permission `nodes.write`) searches the bundled GeoNames gazetteer (places with 5000 or more
  inhabitants, CC BY 4.0, `backend/internal/geo/cities.go`). `q` matches name, ASCII name and the
  German and English names, without case and accents; exact names first, then prefixes, then
  substrings, larger places first. `country` takes one code, `limit` 1 to 50 (default 20), an
  empty `q` lists the largest places. `population` is `null` where GeoNames has no number. Not
  part of the public API. The `set_location` action takes `city_id` (GeoNames id) as an
  alternative to `country`, `city`, `latitude` and `longitude`: the server takes country, city,
  region name and coordinates from the gazetteer and ignores location fields sent with it; an
  unknown id is `400` with the field `city_id`. The audit row carries the id. The old form with
  explicit coordinates is unchanged, and the continent now comes from the country table first.
- Admin, nodes (2026-12): node action `set_ownership` (`{ownership}`, `platform` or `community`,
  also in `/nodes/bulk`). `platform` clears `owner_user_id`; the previous owner stays in the audit
  diff. Enterprise nodes are refused (`409`), as is the ownership a node already has. Meant for
  the operator's own servers that came in through public enrollment: only platform anchors are
  shown with name and city on public pages.
- Admin, administration: `GET /users/{id}`, `POST /users/{id}/reset-mfa`,
  `POST /users/{id}/revoke-sessions`, `POST /users/{id}/send-password-reset`,
  `POST /api-keys/{id}/rotate`, `GET /notifications/deliveries`.
- Admin, notifications: `POST /notifications/channels/{id}/test` (`notifications.write`) sends the test
  message of a platform channel at once and answers `ChannelTestResult` (`{sent, error, channel}`). A
  refused message is `sent: false` with the reason, not an error status. A platform channel is verified
  by its first accepted test message; before that the notifier sends it nothing. `503` in a process
  without the role `notify`.
- Admin, notifications: the rule filter of platform rules accepts the event `report.created` (a new opt-out, abuse or
  data removal report from `POST /reports`). It reaches platform channels only and carries kind and target of the
  report, never contact or message (`docs/architecture/notifications.md`). The API checks the form of event names as
  before; the event list is not a type in `packages/api-client`, so no shape changed. The rules of users
  (`/api/v1/me/notifications/rules`) keep their two events.
- Own notification channels: `POST /me/notifications/channels/{id}/verify` answers `VerifyChannelResult`
  (`{method, sent, error, channel}`). `method: "code"` for an email channel: a code was mailed, it is confirmed with
  `POST .../{id}/confirm` and `{code}` (wrong or expired: `400` with the field `code`). `method: "test"` for every
  other kind: a test message was sent and the channel is verified when it accepted it. A refused message is
  `sent: false` with the reason, not an error status. Before this, the API had no way to verify a user's channel,
  so no rule of a user could ever send.
- Channel configuration, user and admin API: the `secret` of a webhook is required, 16 to 256 characters on one
  line, the same rule the notifier applies when it sends. A `PATCH` with a `config` replaces the stored one, but an
  empty `secret` (webhook) or `access_token` (Matrix) keeps the stored value, so a URL can change without
  entering the secret again. Configurations are sealed with the key of the notifier (`platform.Sealer`), and the
  address of an email channel is stored under `to`; channels created through the API before this change cannot be
  opened by the notifier and have to be entered again.
- Admin overview: `pipeline.rejected_1h` and `pipeline.duplicates_1h` are `null` instead of `0`,
  like in `GET /pipeline`: no table records what the ingest refused or dropped as a duplicate.
- `POST /users` invites: the account is created without a password and a link to set one is mailed.
- `PATCH /settings` takes an object of key to value and stores all keys or none.
  `scheduler.emergency_stop` and `retention.*` are read only there: they are changed with
  `POST /scheduler/emergency-stop`, `POST /scheduler/resume` and `PATCH /storage/retention`.

### Server updates (2026-12)

Additive. The host updater on the Docker host updates the Compose stack when a super
administrator asks for it (`../operations/deployment.md`, "Updates";
`../security/security-concept.md`, "Server updates from the operations center").

- `GET /system/update` (`system.read`) answers `ServerUpdateStatus`: `enabled` (the shared
  directory `NETPULSE_UPDATER_DIR` is mounted), `updater_installed` (heartbeat in the last 13
  hours) and `updater_heartbeat_at`, `installed_version` (build version of the answering server
  without `v`, `dev` for a build without version), `host_version` (image tag in `.env` of the
  host), `available` (`ServerUpdateRelease`: version, `published_at`, `html_url`, `notes` as
  plain text cut at 8000 characters, `notes_truncated`, `verified`), `update_available`,
  `checked_at` and `check_error` of the last release check, `job` (`ServerUpdateJob`, the
  requested, running or last update) and `history` (earlier ones, newest first, at most 10),
  `can_request` and `blocked_reason` (`disabled`, `not_installed`, `running`, `no_release`,
  `not_a_release`). Without the directory the route answers `enabled: false`, never an error.
- `POST /system/update` (`system.update`, super administrators only) with
  `ServerUpdateRequest` `{version}` answers `202` with the `ServerUpdateJob` in state
  `requested`. The version must be `X.Y.Z` without `v` and either `available.version` (when it
  is newer) or the installed version (repair), else `400` on the field `version`. `409` when
  the feature is off, the updater has not reported for 13 hours, or an update is requested or
  running. Audit action `system.update_request`, entity `server_update`, details `version` and
  `from_version`.
- `ServerUpdateJob.state`: `requested` (written by the server, not picked up yet), `queued`,
  `verifying`, `backup`, `pulling`, `restarting`, `health_check`, `done`, `failed`. `reason`
  (failed only) is a stable code: `invalid_request`, `not_published`, `prerelease`,
  `downgrade`, `installed_unknown`, `no_key`, `signature`, `network`, `fetch`,
  `commit_mismatch`, `verify`, `backup`, `configure`, `pull`, `health`, `interrupted` (no status change for
  3 hours), `internal`. `message` is English. `rolled_back`, `backup` (name of the backup taken
  before), `log_tail` (failed only, at most 60 lines, secrets removed).
- `AdminAlertCode` gains `update_available` (`info`, params `version`, `installed`) and
  `update_failed` (`warning`, params `version`, `reason`, for 24 hours). Both link to `/update`.
- New permission `system.update` (super administrator).
- `netpulse-server update-latest` and `update-check` are the release checks the host updater runs
  in a throwaway container of the installed image. They are commands, not routes.

### Data rights

Account deletion with a grace period and deletion of stored measurements
(`backend/internal/datarights`, procedures in `../privacy.md`). Additive, except the answer of
`DELETE /me`, which changed from `204` to `200` with a body.

Public API (session):

- `GET /me/deletion`: `AccountDeletionOptions` `{allowed, grace_days, has_password, active_nodes,
  owned_nodes}`. `allowed` is false for staff accounts.
- `POST /me/deletion/code`: mails a single-use confirmation code (15 minutes, 3 mails per 10
  minutes). `202` with `DeletionStatus` `{status: "code_sent"}`.
- `DELETE /me`: body `DeleteAccountRequest` `{password, code, challenge_id, credential,
  immediately, erase_measurements}`, one proof needed: the password, the mailed code, or a
  passkey assertion (`challenge_id` and `credential` from `POST /auth/mfa/passkey/begin`). A
  wrong proof is `400` with the field `password`, `code` or `credential`. 5 attempts per 10
  minutes. Staff: `403`. Owner of an organization with other members: `409`. Answer `200`
  `AccountDeletionResult` `{status, scheduled_at, nodes_paused, measurement_erasures}`:
  `status: "scheduled"` (default: all sessions end, nodes paused, a mail with a cancel link) or
  `"deleted"` with `immediately: true` (`scheduled_at` null). Clients that only sent
  `{password}` keep working, but get the grace period.
- `POST /account/deletion/cancel` (no session, 10 per minute and address): body
  `{token}` from the mail link `/account/cancel-deletion?token=`. `200` `{status: "cancelled"}`,
  `400` with the field `token` for a used, expired or unknown token. Signing in also cancels.
- `GET /me/erasures`: the erasure requests for own nodes, newest first, without `last_error`
  and `requested_by`.
- `POST /me/nodes/{id}/erase-measurements`: own nodes only (`404` otherwise), 10 per hour.
  `202` with `MeasurementErasure`; an open request for the node is returned instead of a new
  one.
- `DELETE /me/contributor/nodes/{id}?erase_measurements=true`: also queues the erasure
  (`contract-community.md`).

Admin API:

- `GET /account-deletions` (`users.read`): scheduled deletions, soonest first.
- `POST /account-deletions/{id}/cancel` (`users.write`): `204`, the user gets a mail. `404` when
  nothing is scheduled.
- `POST /account-deletions/{id}/execute` (`users.write`): deletes now, `AccountDeletionExecuted`
  `{nodes_detached, nodes_retired, organizations_deleted, enrollments_revoked,
  measurement_erasures}`. The erase choice of the user applies.
- `GET /erasures`, `GET /erasures/{id}` (`nodes.read`): `MeasurementErasure` `{id, kind
  (node|network), node_id, blocklist_id, scope_kind, scope_value, targets, origin
  (owner|admin|account_deletion|opt_out), status (pending|running|done|failed), tables,
  tables_done, rows_deleted, cutoff, attempts, last_error, requested_by, created_at, started_at,
  finished_at}`.
- `POST /nodes/{id}/erase-measurements` (`nodes.write`) and
  `POST /blocklist/{id}/erase-measurements` (`blocklist.write`): `202` with the request, 30 per
  hour and staff member. A blocklist entry that covers no target: `409`.
- `User` and `UserDetail` carry `deletion_scheduled_at` (null when no deletion is scheduled).

### Agent releases and rollouts

Added with the agent self-update. All changes are additive in shape; the validation of release
artifacts became stricter.

- Agent API: `GET /agent/v1/release` returns `protocol.ReleaseInfo` with one artifact, the one for
  the node's platform as its last heartbeat described it, or 404 `no_release`. The artifact
  carries `manifest` (the signed `protocol.ReleaseManifest`, base64), `signature` and `key_id`.
  `HeartbeatResponse.update` names the offered release without artifacts.
  `HeartbeatRequest.update` (`protocol.UpdateReport`) reports `staged`, `updated`, `failed` or
  `rolled_back` with a reason class. A release is offered only from a running rollout of an
  available release, to nodes on a fitting channel (stable takes stable, beta takes stable and
  beta, canary takes all), with an artifact for their platform that verifies with
  `NETPULSE_RELEASE_KEY`, inside the rollout's share (SHA-256 of rollout and node ID, 10000
  buckets), and only when the release is newer than the node's version. Without a release key on
  the server nothing is offered.
- Admin `Release`: new field `signature_status` (`verified`, `unsigned`, `invalid`, `no_key`,
  `no_artifacts`). `ReleaseArtifact` has the optional fields `manifest`, `signature`, `key_id`.
  `POST /releases` and `PATCH /releases/{id}` require them for every artifact; with a release
  key configured the signature must verify, and the signed manifest must match version, os,
  arch, sha256 and size of the artifact (400 with the field `manifest.artifacts[i].manifest`,
  `.signature` or `.key_id`). The output of `netpulse-release sign` (`release-manifest.json` of
  a GitHub release) is a valid body once a channel is added. `manifest_signature` is optional
  and no longer used.
- Admin `Rollout`: new field `group_missing`: the rollout was for a group that was deleted since
  and reaches no node. `stats` is written by the controller: `nodes`, `fetched`, `staged`,
  `updated`, `failed`, `finished`, `failure_pct` (null while none finished), `errors` (reason
  class to count), `updated_at`, and `auto_paused` (`at`, `failed`, `finished`, `failure_pct`,
  `max_failure_pct`) once the controller paused it.
- `max_failure_pct` pauses a running rollout (`running` to `paused`, audit action
  `rollout.auto_pause`, actor `system`, event `np.events.rollout.paused`) when the failed share
  of finished updates passes it, after 5 finished updates or as soon as the share cannot fall
  below the limit. Pause, resume, complete and abort stay `PATCH /rollouts/{id}` with `status`.
  Withdrawing a release (`PATCH /releases/{id}`, `status: withdrawn`) aborts its running and
  paused rollouts.
- `GET /install/manifest.json`: with a release key configured only artifacts that verify are
  listed. `?format=text` adds the lines `manifest=`, `signature=` and `key_id=` when the artifact
  is signed.

### Agent API (`/agent/v1`)

The shapes are in `protocol/`. These are additive: an older agent ignores or tolerates them.

- `KeyList.controller_keys` (signed key list) also names retired and deactivated controller keys
  with a `not_after` in the past, at most 16. An agent only ever shortens the validity of a key it
  pinned from such an entry and drops keys whose validity has passed, never the last valid one.
- `Plan.blocklist` carries, next to CIDRs and exact hostnames:
  - blocklist entries of kind `domain_suffix` as `.example.org` (leading dot): the name and every
    name below it. Older controllers sent the bare apex. The admin API keeps the stored value
    without the dot.
  - for entries of kind `asn`, the prefixes the controller knows for the AS as CIDRs: the routing
    watchlist (expected origins) and the announcements in `routing_events`. At most 512 prefixes
    per AS and 4096 per plan, nothing shorter than /8 (IPv4) or /16 (IPv6).
  - The agent also checks the query name of DNS measurements against the hostnames and suffixes;
    the controller leaves DNS tasks and jobs with a blocked query name out of the plan.
- `DNSParams.random_prefix` runs only for query names in a zone the node operator listed in
  `NETPULSE_DNS_REFERENCE_ZONES`, otherwise the result is `blocked_by_policy`. The controller
  accepts it only for names in its reference zones, an anchor target is no longer enough.
- `Job.repeat_gap_sec` is sent by the controller for jobs with more than one run: the shortest
  task interval of the type (`MinTaskIntervalSec`, `MinTracerouteInterval` for traceroute).
  Shared bounds are new constants in `protocol/`: `MaxPlanJobs` (200), `MaxJobRepeat` (5),
  `MaxJobRetries` (2). The agent refuses plans and jobs beyond them and raises a shorter gap to
  the task interval.
- `TracerouteHop.masked`: responders whose address is not global are reported by their class
  (`private`, `cgnat`, `link_local`, `unique_local`, `documentation`, ...), not by address. The
  controller accepts at most 16 responders per hop in `addrs` and `masked` together.
