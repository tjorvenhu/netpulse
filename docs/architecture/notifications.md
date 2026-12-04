# Notifications

Package `backend/internal/notify`. It turns incidents, node status changes, platform events and new abuse reports into
messages on the channels people configured: email, generic webhook, Discord, Slack and Matrix. It also renders the public incident feed.

The package talks to the rest of the system only through PostgreSQL. It imports no other backend package except its own
address guard (`notify/safedial`).

## Pipeline

```
 incidents, incident_events ─┐
 node_events                 ├─▶ poller ──┐
 anomalies (routing kinds)   │  (cursor)  │
 agent_releases              │            │
 abuse_reports              ─┘            ├─▶ match rules ─▶ notification_deliveries ─▶ worker ─▶ channel
 Publish(), EventSource ──────────────────┘     │                  ▲
                                                └─ held items ─▶ assemble (digest, burst summary)
```

One round (`Engine.ProcessOnce`) runs three steps. `Engine.Run` repeats rounds every `PollInterval` (15 s) and at once when
the event source signals something.

1. **Poll.** Read what changed since the stored cursor and turn it into events.
2. **Assemble.** Fold held deliveries into digests and burst summaries whose time has come.
3. **Deliver.** Send what is due, with retries.

The three steps only share the database, so any of them can fail or be repeated without harm to the others.

## Events

| Event | Comes from | Who may get it |
| --- | --- | --- |
| `incident.created` | an incident the engine has not announced yet | platform channels: all. Users: public incidents |
| `incident.updated` | status or severity differs from what was last announced, also a reopened incident | same |
| `incident.resolved` | status becomes `resolved` or `false_positive` | same |
| `node.offline` | `node_events` row `status_change` to `offline` | platform channels: all. Users: their own nodes |
| `node.online` | `status_change` to `online` from `offline` or `quarantined` | same |
| `node.quarantined` | `status_change` to `quarantined` | same |
| `routing.anomaly` | `anomalies` row of kind `bgp_origin_change`, `bgp_mass_withdrawal`, `bgp_leak_suspected`, `rpki_invalid` | platform channels only |
| `agent.release` | `agent_releases` row with status `available` | platform channels: all. Users: channel `stable` |
| `report.created` | new `abuse_reports` row (opt-out, abuse, data removal, other report from `POST /api/v1/reports`) | platform channels only |
| `platform.problem` | `Engine.Publish` or the event source. It has no table. The bus adapter (`cmd/netpulse-server/busevents.go`) builds it from `np.events.node.mass_offline`, an opened anomaly of kind `measurement_infrastructure`, the mass demotion stop of the trust engine, a failing server component and a server process that stopped reporting (see "Platform problems") | platform channels only |
| `platform.problem.resolved` | the same way as `platform.problem`, from the end of each of these problems (see "Platform problems") | platform channels only |

There is no event for a measurement. A failed measurement can only reach a channel as part of an incident, and the
correlator opens incidents from several independent observations. A node that recovers from `degraded` produces no
`node.online`, because nothing announced that it was gone.

### The poller

The poller is the source that always works. Its state is one row in `system_settings` with the key `notify.state`: one
cursor per table, the time of the first run, and for every incident the status and severity that were last announced.

- **Nothing is missed.** Every poll reads again from `PollOverlap` (2 min) before the cursor. That covers rows that were
  committed after a later row had been read.
- **Nothing is sent twice.** Every event has an ID derived from the row it came from, for example
  `incident.updated:<incident id>:<updated_at>` or `node.offline:<node event id>`. The ID is the `dedup_key` of the
  delivery, and `(channel_id, dedup_key)` is unique. Reading a row twice, in the same process or in another one, changes
  nothing. The state is written after the deliveries, so a crash between the two repeats events and the unique key
  absorbs them.
- **Incidents are compared, not replayed.** A changed `incidents.updated_at` or a new `incident_events` row is only the
  reason to look at an incident again. What is announced follows from comparing its status and severity with what was
  last announced. This does not depend on which timeline rows the incident engine writes. A timeline note without a
  change announces nothing.
- **The first run announces nothing old.** It sets the cursors to now and takes all open incidents as known.
- **Old events are dropped.** An event that is older than `MaxEventAge` (24 h) when it is first seen, for example after
  a long downtime, is skipped. The cursor still moves on.
- **One poller.** A PostgreSQL advisory lock makes sure that only one process polls at a time. The others skip the step.
- **Reports.** The cursor `reports` follows `abuse_reports.created_at`. The poller reads `id`, `kind`, `subject` and
  `created_at`, never `contact` or `message`. A state written before `report.created` existed has no such cursor; the
  first round after the upgrade starts it at now, so the reports of the last day are not announced late. The public API
  sends no bus message for a report, so a new report is announced with the next poll (within `PollInterval`).

### The event source

`EventSource` is optional: `Subscribe(ctx, subjects ...string) (<-chan Event, error)`. The subjects are the event types
above. An adapter for the message bus maps them to its own subject names (`np.events.incident.>`, `np.events.node.>`).

For every event type that has a table, a received event is only a signal to poll now. The data always comes from the
database, so a lost, repeated or forged bus message cannot cause a wrong or double notification. Only `platform.problem`
and `platform.problem.resolved` are taken from the event itself. Producers inside the process can call `Engine.Publish` instead.

### Platform problems

The platform diagnoses itself in four places. Each sends a bus message; the bus adapter turns it into a complete
`platform.problem` event with a fixed ID, so that every process that receives the message builds the same event and a
channel gets it once.

| Source | Bus subject | ID | Severity |
| --- | --- | --- | --- |
| Many nodes offline at once (`nodes/monitor.go`) | `np.events.node.mass_offline` | `platform.problem:mass_offline:<unix time the problem opened>` | `major` |
| Anomaly `platform_health` opened (`intelligence`) | `np.events.anomaly` | `platform.problem:anomaly:<anomaly id>` | the severity of the anomaly |
| Mass demotion stop of the trust engine (`trust`, `docs/trust.md`) | `np.events.platform.trust_mass_stop` | `platform.problem:trust_mass_stop:<unix time the problem opened>` | `moderate` |
| Server component failing (`observability/healthboard`) | `np.events.platform.component` | `platform.problem:component:<component>:<hour the failure began>` | `major` |
| Server process stopped reporting (`observability/healthboard`) | `np.events.platform.instance` (`action = silent`) | `platform.problem:instance:<process>:<unix time the problem opened>` | `major` |

Mass offline, mass demotion stop and silent process are rows of the PostgreSQL table `platform_problems` (migration
0020): kind, subject (the process, empty for the others), `opened_at`, `updated_at`, `resolved_at`, `resolution`
(`recovered`, `retired`, `expired`) and details. A partial unique index allows one open row per kind and subject. The
process whose insert wins announces the problem, the process whose update closes the row announces the end, so several
processes that see the same thing send one message each way. The messages carry `problem_id`, the row. Resolved rows
are deleted after 90 days.

- **Mass demotion stop.** The trust engine opens the problem when it holds back quarantines and writes its audit row
  `platform.trust_mass_quarantine_stop`. While the problem is open, further stops update it and are not sent again. The
  message names how many quarantines were held back, how many happened in the hour before and the limit.
- **Silent server process.** Every process writes `component_health` every 30 seconds (`docs/operations/monitoring.md`).
  The process that holds the advisory lock of the check judges the others: a process whose newest report is older than
  `NETPULSE_INSTANCE_SILENT_AFTER` (5 minutes) is announced, with its last report and its components. A process judges
  nobody before that time has passed since it started, so a restart of all processes does not announce the old ones.
- **Failing component.** Every process checks its own components (`observability/health`) every 30 seconds when it writes
  `component_health`. A component that is `failing` in two reports in a row is announced once, with the detail of the
  check and the process. One failed check is not enough. `degraded` and `unknown` are not announced. The start of the
  failure is part of the ID, so two processes that report the same component (for example a loop whose state both read
  from PostgreSQL) produce one event when their reports start within the same hour. A process that restarts during a
  failure announces it again only when the hour has changed. The title names the component, so the cooldown of a rule
  applies per component.
- **Recovery.** The end of a problem is the event `platform.problem.resolved`. Its ID is the ID of the problem with
  `platform.problem.resolved` in place of `platform.problem`, and it carries the severity of the problem, so a rule with
  `min_severity` gets both or neither. A rule chooses it like any other event: a filter with only `platform.problem` does
  not get the end. Two sources send it:

  | Source | Bus subject | ID | Severity |
  | --- | --- | --- | --- |
  | Server component works again: the health board sends `action = recovered` when a component that was announced reports `ok` or `degraded` | `np.events.platform.component` | `platform.problem.resolved:component:<component>:<hour the failure began>` | `major` |
  | Anomaly `platform_health` closed (`action = closed`) | `np.events.anomaly` | `platform.problem.resolved:anomaly:<anomaly id>` | the severity of the anomaly |
  | Mass offline over: at least `NETPULSE_NODE_MASS_OFFLINE_RECOVERED_SHARE` (0.8) of the nodes that went offline report again, or `NETPULSE_NODE_MASS_OFFLINE_MAX_DURATION` (24 h) passed | `np.events.node.mass_offline_resolved` | `platform.problem.resolved:mass_offline:<unix time the problem opened>` | `major` |
  | Mass demotion stop over: a complete pass of the trust engine stayed within the limit | `np.events.platform.trust_mass_stop_resolved` | `platform.problem.resolved:trust_mass_stop:<unix time the problem opened>` | `moderate` |
  | Silent process reports again (`action = reporting`) or an operator retired it (`action = retired`) | `np.events.platform.instance` | `platform.problem.resolved:instance:<process>:<unix time the problem opened>` | `major` |

  With several processes the first one that reports a component working again ends the problem; the message names
  that process. A `platform_health` anomaly closed with `close_reason = no_data` is announced as closed because its data
  ended, not as a recovery. A mass offline counts the nodes that are still offline with the reason "no heartbeat" and
  changed their state after the alarm window began. One closed after the maximum duration says how many are still
  offline and that it was closed without recovery (`resolution = expired`, audit `platform.mass_offline.resolved`). A
  mass offline also opens the `platform_health` anomaly (reason `mass_offline`, `intelligence.md`), whose close is sent
  as well. The end of a mass demotion stop is written to the audit log as `platform.trust_mass_quarantine_stop.resolved`.
  Retiring a process is the action `system.instance_retire` in the audit log; it deletes the reports of the process.
- **Codes and parameters.** Every platform problem carries a `code` and `params` (strings) besides the English title
  and detail. The message is rendered from the templates `problem.<code>` and `problem.<code>.detail` in the language of
  the channel (`notify/templates.go`, English and German), with `{name}` replaced by the parameter. Without a template,
  or with a parameter missing, the English title and detail are sent. The webhook body has them under
  `event.problem.code` and `event.problem.params`, so a receiver can act on the code instead of the text.

  | Code | Event | Parameters |
  | --- | --- | --- |
  | `component_failing` | problem | `component`, `instance`, `detail` |
  | `component_recovered` | end | `component`, `instance`, `state` |
  | `instance_silent`, `instance_reporting`, `instance_retired` | problem, end, end | `instance`, `last_report`, `components`, `at` |
  | `mass_offline` | problem | `lost`, `previously_online`, `window_sec` |
  | `mass_offline_recovered`, `mass_offline_expired` | end | `lost`, `back`, `remaining`, `since`, `hours` |
  | `trust_mass_stop` | problem | `held_back`, `recent`, `limit` |
  | `trust_mass_stop_resolved` | end | `limit`, `since` |
  | `platform_anomaly` | problem | none |
  | `platform_anomaly_closed`, `platform_anomaly_no_data` | end | none |

## Rules

A rule (`notification_rules`) connects a filter with a channel.

**Ownership comes first and no filter can widen it.** A channel without owner is a platform channel and sees everything.
A channel with an owner sees public incidents, stable agent releases and status changes of nodes this user owns. That
holds whatever the role of the user is. A rule only fires on a channel of the same owner. Rules of users whose account is
disabled or deleted do not fire.

**Filter** (`notification_rules.filter`, JSON):

```json
{"events": ["incident.created", "incident.resolved"], "min_severity": "moderate",
 "categories": [], "countries": ["DE"], "asns": [], "providers": [], "node_ownership": []}
```

An empty list does not restrict. A dimension only restricts events that have it: `countries` and `asns` apply to
incidents, routing anomalies and nodes, `categories` and `providers` to incidents and routing anomalies, `min_severity` to
everything with a severity on the incident scale, `node_ownership` (`platform`, `community`, `enterprise`) to node events.
`node_ownership` is an addition to the documented filter. A filter with an unknown event, severity or ownership value is
invalid: `ParseFilter` returns an error and the rule is skipped with a log line.

**One delivery per event and channel.** If several rules of one channel match, the most urgent one decides (immediate
before hourly before daily, the older rule among equals).

**Cooldown.** `cooldown_sec` applies per rule, event type and subject (the incident, the node, the release, the problem
title). Within the cooldown a second event of the same type about the same subject is stored as `suppressed` with the
reason `cooldown` and not sent. Because the type is part of the key, a resolution is never held back by an update. The key
is stored as a hash.

**Digests.** A rule with `digest` `hourly` or `daily` does not send at once. Its deliveries wait (`status='pending'`
without `next_attempt_at`). At the full hour, or at `DailyDigestHour` (06:00 UTC), the waiting items of a rule become one
digest delivery and are marked `digested`. A boundary without items creates nothing, so no empty digest is sent. Items of
a rule that was removed or disabled are closed as `suppressed`. The digest has the key `digest:<rule>:<boundary>`, so a
restart at the boundary does not build it twice.

**Burst guard.** At most `MaxImmediatePerHour` (20) immediate messages go to one channel per clock hour. Further ones wait
and are sent as one summary when the hour is over (`summary:<channel>:<hour>`).

## Channels

| Kind | Configuration | Request |
| --- | --- | --- |
| `email` | `to` | SMTP with STARTTLS, `multipart/alternative` with a plain text and an HTML part |
| `webhook` | `url`, `secret` | `POST` JSON, signed |
| `discord` | `url` | `POST {"content": text, "allowed_mentions": {"parse": []}}` |
| `slack` | `url` | `POST {"text": text}` |
| `matrix` | `homeserver`, `access_token`, `room_id` | `PUT /_matrix/client/v3/rooms/{room}/send/m.room.message/{delivery id}` |

The configuration is JSON and is only stored sealed, in `notification_channels.config_enc`. `Sealer` has two methods,
`Seal([]byte) []byte` and `Open([]byte) ([]byte, error)`. `NewAESGCMSealer(key)` takes a 32 byte key and uses AES-256-GCM
with a random nonce per value. The key comes from the server configuration. The mail server (address, login, sender) is
part of the engine options, not of a channel.

`Engine.Channel` returns a channel without secrets: the address, the host of a webhook, the room. The signing secret of a
webhook is shown once, by `CreateChannel`, when the engine generated it.

### Verification

A new or changed channel is not used until it is verified. Rules on it do not fire and nothing is queued for it.

- **Email channel of a user: code.** `Verify` mails an eight digit code, and a link if `VerifyURL` is set. The channel
  becomes usable when `ConfirmChannel` is called with the code. Only a hash of the code is kept. The code is valid for
  24 hours and for five attempts. At most one code per minute and five per day are sent per channel, so the function
  cannot flood a mailbox. Nothing but this one message is ever sent to an unconfirmed address.
- **Every other channel: test message.** `Verify` sends a test message at once. If the channel accepts it, the channel is
  verified. Otherwise the error is returned and stored in `last_error`.

`UpdateChannelConfig` clears the verification.

Users start both steps on the website (account, notifications: "Confirm", and for email "Enter code") through
`POST /api/v1/me/notifications/channels/{id}/verify` and `.../confirm`. Platform channels are verified with the test
message of the operations center.

### Address guard for outbound requests

Webhook, Discord, Slack and Matrix URLs are written by users. Every request to them goes through `notify/safedial`:

- Only `https`. `http` needs the development option `AllowHTTP`.
- No credentials in the URL, no fragment.
- The host is resolved by the guard itself. Private, loopback, link-local (including the metadata address
  169.254.169.254), carrier-grade NAT, multicast, documentation and other special-purpose ranges are refused, for IPv4, IPv6
  and IPv4-mapped IPv6. IPv6 outside 2000::/3 and the NAT64, 6to4 and Teredo ranges are refused as well.
- The connection goes to an address that passed the check, and a `Control` hook on the dialer checks the address of the
  socket again at connect time. A name that resolves to a public address for the check and to an internal one for the
  connection (DNS rebinding) does not get through.
- Redirects are not followed. A 3xx answer is a permanent failure.
- The response body is read up to 64 KiB and discarded. Timeouts are short (`SendTimeout`, 10 s).
- Discord URLs must point to `discord.com` or `discordapp.com` with the path `/api/webhooks/`, Slack URLs to
  `hooks.slack.com` with the path `/services/`. Matrix channels of users may use `matrix.org` and the homeservers listed in
  `MatrixHomeservers`. A platform Matrix channel is created by an administrator and may use any public homeserver.

The check runs when a channel is written and again before every request, also for the test message.

### Generic webhook contract

Headers (the prefix follows the brand name):

| Header | Value |
| --- | --- |
| `X-NetPulse-Event` | event type, `digest.hourly`, `digest.daily`, `summary.burst` or `test` |
| `X-NetPulse-Delivery` | delivery id, the same on every attempt |
| `X-NetPulse-Timestamp` | Unix seconds of this attempt |
| `X-NetPulse-Signature` | `sha256=` + hex HMAC-SHA256 of `timestamp + "." + body` with the channel secret |

Body:

```json
{"id": "<delivery id>", "type": "incident.created", "created_at": "2026-12-03T12:11:00Z",
 "event": {"id": "...", "type": "incident.created", "at": "...", "url": "https://.../incidents/NP-2026-000123",
           "incident": {"public_id": "NP-2026-000123", "title": "...", "category": "...", "status": "...",
                        "severity": "...", "impact": "...", "started_at": "...", "updated_at": "...",
                        "resolved_at": null, "affected_countries": [], "affected_asns": [],
                        "affected_providers": [], "nodes_affected": 0, "nodes_observing": 0, "asns_affected": 0}},
 "subject": "...", "text": "..."}
```

A `report.created` event carries `"report": {"id": "...", "kind": "opt_out", "target": "203.0.113.0/24"}` instead of
`incident`, and `url` is the reports page of the operations center when `AdminURL` is set. `target` is the subject as the
report stores it. There is no field for the contact or the message of the reporter.

Digests and summaries carry `items` (a list of events) instead of `event`. A receiver verifies the signature in constant
time and refuses timestamps that are more than a few minutes old. `notify.VerifySignature` does exactly that and can be
copied. A receiver should answer with a 2xx status quickly and treat `id` as idempotency key.

## Delivery

The worker takes deliveries with `status='pending'` and `next_attempt_at <= now`.

- **One at a time per channel.** A channel is served by one goroutine in one process (advisory lock per channel), in the
  order the deliveries became due. Up to `Workers` (4) channels are served in parallel.
- **Retries.** A failed attempt sets `attempts`, `error` and `next_attempt_at = now + BaseBackoff * 2^(attempts-1)` (30 s,
  1 min, 2 min, capped at `MaxBackoff`). A `Retry-After` of a 429 answer is honored when it is longer. After a failed
  attempt the worker leaves the channel alone until the next round, so a broken endpoint gets one request, not a queue.
- **Terminal failure.** After `MaxAttempts` (6) or on an answer a retry cannot change (4xx except 408, 425 and 429, a 3xx,
  a refused address, an invalid configuration, a mail server that refuses the recipient) the delivery becomes `failed`.
- **Errors without secrets.** The stored error is built from fixed words, status codes and network errors without the URL.
  Before it is written, every secret of the channel (URL, path, query, token, signing secret) is replaced in the text. Mail
  server replies are reduced to their code.
- **Channel health.** `last_success_at` and `last_error` follow every attempt.
- **Channels that were switched off.** Deliveries that are due on a disabled or unverified channel are closed as
  `suppressed`.

Meaning of `notification_deliveries.status`: `pending` (due at `next_attempt_at`, or waiting for a digest or summary when
that is empty), `sent`, `failed`, `suppressed` (cooldown, rule or channel switched off), `digested` (part of a digest or
summary that has its own row).

## Message content

`payload` holds the message as data (`notify.Message`), the text is rendered from it at send time. The rendering is
deterministic, so a retry sends the same text.

- **What a user can see is decided in one place.** `Engine.view` builds the event for an audience before anything is
  stored. For a user it contains the fields of the public incident summary and, for an own node, the name the owner gave
  it (or the public id), the public id, the status change and the country. The internal node name, addresses, the reason
  text, city, network and owner never enter the payload, the subject, the message or the webhook body of a user's
  channel. Platform channels get the internal name and the reason.
- **Reports stay with the platform.** `report.created` is built only for platform channels. Its message names the kind,
  the target as the report stores it and the time it arrived, and says that contact and message are only shown in the
  operations center. The contact and the message of the reporter are not read by the engine at all.
- **Links.** Public incidents link to `IncidentURL`. Internal incidents have no public page and no link. A report links
  to `AdminURL + "/reports"` (the list in the operations center, there is no page per report); without `AdminURL` it has no
  link.
- **Language.** English or German, by `users.locale` of the channel owner. Platform channels use `PlatformLocale`.
- **Wording.** Short sentences, no dash as punctuation, no exclamation mark. A test renders every event type in both
  languages for both audiences and checks that.
- **Data cannot break the layout.** Titles from other tables are reduced to one line and cut, HTML is escaped, mail
  headers are encoded. Discord mentions are disabled.

## Public incident feed

`notify.RenderIncidentFeed(ctx, pool, FeedOptions)` and `Engine.IncidentFeed(ctx, feedURL, limit)` return an Atom 1.0
document with the public incidents, newest change first. Internal incidents and false positives are left out. An entry
has the public id and title, status, severity, start, end, affected countries and providers, the summary and the link to
the incident page. The feed is rendered on request; the API layer serves and caches it.

## Wiring

```go
sealer, err := notify.NewAESGCMSealer(key) // 32 bytes from the server configuration
engine, err := notify.New(notify.Deps{Pool: pool, Logger: logger, Clock: clock, Sealer: sealer, Events: busAdapter},
    notify.Options{BrandName: "NetPulse", SiteURL: siteURL, AdminURL: adminURL, SMTP: notify.SMTPOptions{...}})
go engine.Run(ctx) // role "notify"
```

The API layer uses `CreateChannel`, `UpdateChannelConfig`, `Channel`, `Verify`, `ConfirmChannel`, `SendTest` and
`ParseFilter`, and writes `notification_rules` itself. It must check that the caller owns the channel and that a rule
points to a channel of the same owner. The engine checks the second point again when it matches.

Schema: the engine uses the tables of `0001_init.sql` as they are. `0007_discovery.sql` adds four indexes for it:
`notification_deliveries (rule_id, created_at)`, `notification_deliveries (channel_id, created_at)`,
`incidents (updated_at)` and `incident_events (at)`.

## Limits

- Cooldown suppresses, it does not delay. If a node goes offline, comes back and goes offline again within the cooldown,
  the second `node.offline` is suppressed and the last message the owner saw says "online". A cooldown shorter than the
  time a node needs to be declared offline avoids that.
- Hour and day boundaries are UTC. There is no time zone per user.
- A digest lists at most 100 items and says how many more there were.
- The error texts in `last_error` and `error` are English.
- Email is sent directly to the configured mail server, one connection per message. There is no bounce handling.
- The burst guard counts per clock hour, not over a sliding window.
- Unsubscribe links in mails are the `ManageURL` of the options. There is no one-click unsubscribe header.
