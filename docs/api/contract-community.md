# Community and contributor API

Extension of `contract.md`. Shapes: `packages/api-client/src/types-community.ts`.
Schema: `backend/migrations/postgres/0008_community.sql`. Code: `backend/internal/community`.

## Principles

- Taking part is voluntary. An operator account works without a profile. A profile is private
  until its owner publishes it, and each kind of public detail has its own switch.
- Public identity is a handle. Email addresses, user ids, node names, node ids, addresses,
  prefixes, cities and coordinates never appear in public responses. The finest public place is a
  country, and only with `show_countries`.
- The score rewards reliability, data quality, coverage of places and networks that are
  under-represented, and endurance. It does not grow with request volume. Several nodes at one
  vantage point (same ASN and city, or same /24) count as one perspective.
- Rankings list only contributors who chose to be listed. Every board states how many take part
  without being listed.
- Distinctions are stated with their exact criteria. Limited ones (founding, early adopter) have a
  cutoff that is public.

## Public (`/api/v1`)

| Method and path | Returns | Notes |
|---|---|---|
| GET `/community` | `CommunityOverview` | cached 60 s |
| GET `/community/leaderboard?board=&period=&limit=` | `Leaderboard` | boards `overall, reliability, coverage, newcomers`. 404 with code `disabled` when rankings are switched off |
| GET `/community/contributors/{handle}` | `PublicContributor` | 404 for private, hidden or unknown handles, with identical body and timing |
| GET `/community/achievements` | `AchievementDefinition[]` | the full catalog with criteria |
| GET `/community/coverage-map` | `CoverageMap` | with a session, needs carry `pledged_by_me`. A country below the minimum group has `suppressed: true` and zero counts, network types below it are left out |
| GET `/community/needs?country=&scope_type=&level=` | `CoverageNeed[]` | paginated. A need whose scope is below the minimum group has `suppressed: true` and `nodes_current: 0` |
| GET `/community/needs/{id}` | `CoverageNeed` | as above |

The minimum group is the rule of `privacy-aggregation.md` (`NETPULSE_PRIVACY_MIN_GROUP`). The feed
of `GET /community` leaves out unnamed events about a country below it.

## Signed in (`/api/v1/me`)

| Method and path | Returns | Notes |
|---|---|---|
| GET `/me/contributor` | `ContributorDashboard` | `exposure`: countries and networks of the own public nodes in which nobody else runs a community node. The website asks before a profile lists them (threat C-5) |
| PUT `/me/contributor/profile` | `ContributorProfileSettings` | creates or updates. Handle rules: 3 to 30 characters, `a-z 0-9 -`, not reserved, not the brand name, change interval enforced. `409 conflict` when taken. Rate limited together with DELETE and the pledge routes: 20 writes per minute and account, then `429 rate_limited` with `Retry-After` |
| DELETE `/me/contributor/profile` | 204 | removes profile, awards stay recorded privately, handle is released after 90 days |
| GET `/me/contributor/nodes` | `ContributorNode[]` | |
| GET `/me/contributor/nodes/{id}` | `ContributorNode` plus `history: Series[]` | own nodes only (checked in SQL) |
| PATCH `/me/contributor/nodes/{id}` | `ContributorNode` | `ContributorNodePatch` |
| DELETE `/me/contributor/nodes/{id}` | 204 | retires the node, revokes its identity, ends its assignments, clears its personal fields and deletes its history (`../privacy.md`, "Deleting a node"). `?erase_measurements=true` also queues the deletion of its stored measurements in ClickHouse ("Deleting stored measurements") |
| POST `/me/contributor/nodes/claim` | `ContributorNode` | body `{code}`. Rate limited. Same error for wrong, used and expired codes |
| POST `/me/contributor/pledges` | pledge | body `{need_id}` |
| DELETE `/me/contributor/pledges/{need_id}` | 204 | |
| GET `/me/contributor/export` | JSON | everything stored about the contributor: profile, nodes, scores, history, awards, pledges |

## Admin (`/api/admin/v1/community`)

| Method and path | Returns | Permission |
|---|---|---|
| GET `/community/contributors?q=&flag=&sort=` | `AdminContributor[]` | `community.read` |
| GET `/community/contributors/{user_id}` | `AdminContributor` with nodes, score components, history | `community.read` |
| POST `/community/contributors/{user_id}/achievements` | awards | `community.write`. `AdminAchievementAction`. Audit logged |
| POST `/community/contributors/{user_id}/moderation` | profile | `community.write`. `{action: "hide" | "unhide" | "reset_handle" | "exclude_from_leaderboard" | "include", reason}`. Audit logged |
| GET `/community/achievements` | definitions with holder counts | `community.read` |
| GET/PATCH `/community/settings` | `CommunitySettings` | `settings.write` for PATCH |
| GET `/community/needs` | `CoverageNeed[]` including closed, with pledges | `community.read` |
| POST `/community/recompute` | run id | `community.write`. Recomputes scores, awards and needs now |
| GET `/community/stats` | totals, growth per week, score distribution | `community.read` |
| GET `/community/runs?limit=&cursor=` | `CommunityRun[]`, newest first | `community.read` |
| GET `/community/runs/{id}` | `CommunityRun` for the run id of POST `/community/recompute`. 404 for an unknown id. A run is listed once it has ended | `community.read` |
| GET `/community/reserved-handles?q=` | `ReservedHandle[]`, paginated | `community.read`. `q` searches handle and reason |
| POST `/community/reserved-handles` | `ReservedHandle` (201) | `community.write`. Body `{handle, reason}`. Same format rule as a profile handle. `409 conflict` when reserved already or used by a profile. The reasons `role`, `brand`, `route`, `reserved` are kept for the platform. Audit logged |
| DELETE `/community/reserved-handles/{handle}` | 204 | `community.write`. Entries of the platform (`system: true`) answer `409 conflict`. Audit logged |

`ReservedHandle` is `{handle, reason, system}`; `system` marks the entries of migration 0008.
`GET /community/needs` filters by `status` (`open`, `closed`) only.

Both needs lists take `?sort=field` or `?sort=-field`, ties broken by the unique scope key, rows
without a value last. Public `GET /community/needs`: `priority`, `level`, `country`,
`scope_type`, `nodes_wanted`, default `-priority`. `nodes_current` is refused there, because it is
withheld for groups below the minimum. Admin `GET /community/needs`: those plus `scope_key`,
`nodes_current`, `status`, `opened_at`, `closed_at`; without `sort` open needs come first, then
by priority. An unknown value is `400 validation` with the field `sort`.

Roles: `analyst` and above hold `community.read`; `operator` and above hold `community.write`.

## Settings (`system_settings`)

`community.leaderboard_enabled` (true), `community.public_profiles_enabled` (true),
`community.founding_until` (null), `community.founding_max_number` (100),
`community.early_adopter_until` (null), `community.min_node_age_days` (7),
`community.min_account_age_days` (14), `community.handle_change_interval_days` (30),
`community.recompute_interval_sec` (900).
