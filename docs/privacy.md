# Privacy

What NetPulse knows about the people who run nodes, hold accounts or visit the site, where that
data lives, who can see it, and how it is removed.

This is an engineering description. It is not legal advice and it is not the privacy notice of
any installation. Whoever operates an installation is responsible for its notice and can use
this document as the factual basis.

"Proposed" marks designs that are not in the code. "Planned" names a phase of `roadmap.md`.

## Summary in plain language

This part is written so that it can be shown on the Join page.

**If you run a node**

- The agent measures public Internet services: ping, DNS, HTTP, TCP, TLS, NTP, QUIC and
  traceroute. It sends the results to the platform.
- It reports a few facts about itself: its version, the operating system family, the CPU
  architecture, how much CPU and memory the agent uses, and what it is able to measure.
- It does not read your files, your browsing, your DNS queries or the traffic of your devices.
  It does not look at your local network. It does not report a hostname, user names or MAC
  addresses.
- The platform sees the public IP address your node connects from. It needs it to work out the
  country, the city region and the network provider. The address is stored, visible to the
  platform's operators, and never published.
- On the public map your node appears only as part of a count in a grid cell of at least one
  degree, which is about 110 kilometres from north to south. You can hide it from the map
  completely. Your node name, your address and your exact position are never public.
- You can pause or remove your node at any time. Removing it deletes its address and location
  from the platform.
- An account is optional. A public profile is optional on top of that, and is switched off
  until you switch it on.

**What you should know before you decide**

- A residential IP address is personal data. By installing the agent you make it known to the
  operators of this platform.
- The services your node measures see your IP address, as they do with any request from your
  connection.
- In a region or network with very few nodes, an aggregate can describe a single node. The
  platform therefore publishes nothing about a country, region or network until enough community
  nodes of enough different operators are in it, three of each unless the installation sets
  another number. This protection has limits.
  They are listed at the end of this document.

## Who is responsible

NetPulse is software. Each installation has an operator: the person or organization that runs
the server. That operator decides why and how the data is processed and is the controller in
the sense of the GDPR. The project that publishes the software does not receive data from
installations. There is no telemetry from the server or the agent to the project.

## Data inventory: nodes

### What the agent sends

Source: the wire contract in `protocol/protocol.go`. The agent cannot send anything that has no
field there.

| Group | Fields | When |
|---|---|---|
| Identity | an Ed25519 public key generated on the node | enrollment |
| Agent build (`AgentInfo`) | version, commit, update channel, automatic update on or off, start time of the agent | enrollment and every heartbeat |
| Host basics (`AgentInfo`) | operating system (`linux`, `windows`, `darwin`), family and release (for example `debian`, `12`), architecture, runtime (`native`, `docker`, `podman`, `kubernetes`), resource profile | enrollment and every heartbeat |
| Capabilities (`Capabilities`) | which measurement types work, IPv4 and IPv6 available, which ICMP method works, number of CPU cores, memory in MB, free disk space in MB, name of the time source, clock offset in ms, and for each missing capability a short reason | enrollment, then when something changed |
| Operator settings (`LocalLimits`) | the limits and exclusions the operator configured, and the visibility choice | enrollment, then when something changed |
| Agent metrics (`NodeMetrics`) | uptime, CPU share and memory of the agent process, number of goroutines, results queued and dropped, counters of measurements, traffic used per hour, day and month, clock offset, restart count, text of the last error | every heartbeat |
| Agent state | `running`, `paused_local`, `paused_remote`, `limited`, `stopped`, and the plan version in use | every heartbeat |
| Results (`Result`) | see the next table | in batches |

The metrics describe the agent process, not the host. The agent does not report the load of the
machine or what else runs on it.

### What a result contains

| Type | Content |
|---|---|
| All | result ID, task and target ID, scheduled and start time, duration, address family, the address of the target that was used, success or a failure class, a short error text, byte counts |
| Ping | packets sent and received, loss, round-trip times, packet size, TTL |
| DNS | the name asked (set by the plan, not by the operator), record type, answer code, timing, up to 16 answers, flags, the resolver's instance ID if it offers one |
| HTTP | URL from the plan, status code, protocol version, timing per phase, bytes read. The body is never stored or uploaded |
| TCP | port and connect time |
| TLS | handshake time, protocol version, cipher, and facts about the server certificate: validity, issuer, subject, fingerprint |
| Traceroute | per hop: the public addresses of the routers that answered, the class of the others (for example `private`), round-trip times, ICMP error |
| NTP | stratum, offset, delay |
| QUIC | handshake time, version, HTTP/3 status and timing |
| Throughput | direction, HTTP version, streams, bytes moved, transfer time, Mbit/s, handshake times, TCP retransmits (Linux), what ended the test. Only against the platform's own endpoints and only if the operator turned it on (`architecture/throughput.md`) |

All of this describes the measured service and the path to it. Two points concern the operator:

1. **Round-trip times and failures describe your connection.** That is the purpose. A long
   series shows when your connection was slow or down. A throughput test also shows how fast
   it is. That value is published only as the median of several nodes and networks, never per
   node.
2. **Traceroute shows your first hops.** The first routers on a path belong to your own network
   and your provider's access network. The agent uploads only public hop addresses. A router
   with an address that is not public, such as your home router at `192.168.1.1` or the
   provider's CGNAT gateway, is reported by its class (`private`, `cgnat`, `link_local`,
   `unique_local` and so on), with its round-trip times, but without the address. Addresses in
   ranges you exempted yourself (`NETPULSE_ALLOW_PRIVATE_CIDRS`) are reported, because that is
   the network you asked to measure. Public addresses of your provider's routers remain visible.
   Traceroute can be excluded on the node (`LocalLimits.AllowedTypes`).

### What the agent deliberately does not collect

| Not collected | How that is ensured |
|---|---|
| Hostname, user names, MAC addresses | `AgentInfo` has no fields for them, and the comment in the contract forbids them |
| Local network: private addresses of the host, interface list, neighbours, Wi-Fi names | no fields. The address policy refuses every private destination, so the agent cannot probe the local network either |
| Traffic of the host or of other devices | the agent opens only its own sockets. It needs no packet capture and the recommended sandbox blocks packet sockets (`security/security-concept.md`) |
| Files, processes, installed software | no module reads them. The recommended sandbox makes the file system read only and hides other processes |
| Browsing history, the operator's own DNS queries | the agent only resolves names from its plan |
| Response bodies | read up to a limit to measure timing, then discarded |
| Credentials, cookies | no measurement can send or store them |
| Precise position (GPS, Wi-Fi location) | not available to the agent, no field |
| Serial numbers, hardware IDs, a device fingerprint | no fields |

One free text field exists: `NodeMetrics.LastError`. It carries the agent's own last error
message. The agent must not put host details into it. The server limits its length and strips
control characters.

### What the controller derives

| Derived | From | Stored in |
|---|---|---|
| Public source address, IPv4 and IPv6 | the connection, as reported by the trusted reverse proxy | `nodes.ipv4`, `nodes.ipv6`, history in `node_networks` |
| Announced prefix | the address and routing data | `nodes.prefix_v4`, `nodes.prefix_v6` |
| Country, region, city, coordinates with accuracy radius, time zone | GeoIP lookup of the address | `nodes`, history in `node_locations` |
| Autonomous system, provider name, network type (data center, residential, mobile, enterprise, education) | GeoIP and registry data | `nodes`, `node_networks` |
| Node name such as `DE-FRA-RES-014` | country, location code, network type, running number | `nodes.name`, `node_name_history` |
| Trust score and level | the node's results compared with others, uptime, clock, agent starts (`trust.md`) | `nodes`, `node_trust_scores`, `node_trust_state`, `node_agent_starts` |
| Lifecycle events | status changes, address changes, renames, actions by operators | `node_events` |
| Hourly statistics per node | results | ClickHouse `agg_node_1h` |

An IP based location is an estimate. It is the position a database assigns to an address range,
often the provider's nearest hub. It is not the position of the house.

The default GeoIP source is a database file on the server, so the lookup does not send the
address anywhere. Optional providers that work as remote services would receive the address or
its prefix with each lookup. Which providers are local and which are remote is documented in
`architecture/geolocation.md`. An installation that enables a remote provider adds a recipient
of node addresses and must say so in its notice.

## Data inventory: accounts

| Data | Where | Purpose |
|---|---|---|
| Email address, display name, language | `users` | sign-in, verification, notifications the user set up |
| Password as argon2id hash, second factor secrets (sealed), passkey public keys, hashes of recovery codes | `users`, `webauthn_credentials` | authentication |
| Passkey metadata: name, site, transports, authenticator model (AAGUID), synced or not, last use; open challenges for five minutes | `webauthn_credentials`, `webauthn_challenges` | showing the passkeys, detecting copied passkeys |
| Organizations: name, short name, members with role, invitations with the invited address and who invited (valid 14 days; the rows stay until the organization is deleted or the invited account deletes itself) | `organizations`, `organization_members`, `organization_invitations` | running a group of nodes together. Members see each other's address and display name. The name is public only when the organization chooses so |
| Role and status | `users` | authorization |
| Sessions: token hash, address, browser user agent, times | `sessions` | staying signed in, showing active sessions, detecting takeover |
| Failed login counter, lock time, last login | `users` | protection against guessing |
| API keys: name, prefix, hash, scopes, last use | `api_keys` | programmatic access |
| Operator access tokens of staff accounts: name, prefix, hash, expiry, last use | `operator_tokens` | read-only access of an AI assistant to the operations center (`api/mcp.md`). What it reads leaves the installation to the AI service the operator uses; addresses, exact locations, node names and owners and personal data are withheld |
| Notification channels: destination such as a mail address or webhook URL (sealed) and rules | `notification_channels`, `notification_rules` | alerts the user asked for |
| Delivery log | `notification_deliveries` | diagnosing failed deliveries |
| Saved views | `saved_views` | convenience |
| Ownership of nodes | `nodes.owner_user_id`, `node_claims` | the contributor's view of their own nodes |
| Community profile and score, if the user created one | see "Contributor accounts and public profiles" | |
| Actions in the operations center | `audit_logs` with actor, address and details | accountability of staff |

An account is not needed to run a node. A node enrolled without an account is known to the
platform only by its key and address.

## Data inventory: visitors and reporters

| Data | Where | Note |
|---|---|---|
| Client address, path, status, duration of each request | the server log and the reverse proxy log | written to the container output. Retention is set by the deployment's log system, not by NetPulse |
| Rate limit counters per address | memory of the server process | gone on restart |
| Cookies `np_session` (website) and `np_admin_session` (operations center) | the browser | set at sign-in only. The contract defines no other cookie and no tracking |
| Opt-out and abuse reports: contact, subject, message | `abuse_reports`, `target_blocklist.requested_by` | see `security/abuse-and-opt-out.md` |

The public site works without an account and without a cookie. The software contains no
analytics and loads no third party scripts by design. An operator who adds either changes this
statement for their installation.

## What is public and what never is

### Never public

- Node addresses, prefixes and hostnames.
- Coordinates, city and region of a community node.
- The internal node name, node ID and public ID of a community node, except to its owner.
- Who owns a node.
- Email addresses and user IDs.
- Agent metrics, limits, capabilities and versions of a single node.
- Results of a single community node.
- Blocklist entries and reports.

These are visible to signed-in staff of the installation with the role `analyst` or higher, and
to the owner for their own nodes. Staff with `nodes.read` also see the address and location
history of a node (`GET /api/admin/v1/nodes/{id}/networks` and `/locations`), for Sybil analysis
and abuse handling. The owner does not get the history through the contributor API.

### Public

| What | Form |
|---|---|
| Community nodes on the map | counts per grid cell of at least 1 degree: nodes, nodes online, IPv6, network types, median latency, loss. Small cells are merged or withheld. Rules: `api/privacy-aggregation.md` |
| Groups of nodes | every breakdown by country, region, continent, network or network type needs at least `NETPULSE_PRIVACY_MIN_GROUP` (default 3) community nodes of as many operators. Smaller groups are left out or marked `suppressed`, and the answer counts them in `meta.privacy`. History is judged by the snapshot of its time. Rules: `api/privacy-aggregation.md` |
| Platform anchors | shown at city precision. They are servers in public data centers operated by the platform |
| Measurements | aggregates per target, type, country and network over time |
| Country and network pages | counts of nodes and networks, state, latency, incidents |
| Incidents | affected services, regions and networks, timeline, number of observing nodes and networks |
| Community | totals, the catalog of distinctions, coverage needs with the number of pledges, and what contributors chose to publish |

A node with `public_visibility = 'hidden'` is left out of public node counts and cells. Its
measurements still enter the aggregates per target, because the aggregate does not say which
node contributed.

## Retention

Full tables: `architecture/data-retention.md`. The values that matter for personal data:

| Data | Kept |
|---|---|
| Current address and location of a node | while the node is active. Cleared when the owner deletes the node, and 30 days after retirement or revocation (cleanup job) |
| Address history (`node_networks`) | 90 days |
| Location history (`node_locations`) | 400 days, the newest row of a node always |
| Raw results with node ID | 7 days |
| Traceroutes | 30 days |
| Agent metrics per heartbeat | 30 days |
| Hourly statistics per node | 2 years |
| Throughput tests with node ID | 400 days |
| Aggregates without node ID | 30 days to unlimited, depending on resolution |
| Sessions | 30 days after expiry or revocation |
| Audit log | 400 days, `retention.audit_log_days` (90 to 3650) |
| Reports | 2 years after resolution |
| Account | until deleted. A requested deletion runs after the grace period (default 14 days) |
| Erasure requests (`measurement_erasures`) | 400 days after they finished |

The expiry of ClickHouse data is enforced by table TTLs. PostgreSQL rows expire through the
cleanup job of the scheduler role (`backend/internal/cleanup`), once an hour, and through the
deletion procedures below. Backups keep data until they
expire themselves (`operations/backup-restore.md`).

## Legal basis: an engineering view

The points below describe how the design relates to the GDPR. Each operator must make their own
assessment.

### Why the GDPR applies

- Recital 30 names IP addresses as online identifiers that can be used to identify a person.
  Article 4(1) defines personal data as information relating to an identifiable person.
- In Breyer (C-582/14, 19 October 2016) the Court of Justice held that a dynamic IP address is
  personal data for a website operator who has legal means to have the person identified with
  the help of the Internet provider.
- The address of a residential node belongs to a household's connection. NetPulse treats every
  community node's address, and everything linked to it, as personal data: location, network,
  results and the node's statistics. The node ID is a pseudonym, not an anonymization.
- Addresses of data center nodes run by companies are usually not personal data. The design
  does not distinguish, because it cannot tell reliably.

### Possible bases

| Processing | Basis that fits the design | Notes |
|---|---|---|
| Running a node for an operator who installed the agent | consent, Article 6(1)(a): the operator installs the agent after reading what it does. Or legitimate interest, Article 6(1)(f): operating the measurement network the operator chose to join | consent must be informed, so the Join page shows the summary above before the command. Consent can be withdrawn at any time (Article 7(3)): uninstalling the agent and deleting the node is that withdrawal, and it must be as easy as joining |
| Account, sign-in, contributor dashboard | performance of a contract, Article 6(1)(b), where the installation has terms of use. Otherwise legitimate interest | |
| Security: sessions with address, rate limits, audit log, Sybil detection, address history | legitimate interest, Article 6(1)(f) | the interest is protecting the network and third parties from abuse. Short retention is the balancing measure |
| Public profile, rankings | consent, Article 6(1)(a) | each switch is a separate, revocable choice and defaults to off |
| Handling reports and opt-outs | legitimate interest, and for the blocklist the interest of the requester | |
| Server and proxy logs | legitimate interest | |

Consent by installation has a weakness the design takes seriously: the person who installs the
agent is not always the only person behind the address. A node on a shared connection reports
the connectivity of a household. The agent collects nothing about what the people on that
connection do, but uptime of the connection is information about all of them. The operator of
the node is the one who can inform the people they share a connection with.

### Principles the design implements

- Data minimisation, Article 5(1)(c): the wire contract has no fields for host identity, the
  agent reads nothing outside its own process, bodies are discarded.
- Storage limitation, Article 5(1)(e): TTLs on every measurement table, and the cleanup job
  (`backend/internal/cleanup`) for the PostgreSQL tables listed under "Retention".
- Pseudonymisation: ClickHouse holds no node address in any table.
- Aggregation before publication.

### Rights of the people concerned

| Right | For node operators | For account holders | Status |
|---|---|---|---|
| Access (Article 15) and portability (Article 20) | `GET /api/v1/me/contributor/export` returns the community data as JSON: profile, account, nodes, score, node addresses, contributions, uptime, daily statistics, awards, firsts, pledges, events, released handles | `GET /api/v1/me/export` (6 per hour): profile, organizations, passkeys, sessions, API keys, nodes, notification channels and rules, saved views, own audit entries | implemented. A node without an account has no self service: the request goes to the contact of the installation and is answered by an operator, who must check that the requester controls the node. Proposed check: the requester pauses the agent at a time the operator names |
| Rectification (Article 16) | the owner corrects the estimated location down to city level (`ContributorNodePatch.location`), sets the display name | profile settings | in the contract |
| Erasure (Article 17) | `DELETE /api/v1/me/contributor/nodes/{id}` (with `?erase_measurements=true` also the stored measurements), `POST /api/v1/me/nodes/{id}/erase-measurements`, or uninstalling and asking the contact | `DELETE /api/v1/me` (after a grace period, or at once), `DELETE /api/v1/me/contributor/profile` | implemented. Procedures below |
| Objection (Article 21) and withdrawal of consent | pause, hide from the map, uninstall | switch off each publication | available |
| Restriction | `public_visibility = 'hidden'`, pause | switches | available |

The two export routes come from two contract documents and cover different parts. Neither is
complete alone: a contributor who wants everything calls both.

### Processors and recipients

The software itself sends personal data to nobody. Recipients arise from how an installation is
operated:

| Recipient | Receives | When |
|---|---|---|
| Hosting provider of the server | everything | always, unless self hosted. A processor under Article 28 |
| Mail provider | email addresses, notification contents | when mail is configured |
| Notification services (chat webhooks and similar) | what a user's own rule sends | when a user configures a channel |
| Remote GeoIP or routing data providers | a node address or prefix per lookup | only when a remote provider is enabled |
| Backup storage | a full copy | when backups go off site |
| Measured targets | the node's address, as the source of each measurement | always. They are not processors. They are independent third parties, and this is inherent in measuring |

An operator of an installation should keep the list of their actual processors with their
record of processing (Article 30) and have a process for breaches (Article 33). The incident
runbooks in `security/security-concept.md` cover the technical side.

## Deleting a node

Triggered by the owner (`DELETE /api/v1/me/contributor/nodes/{id}`), by an operator on request,
or by an operator for an unclaimed node whose operator proved control.

1. The node's identity is revoked (`node_identities.revoked_at`). The agent receives `revoked`
   at its next request and stops for good.
2. The node gets the status `retired`. Its assignments are deactivated.
3. The personal fields of the `nodes` row are cleared: both addresses, both prefixes,
   coordinates, city, region, display name, tags, last metrics, capabilities, local limits.
4. The history rows are deleted: `node_networks`, `node_locations`, `node_trust_scores`,
   `node_trust_state`, `node_agent_starts`, `node_claims`, `node_contributions`, `node_uptime_daily`. `node_events` rows are deleted except the final
   "retired" entry.
5. The row itself stays with its ID, former name, country, ASN and network type. Past incidents
   and assignments refer to it, and old measurements need country and network to be readable.
6. On request, the rows that carry the node ID are deleted from ClickHouse: `measurements`,
   `traceroutes`, `throughputs`, `node_metrics`, `agg_node_1h`, `agg_node_target_1m`,
   `agg_perspective_1m`. Without a request they expire by TTL (`architecture/data-retention.md`).
   The request is a row in `measurement_erasures`; the procedure is under "Deleting stored
   measurements".
7. The aggregates per target stay. They contain no node ID.
8. Backups made before the deletion still contain the data until they expire.

Implemented for `DELETE /api/v1/me/contributor/nodes/{id}`: steps 1 to 4 run in one transaction
(`community.handleDeleteNode` with `nodes.StopWork`, `nodes.ClearPersonal` and
`nodes.DeleteHistory`). Step 2 deactivates the active assignments and cancels open one-off jobs at
once, it does not wait for the next scheduler run. The final event is a `status_change` to
`retired` with `personal_data: deleted`. Deviations and open points:

- Step 6 runs when the owner asks for it: the checkbox in the delete dialog
  (`?erase_measurements=true`), or `POST /api/v1/me/nodes/{id}/erase-measurements` at any time,
  also for a node that is still measuring. An operator starts it with
  `POST /api/admin/v1/nodes/{id}/erase-measurements`.
- Region code and name are cleared with the city. The location code in the node name (for
  example `FRA`) stays, because the name stays.

When the agent deregisters itself (`POST /agent/v1/deregister`), steps 1 to 3 run at once in the
same transaction. The history rows (`node_networks`, `node_locations`, `node_events`) are not
deleted: there was no request for erasure, and the address history is kept for abuse handling.
They expire with the cleanup job. A node that an operator retires or revokes in the operations
center gets steps 1 and 2 at once and step 3 from the cleanup job 30 days later.

Uninstalling the agent without telling the platform deletes nothing on the server. The node goes
offline and stays in the database. Proposed and not implemented: a node that has been offline
for 90 days is retired automatically and then treated as above.

## Deleting an account

Requested with `DELETE /api/v1/me` (`backend/internal/publicapi/account/delete.go`,
`backend/internal/datarights`). Only accounts with the role `contributor` can delete
themselves. Staff accounts are removed by an administrator, so the last super administrator
cannot delete itself.

### Confirmation

The user confirms with one of: the current password, a passkey (a fresh assertion, as for new
recovery codes), or a single-use code sent to the account address (`POST /api/v1/me/deletion/code`,
valid 15 minutes, 3 mails per 10 minutes). An account that signs in with passkeys only has no
password and uses one of the other two. At most 5 attempts per 10 minutes; failed attempts are
audited (`account.delete_failed`).

### Grace period

By default the deletion is scheduled, not run:

1. The account is marked (`users.deletion_requested_at`, `deletion_scheduled_at`). The grace
   period is `NETPULSE_ACCOUNT_DELETION_GRACE_DAYS`, default 14 days, 1 to 90.
2. Every session of the account ends. API keys of the account stop working. Notifications to
   its channels stop.
3. Own nodes that measure are paused with the reason "owner requested account deletion".
4. A mail names the date and carries a link that cancels the deletion. It works once, until one
   day after the date. Signing in again also cancels it: the password sign-in without a second
   factor, the second factor, or a passkey sign-in. Cancelling resumes the nodes that are still
   paused for this reason, and the user gets a mail.
5. An administrator sees the scheduled deletions (`GET /api/admin/v1/account-deletions`) and can
   cancel or run one at once.
6. When the date has passed, the `datarights` job of the scheduler role deletes the account as
   below. It checks again under lock that the deletion was not cancelled. No mail is sent at
   that point.

`immediately: true` skips the grace period. `erase_measurements: true` also deletes the
stored measurements of the own nodes (see "Deleting stored measurements"). Retired nodes whose
measurements still exist get an erasure request in any case.

### The deletion

It runs in one transaction:

1. Every owned node is detached (`owner_user_id` cleared) and loses the texts the owner set
   (display name, tags, pause reason). Nodes still in service are retired: their identity is
   revoked and the agent receives `revoked`. The personal fields of the node rows are cleared by
   the cleanup job 30 days later, as for a node retired by an operator. There is no choice to
   keep the nodes running without an owner.
2. Enrollment tokens of the account are revoked.
3. In the audit log the email address is replaced by "deleted user", in the actor label and in
   the details of entries about the account. The rows stay with the user ID until they expire.
4. The user row is deleted. Deleted with it (`ON DELETE CASCADE`): sessions, passkeys, tokens,
   API keys, own notification channels and rules, saved views, the contributor profile, scores,
   daily statistics, awards, pledges, organization memberships.
   Before that, organizations in which the account is the only member are deleted (their nodes
   in service are retired) and open invitations to the address are removed. An account that
   owns an organization with other members is not deleted (`409`, already when the deletion is
   requested): the owner hands it over or deletes it first. Audit entries of organizations that
   name the address get "deleted user" instead.
5. Set to "nobody" (`ON DELETE SET NULL`): authorship of reviews and blocklist entries,
   `community_events.user_id`, the user of a quarantined handle, the requester of erasure
   requests.
6. The email address is not kept. A new account with the same address is a new account.

## Deleting stored measurements

Measurements in ClickHouse are deleted on request, for one node or for the targets of a
network that opted out. The request is a row in `measurement_erasures` (PostgreSQL), so a
crash or a restart resumes it.

- **One node.** Started by the owner (`POST /api/v1/me/nodes/{id}/erase-measurements`, 10 per
  hour, or the option when deleting the node), by an administrator
  (`POST /api/admin/v1/nodes/{id}/erase-measurements`, 30 per hour), or by an account deletion.
  Tables: `measurements`, `traceroutes`, `throughputs`, `node_metrics`, `agg_node_1h`,
  `agg_node_target_1m`, `agg_perspective_1m`. For a node that still measures, rows up to the
  time of the request are deleted (`cutoff`); for a retired or revoked node all rows.
- **A network.** An administrator starts it for a blocklist entry
  (`POST /api/admin/v1/blocklist/{id}/erase-measurements`). The targets the entry covers (host,
  prefix or ASN, as the blocklist matches them) are deleted from every table with a target ID:
  `measurements`, `traceroutes`, `throughputs`, `agg_1m`, `agg_5m`, `agg_1h`, `agg_1d`,
  `agg_node_target_1m`. For a prefix entry, measurements whose resolved address lies in the
  prefix are deleted as well. An entry that matches nothing is refused (`409`).

The `datarights` job (scheduler role) works table by table: it lists the partitions that hold
matching rows, runs `ALTER TABLE ... DELETE IN PARTITION ... WHERE ...` with
`mutations_sync = 2`, and checks that no matching row is left before it marks the table done.
Repeating a step is harmless. A failure is retried with a growing pause (1 minute up to 1 hour),
after 12 attempts the request is `failed` and shows in the operations center. Requests, results
and failures are audited (`measurements.erase_requested`, `measurements.erased`,
`measurements.erase_failed`). A second request for the same node or entry while one is open
returns the open one. Finished requests are kept 400 days.

What stays: per-target aggregates (`agg_1m` to `agg_1d`) hold no node ID and cannot forget one
node. Backups keep the data until they expire. An installation without the scheduler role or
without ClickHouse runs no erasures; the requests wait.

## Contributor accounts and public profiles

Contract: `api/contract-community.md`. Schema: `0008_community.sql`.

### Taking part is voluntary, in separate steps

| Step | What it means | Default |
|---|---|---|
| Run a node | works without an account | |
| Create an account and claim nodes | private dashboard with own nodes, statistics, score and distinctions | no profile exists |
| Create a profile | a handle is chosen. The profile is still private | `is_public = false` |
| Publish | each kind of detail has its own switch | all off, except "since" |

A score and distinctions are computed for every account with nodes, also without a profile.
They are visible to the owner only.

### The public identity is a pseudonym

- The public name is a handle: 3 to 30 characters from `a-z`, `0-9` and `-`. It is chosen by the
  user and is not derived from the email address or the account ID.
- Optional free fields: display name, a bio of at most 280 characters, a website (HTTPS only).
  Whatever the user writes there is public once the profile is. A real name in the display
  name is the user's choice. A display name that looks like the platform, an official role or a
  reserved name is refused, look-alike letters included.
- Email address, user ID, node names, node IDs, addresses, prefixes, cities and coordinates
  never appear in a public response.

A pseudonym protects only as far as it is not linked to a person elsewhere. A handle that the
user also uses on other platforms is such a link.

### The switches

| Switch | Default | What becomes public |
|---|---|---|
| `is_public` | off | the profile page: handle, display name, bio, website, member number, number of nodes and vantage points, mean uptime, whether IPv6 is present, distinctions, and counts of countries and networks |
| `on_leaderboard` | off | listing in rankings, the score and its components |
| `show_countries` | off | the list of countries with nodes. Without it only the number |
| `show_networks` | off | the list of networks (AS number and name). Without it only the number |
| `show_since` | on | "contributing since" as a month, never a day. It has an effect only when the profile is public |

- Nothing finer than a country is ever public, with any combination of switches.
- The details of a distinction follow the switches: "first node in country X" names the country
  only with `show_countries`.
- Entries in the community feed carry a handle only for public profiles.
- A private, hidden or unknown handle gets the same 404 answer, so that the existence of a
  private profile cannot be read from the response.
- An operator of the installation can switch public profiles and rankings off for everyone
  (`community.public_profiles_enabled`, `community.leaderboard_enabled`), and can hide a single
  profile as a moderation measure.

### Hidden nodes still count

`public_visibility = 'hidden'` removes a node from the public map and from public node counts.
It does not remove it from its owner's score. The score is computed from private data. A public
profile shows the number of nodes and vantage points including hidden ones, as numbers without
places. A contributor who wants no public trace of a node keeps the profile private as well.

### What the combination can reveal

Each switch is harmless alone. Together they can describe one household: a list of countries, a
list of networks, the month of joining and the time of a distinction such as "first node in
country X" can match the moment a cell appeared on the public map. Somebody who opts in fully
can be found by a determined observer. `security/threat-model.md` lists this as threat C-5.

Where the user is the only operator of community nodes in a country or a network, a public list
would tie every node there to the profile. The dashboard (`GET /api/v1/me/contributor`) names
those groups in `exposure`, and the profile page asks for confirmation, naming them, before it
saves a profile that newly lists them. Platform nodes do not count as someone else. Nodes the
owner has hidden are on no public list and are not named. The answer tells the user that
nobody else runs a community node in those groups, which is the warning itself.

The public map and the other breakdowns withhold such groups anyway (see "Limits", item 1). A
profile that lists them publishes what the map withholds. Unnamed feed events about a country
below the minimum group are not shown.

The member number is sequential. It shows the order in which contributors joined.

### Deleting a profile

`DELETE /api/v1/me/contributor/profile`:

1. The profile row is removed. The public page, the ranking entries and the handle in the feed
   disappear at once. Responses that are already cached expire with their cache time (60
   seconds for the community overview).
2. Distinctions stay recorded for the account and are visible only to the owner. If the user
   creates a profile again later, they are there.
3. The score keeps being computed privately.
4. The handle is released after 90 days. Until then nobody can take it, including the former
   owner under another account. This prevents somebody from taking over a name others still
   associate with the former owner. Released handles are recorded in `handle_quarantine`
   (migration `0009_community_ext.sql`) with the date from which they are free again.
5. The member number is not reused.
6. Nodes are not affected.

Deleting the account removes the profile in the same way and also removes the distinctions.

### Export

`GET /api/v1/me/contributor/export` returns as JSON everything stored about the contributor:
profile and switches, nodes with their settings and statistics, score with components, daily
history, distinctions and pledges. It needs a signed-in session and returns only the caller's
own data. Node addresses are part of it, because they are the caller's own data.

## Limits of this design

Stated here so that nobody has to find them out.

1. **Small groups.** Where a country, a network or a cell has one or two nodes, an aggregate
   describes those nodes. Every public breakdown and the replay of the past therefore withhold
   groups below `NETPULSE_PRIVACY_MIN_GROUP` community nodes or operators (default 3,
   `api/privacy-aggregation.md`). What remains: the rule counts operators, and an operator is an
   account, an organization or, for unclaimed nodes, a /24 or /48. One household with two
   accounts counts twice. A group that grows past the minimum is published from then on, also
   in the past where the snapshot of that time allowed it. Platform totals are not a breakdown
   and are not gated. Incidents follow their own thresholds. Snapshots written before ClickHouse
   migration 0011 publish no cells and no counts per country.
2. **Aggregates cannot forget one node.** The rollups per target hold no node ID, so a deleted
   node cannot be subtracted from them. For a combination of country and network with a single
   node, those rollup rows describe that node's connection without naming it.
3. **Timing.** Live signals show when a cell is active. For a cell with one node that is a
   record of one connection. Such cells must not be published.
4. **Targets see node addresses.** A target operator who compares logs with the public map can
   narrow down which requests came from nodes.
5. **Staff can see addresses.** Everyone with the role `analyst` or higher sees node addresses,
   locations and owners. Access is logged for changes, not for reads.
6. **Deletion depends on the scheduler role.** The cleanup job, scheduled account deletions
   and measurement erasures run there. An installation without that role running deletes
   nothing after the fact. See "Retention".
7. **Backups** keep deleted data until they expire.
8. **The location is an estimate** and can be wrong in both directions: too coarse to be
   useful, or by accident close to the real place.
