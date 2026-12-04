# MCP endpoint (access for AI assistants)

The admin API serves a [Model Context Protocol](https://modelcontextprotocol.io) endpoint. An AI
assistant such as Claude Code connects to it and reads a running installation the way an
operator does in the Operations Center: platform health, components, sources, alerts, nodes,
incidents, scheduler, pipeline, settings and the audit log. With a token of scope `read` (the
default) it cannot change anything. A token of scope `write` also gets five tools that change
something, each the equivalent of one button in the Operations Center
([Tools that change something](#tools-that-change-something)).

Code: `backend/internal/adminapi/mcp`. Tokens: `backend/internal/auth/operatortokens.go`,
table `operator_tokens` (migrations `0025_operator_tokens.sql`, `0026_operator_token_scope.sql`).

## Connecting Claude Code

1. Sign in to the Operations Center and open **Security** (`/security`).
2. Under the access tokens for AI assistants, create a token: a name, an expiry of 1 to 90 days
   (default 30) and the access, "Read only" (default) or "Read and change". The token is shown
   once, together with the ready command. The command is the same for both scopes.
3. Run the command on the machine where Claude Code runs:

```bash
claude mcp add --transport http netpulse https://admin.<domain>/api/admin/v1/mcp \
  --header "Authorization: Bearer npo_<prefix>_<secret>"
```

4. In Claude Code, `/mcp` lists the server `netpulse` with its tools.

The reverse proxy must route `/api/` on the admin host to the server (as for the rest of the
admin API). Revoke a token in the same place; it stops working at once.

## Endpoint

`POST /api/admin/v1/mcp`, transport "Streamable HTTP" without sessions.

| Topic | Behavior |
|---|---|
| Request | one JSON-RPC 2.0 message or a batch (array), `Content-Type: application/json`, at most 1 MiB |
| Answer | `application/json`: the response, or an array for a batch. Only notifications and client responses: `202` without a body |
| `GET`, `DELETE`, other methods | `405` with `Allow: POST`. There is no server-initiated event stream and no `Mcp-Session-Id` |
| Methods | `initialize`, `ping`, `tools/list`, `tools/call`. Notifications (`notifications/initialized`, `notifications/cancelled`, ...) are accepted and change nothing |
| Protocol versions | `2025-11-25`, `2025-06-18`, `2025-03-26`. `initialize` answers with the version the client asked for when it is one of these, otherwise with the newest. A request with an unknown `MCP-Protocol-Version` header gets `400` |
| `initialize` result | `serverInfo` `{name: "netpulse", title, version}` (version of the running build), `capabilities: {tools: {listChanged: false}}`, `instructions`. Title and instructions say whether the token may change something |
| Errors | `-32700` parse error (HTTP 400), `-32600` invalid request (HTTP 400 when the message has no usable `id`), `-32601` unknown method, `-32602` invalid params (params not an object, `tools/call` without a name, unknown tool, arguments not an object). For a token of scope `read` a tool that changes something is an unknown tool |
| Tool results | `content: [{type: "text", text: <JSON>}]` plus the same object as `structuredContent`. A tool that cannot answer (unknown ID, invalid argument value, a missing database) returns `isError: true` with a readable text, not a JSON-RPC error |
| Origin | a request that carries `Origin` must come from `NETPULSE_ADMIN_URL`, otherwise `403` (DNS rebinding protection). Clients outside a browser send none |

HTTP problems before the JSON-RPC layer are `application/problem+json` like the rest of the API:
`401 unauthenticated` (with `WWW-Authenticate: Bearer`), `401 mfa_required`,
`403 password_change_required`, `403 forbidden` (origin), `429 rate_limited`, `503 unavailable`.

## Authentication: operator access tokens

| Topic | Rule |
|---|---|
| Format | `Authorization: Bearer npo_<prefix>_<secret>`, prefix 8 characters, secret 52 characters (base32 of 32 random bytes). Distinct from the API keys of the public API (`np_...`) |
| Storage | SHA-256 of the full token in `operator_tokens.token_hash`. The token is shown once at creation |
| Owner | the signed-in account. Every staff role (analyst and above) may create tokens of scope `read` for itself, at most 10 active at a time (both scopes together) |
| Expiry | mandatory, 1 to 90 days, default 30 |
| Scope | `read` (default, and every token created before migration 0026) or `write`, fixed at creation |
| Permissions, scope `read` | the read permissions (`*.read`) of the owner's role at the time of the request. Write permissions, including `views.write`, are never held |
| Permissions, scope `write` | the read permissions plus those of `discovery.sync`, `nodes.write`, `settings.write`, `targets.review` (`auth.OperatorTokenWritePermissions`) that the owner's role holds at the time of the request. Nothing else, `views.write` included. They only matter for the tools that change something: the token reaches no other route |
| Creating a write token | needs a role that holds at least one of those four permissions (`403` otherwise) and a second factor on the account (`400` with field `scope` otherwise) |
| Where accepted | only at `POST /api/admin/v1/mcp`. Every other admin route resolves sessions from the cookie and ignores the header, so a token there gets `401` |
| Refused when | unknown, expired or revoked token; owner disabled, deleted or scheduled for deletion; owner below analyst; owner must change the password; the owner's role requires a second factor and the account has none; a token of scope `write` whose account has no second factor (`401 mfa_required`) |
| Audit | `operator_token.create` and `operator_token.revoke` with name, prefix, expiry and scope, in the transaction of the change. Reads through the endpoint are not audited; `last_used_at` is updated at most once a minute. Every change through a tool is audited by its admin route, see below |
| Rate limit | 120 requests per minute per token, 300 per minute per client address before the token is checked. Calls of tools that change something: 30 per minute per token on top (`mcp.RateWritesPerTokenPerMin`), answered with a tool error (`isError`) beyond that |

Management routes (session with second factor, own tokens only):

| Route | Body | Answer |
|---|---|---|
| `GET /api/admin/v1/operator-tokens` | | `OperatorToken[]`, newest first, revoked and expired included, at most 100 |
| `POST /api/admin/v1/operator-tokens` | `OperatorTokenCreate` `{name, expires_in_days?, scope?}` | `201 CreatedOperatorToken` (with `token`, shown once). `400` for a name outside 1 to 80 characters, days outside 1 to 90, a scope other than `read` or `write`, or `write` without a second factor; `403` for `write` with a role that holds none of the write permissions; `409` at 10 active tokens |
| `DELETE /api/admin/v1/operator-tokens/{id}` | | `204`. `404` for an unknown, foreign or already revoked token |

## Tools

The tools in this section are read-only (`readOnlyHint: true`) and read through the GET routes of
the admin API, in process, with the identity of the token. Every token gets them. Filters, permissions and queries are those
of the Operations Center. Lists take `limit` and `cursor` and return `next_cursor`.

| Tool | Admin route | Arguments | Returns |
|---|---|---|---|
| `get_overview` | `GET /overview` | none | alerts (`level`, `scope`, `code`, `title`, `detail`, `params`, `href`), node counts by status, agent versions, measurement rate, scheduler, pipeline, storage, open incidents by severity, feeds, traffic, coverage |
| `get_health` | `GET /system/health` | none | state, version, commit, start time, components (`id`, `name`, `state`, `detail`, `metrics`, `checked_at`), server processes as `process-1`, `process-2`, ... with state, components and report times |
| `list_sources` | `GET /discovery/sources`, `GET /discovery/runs` | `runs` (0 to 50), `run_status`, `source` | sources with `kind`, `license`, `enabled`, `health`, `last_sync_at`, `last_success_at`, `last_error` and the last run; optionally recent runs with status, item counts and error |
| `list_nodes` | `GET /nodes` | `status`, `health`, `ownership`, `country`, `asn`, `version`, `limit` (1 to 200), `cursor` | nodes (see below), `total`, `next_cursor`, counts by status, country, ownership and agent version over the page |
| `get_node` | `GET /nodes/{id}` | `id` | the node fields below plus capabilities (measurement types and flags, CPU cores, memory, time source), missing capabilities with reasons, effective limits, time zone, location accuracy in km, plan versions, groups, policy trace, trust, update state, number of active identities |
| `list_incidents` | `GET /incidents` | `open` (default true), `status`, `severity`, `q`, `limit` (1 to 100), `cursor` | ID, public ID, title, category, status, severity, impact, confidence, visibility, origin, times, affected countries, ASNs, providers and targets, node and ASN counts |
| `get_incident` | `GET /incidents/{id}` | `id` (UUID or public ID) | the list fields plus summary, analysis (observations, hypotheses, confirmed cause, explanation), timeline (time, kind, values, message, public), evidence (time, kind, classification, summary, weight), entities, attached anomalies, external status pages and external signals, `charts_available` |
| `get_scheduler` | `GET /scheduler` | none | enabled, emergency stop, bucket shares, last runs with status and error text, assignments by bucket and type, node load by node ID |
| `get_pipeline` | `GET /pipeline`, `GET /queues` | none | freshness, ingest lag, rows in the last hour and per minute (`series_start` plus one number per minute), queue depth, notes; every queue with depth, consumers, oldest age, rate, redeliveries, detail. A part that cannot be read is reported as `pipeline_error` or `queues_error` |
| `list_audit` | `GET /audit-logs` | `action`, `entity_type`, `from` (RFC 3339), `limit` (1 to 100), `cursor` | time, actor type and ID, action, entity type and ID, `detail_keys` (names of the detail fields) |
| `get_settings` | `GET /settings` | none | key, value, default, type, description, editable, read-only reason, affects plans, updated at |
| `list_targets` | `GET /targets`, `GET /targets/pending` | `pending`, `status`, `category`, `q`, `limit` (1 to 200), `cursor` | ID, slug, name, category, provider, ASN, country, scope, IP version, anycast, anchor, protocols, ports, priority, limits, status and approval basis (review state), enabled, validation status and detail, live figures |

Node fields: `id`, `public_id`, `status`, `status_reason`, `health`, `ownership`, `role`,
`trust_level`, `trust_score`, `country`, `continent`, `region_code`, `region_name`,
`network_type`, `asn`, `as_name`, `has_ipv4`, `has_ipv6`, agent version, OS family,
architecture, runtime and channel, `profile`, `paused`, `plan_in_sync`, registration, heartbeat,
result and online times, and the live metrics.

No tool exists for an area without an admin route that reads it (application logs of the server
processes are not available through the API either, see `GET /logs`).

## Tools that change something

Only a token of scope `write` lists and calls these. Each sends the request that the matching
button of the Operations Center sends, to the same admin route, in process and with the identity
of the token (`writetools.go`). The route checks the permission of the owner's role, validates the
input and writes the audit row in the transaction of the change. A refusal of the route (a
missing permission, an invalid value, a conflict) comes back as a tool error (`isError`) with
the route's problem text and HTTP status, after the same masking as every answer. Annotations:
`readOnlyHint: false`, `openWorldHint: false`, `destructiveHint` and `idempotentHint` as below.

| Tool | Admin route | Permission | Arguments | Returns | destructive / idempotent |
|---|---|---|---|---|---|
| `set_source_enabled` | `PATCH /discovery/sources/{id}` (`{enabled}`) | `settings.write` | `source`, `enabled` (both required) | `changed` and the source with the fields of `list_sources` | yes / yes |
| `sync_source` | `POST /discovery/sources/{id}/sync` (the "sync now" button), then `GET /discovery/runs` | `discovery.sync` | `source` | `source_id`, `run_id` and the finished run. Waits until the run has finished | no / no |
| `review_targets` | `POST /targets/{id}/review` once per target | `targets.review` | `ids` (1 to 100 UUIDs, duplicates dropped), `action` (`approve` or `reject`), `approval_basis` (only with approve), `note` (required for reject, 3 to 500 characters) | `succeeded`, `failed` and per ID `ok`, name, new status and approval basis, or the error. One failing target does not stop the others | yes / no |
| `approve_nodes` | `GET /nodes?status=pending`, then `POST /nodes/bulk` with action `approve` (the bulk approval of the registrations page, one transaction) | `nodes.write` | `ids` (1 to 100 UUIDs), `reason` (up to 200 characters) | `approved` (IDs) and `not_pending` (ID and status, `unknown` for an ID that does not exist). IDs that are not pending are not sent | no / yes |
| `set_setting` | `GET /settings`, then `PATCH /settings` with one key | `settings.write` | `key`, `value` (JSON of the type `get_settings` names) | `previous` value and the setting after the change | yes / yes |

`set_setting` changes only keys that `get_settings` lists as `editable`, and never
`scheduler.emergency_stop` or a `retention.*` key, even if one became editable later: the
emergency stop and the retention have routes of their own that also reach the nodes and the
ClickHouse TTLs. A setting with `affects_plans` makes every node fetch a new plan.

`PATCH /discovery/sources/{id}` is a route of the admin API like any other (contract:
`DiscoverySourceUpdate`, client `admin.discovery.update`). It needs `settings.write` because
whether a source may run is a licence decision (`docs/data-sources.md`). It refuses to switch on
a source whose connector is a stub (`409`), writes `discovery.source_update` with the old and new
value, and writes nothing when the value does not change.

Not offered, on purpose: deleting anything, accounts, roles, access tokens, enrollment tokens, the
emergency stop, retention, the blocklist, releases, revoking or quarantining nodes, agent updates.

**Audit.** The actor of every change is the owner of the token (`actor_type` `user`, `actor_id`
the account). The label reads `<email> via access token <name> (npo_<prefix>)`, and the details
carry `via_mcp_access` with the ID, name and prefix of the token (`auth.AuditRequest`). The
actions are those of the routes: `discovery.source_update`, `discovery.sync`, `target.approve`,
`target.reject`, `node.approve`, `settings.update`. Reads stay unaudited.

## What is withheld

The answers leave the installation to an AI service. CLAUDE.md, "Sicherheit", applies: no IP
addresses, host names, exact coordinates or owners of community nodes. Two layers:

**1. At the source.** Each tool decodes only the fields it names (`toolset.go`). Not returned:

| Area | Withheld |
|---|---|
| Nodes | `name` (it carries the metro code of the location), `display_name`, `owner`, `tags`, `ipv4`, `ipv6`, `prefix_v4`, `prefix_v6`, `city`, `latitude`, `longitude`, `isp`, `agent_os`, `geo_confidence`, `geo_source`, `local_limits` (they list exempted address ranges), identities (only their count), name history. Locations are at most country and region |
| Node references elsewhere | node names in the scheduler's node load and in incident entities of type `node` (the ID stays) |
| Server processes | the instance name (host name and process ID), replaced by `process-N`; the name is also removed from every string of the same answer |
| Incidents | `actor_email` and `actor_user_id` of timeline entries, raw evidence data, details of anomalies, external links, charts |
| Sources | `url`, `config`, `attribution`, license URL, details of runs |
| Audit log | `actor_label` (email or key prefix), `ip`, the values of `details` |
| Targets | `host`, `city`, `latitude`, `longitude`, `measurement_config`, `approval_note`, `source_url`, `tags` |
| Settings | `updated_by` |
| Accounts | no tool reads users, API keys, enrollment tokens, notification channels, organizations or community data |

**2. A last pass over every answer** (`redact.go`), keys and values, also error texts of tools:

| Pattern | Replaced by |
|---|---|
| URLs (`scheme://...`) | `[redacted:url]` |
| email addresses | `[redacted:email]` |
| anything that parses as an IPv6 or IPv4 address (checked with `net/netip`, so times like `10:00:00` and versions like `1.2.3` stay) | `[redacted:ip]` |
| `host:port` and `host:pid` with a name that starts with a letter | `[redacted:host]:port` |
| names of server processes seen in the same answer | `[redacted:host]` |
| names and display names of nodes that `approve_nodes` read (they can appear in error texts of the route) | `[redacted:name]` |

The pass catches what slipped into free text: `last_error` of a source, the error of a scheduler
run, the detail of a health component, the reason of a node status, incident messages. It
replaces more than needed rather than less (a dotted version with four numbers looks like an
address). A plain host name without a port in free text is not recognized; the sources above
are chosen so that none is expected. Measurement target names and AS names are public data and
stay. Tests: `backend/internal/adminapi/mcp/tools_test.go` (`TestToolsRedaction`, every tool
against the seeded world with planted addresses, emails, URLs and process names) and
`redact_test.go`.
