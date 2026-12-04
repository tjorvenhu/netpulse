# Abuse reports and opt-out

NetPulse sends small measurements to public Internet infrastructure. Some operators will not
want that. This document says how a network operator stops it, what the platform then does, how
long it takes, and which rules the measurements follow in the first place.

It is written for two readers: the operator of a measured network, and the person who runs a
NetPulse installation and has to answer that operator.

"Recommended" marks steps of the process that operators follow by hand and that the software
does not enforce.

## If your network is being measured

### How you recognize the traffic

- HTTP requests carry a User-Agent of the form
  `NetPulse-Agent/<version> (+https://<site>/about/measurements)`. The link is meant to lead to
  a page that explains the project and names the contact for opt-out. The site is a setting of
  the installation, so the exact string differs per installation. The agent builds the link from
  the address of its controller and the path `/about/measurements`, unless its operator set
  another link (`NETPULSE_INFO_URL`). The website in this repository (`apps/web`) serves that
  page: what is measured, with which limits, and how to stop it, with a link to the report form.
  An installation without the website has to serve its own page there, or redirect the path to a
  page with the contact (`../operations/deployment.md`).
- The requests come from many different networks, because the agents run on contributors'
  machines. There is no fixed list of source addresses, and the platform does not publish the
  addresses of its nodes.
- The traffic is one of: ICMP echo, DNS queries, a TCP connect, a TLS handshake, an HTTP `GET`
  or `HEAD`, an NTP exchange, a QUIC handshake, or a traceroute. Nothing else exists in the
  agent.

Other protocols carry no identification. A ping has no field for it. If you see traffic that
does not match the list above, it is not a NetPulse measurement.

### How to ask

Use either way:

1. `POST /api/v1/reports` on the public API of the installation, with the kind `opt_out`
   (JSON fields `kind`, `contact`, `subject`, `message`). The website sends the same request
   from its form at `/about/measurements/report`.
2. The contact address the installation publishes.

Say what should not be measured. Any of these is accepted:

| You name | Example | Effect |
|---|---|---|
| An address or prefix | `192.0.2.0/24`, `2001:db8::/32` | no measurement to any address inside |
| A hostname | `ns1.example.org` | no measurement to that name |
| A domain with everything below it | `example.org` and all subdomains | no measurement to the name or any name under it |
| An autonomous system | `AS64500` | no measurement to any prefix the platform sees announced by it |

You do not need to give a reason. A contact address is needed so that the operators can confirm
the scope and tell you when it is done.

### What you can expect

| Step | Time |
|---|---|
| A person reads the request | within one working day (target of the process, not a guarantee of every installation) |
| The entry is active on the controller | at once when the operator saves it |
| Agents that are connected stop | within about two minutes after that |
| Agents that have lost contact to the controller stop | when their plan expires, at most 6 hours after it was issued |
| Confirmation to you | when the entry is saved |

You do not have to prove ownership before measurements stop. Stopping costs the platform
little, so it stops first and asks afterwards.

## What happens technically

### 1. The report is recorded

`POST /api/v1/reports` writes a row in `abuse_reports` with kind (`opt_out`, `abuse`,
`data_removal`, `other`), contact, subject and message. The route is rate limited per source
address. Operators see open reports in the operations center under Community, Reports
(`GET /api/admin/v1/reports`). A new report raises the notification `report.created` on the
platform channels whose rules take it (operations center, Notifications). The message names kind
and subject and links to the reports page; contact and message of the reporter stay in the
operations center.

### 2. An operator adds a blocklist entry

`POST /api/admin/v1/blocklist` writes a row in `target_blocklist`:

| Field | Content |
|---|---|
| `kind` | `cidr`, `hostname`, `domain_suffix` or `asn` |
| `value` | the prefix, name, suffix or AS number |
| `origin` | `opt_out` (or `abuse_report`, `admin`, `system`) |
| `reason` | what was asked for |
| `requested_by` | contact of the requester |
| `expires_at` | empty for a permanent entry |

In the same transaction (see `../architecture/data-model.md`, plan version token):

1. Targets that match the entry get the status `opted_out`, with a `target_reviews` row. No
   discovery connector may set such a target back.
2. Assignments for those targets are deactivated.
3. The plan version of every node is changed, because every plan carries the blocklist.
4. An audit entry is written.

### 3. Agents enforce it

1. With its next heartbeat (every 30 to 60 seconds) each agent sees a plan version that differs
   from the one it runs, and fetches the new plan.
2. The new plan no longer contains tasks for the blocked targets, and its `Blocklist` field
   lists the entries.
3. The agent loads the list into its address guard (`Guard.SetBlocklist`). From then on the
   guard refuses, before any packet is sent:
   - an address inside a blocked prefix, also when a different, allowed hostname resolves to it,
   - a blocked hostname, and every name below a blocked suffix,
   - a redirect that leads to either,
   - a DNS query for a blocked name or a name below a blocked suffix, sent to any resolver.
     A resolver asked for such a name would query the name servers of whoever opted out.
     The controller leaves such DNS tasks out of the plan, the agent refuses them anyway.
4. A refused measurement is reported with the error class `blocked_by_policy`. Ingestion and
   detection must not count it as a failure of the target.

The entry therefore works at two levels. The controller stops planning the measurement. The
agent refuses it even if a plan asked for it, including a plan from a controller that made a
mistake.

### AS numbers

The agent's guard understands prefixes, addresses, hostnames and domain suffixes (sent as
`.example.org`). It has no routing table and cannot tell which AS an address belongs to. An `asn`
entry is therefore handled by the controller in two ways:

1. Targets with that ASN are set to `opted_out` and never planned.
2. Every plan carries the prefixes the platform knows for the AS as CIDR entries, so the agent
   also refuses addresses of the AS that it reaches through other names or redirects. Known
   means: prefixes of the routing watchlist whose expected origins contain the AS, and prefixes
   that RIS Live showed announced by the AS within the retention of `routing_events` (7 days).
   The routing data is read again at most every 10 minutes. A prefix that the AS starts
   announcing later is covered once the controller has seen it and the agent has fetched its
   next plan.

Limits: at most 512 prefixes per AS and 4096 for all AS entries of a plan. Announcements
shorter than /8 (IPv4) or /16 (IPv6) are not taken, they are a mistake or a hijack. When an AS
has more known prefixes than fit, the controller logs a warning. The agent then enforces the
prefixes that fit, and the controller still keeps all targets of the AS out of the plan. An AS
that the platform has no routing data for is enforced by the controller only. For a complete
block, add its prefixes as `cidr` entries as well.

### What an opt-out does not cover

- Traceroutes to other targets can pass through your routers. A hop sees packets with an
  expiring TTL, at most three per hop and measurement. An entry for your prefix stops
  measurements to it, not paths through it. If transit traffic of that kind is a problem,
  write to the contact and say which routers are affected.
- Other measurement projects. NetPulse installations are independent of each other. An opt-out
  applies to the installation you sent it to.
- Results already collected. See the next section.

## Time to effect, in detail

| Case | Delay after the entry is saved | Why |
|---|---|---|
| Agent with a working connection | up to one heartbeat interval (30 to 60 seconds), plus the time to fetch the plan | the agent polls. Nothing is pushed |
| Measurement already running | finishes. At most 60 seconds, the upper limit for one task | a running measurement is not aborted |
| Agent that cannot reach the controller | until its plan expires, at most 6 hours after issue | `protocol.MaxPlanValidity`. The agent runs its last plan alone, but never beyond the expiry |
| Agent that was offline and returns | never measures the entry: it needs a new plan to start, and that plan has the blocklist | plans are not reused after expiry |
| All agents at once, in an emergency | 30 to 60 seconds for connected agents | the global emergency stop, see `security-concept.md` |

The six hour case is rare. It needs an agent that can reach your network and cannot reach the
controller.

## What data is kept

| Data | Kept | Why |
|---|---|---|
| The blocklist entry | as long as the opt-out is in force | without it the opt-out would stop working. It contains the prefix or name, the reason and the requester's contact |
| The report | 2 years (730 days) after it was resolved or rejected. The cleanup job deletes it (`backend/internal/cleanup`) | to recognize a repeated complaint and to answer questions about what was done |
| The requester's contact in the entry | can be cleared with `PATCH /api/admin/v1/blocklist/{id}` (`requested_by`). The entry itself stays | the contact is personal data, the prefix is not |
| Earlier measurement results for the target | they expire with the normal retention: raw results after 7 days, aggregates later | results are measurements of a public service, taken while it was a listed target |
| Incidents that mention the target | kept | the public record of what happened |
| The audit entry of the operator's action | 400 days by default, settable from 90 days (`retention.audit_log_days`) | accountability |

Deleting earlier results before they expire is possible on request (report kind
`data_removal`, or with the opt-out). An operator opens the blocklist entry in the operations
center and chooses "delete stored measurements"
(`POST /api/admin/v1/blocklist/{id}/erase-measurements`, permission `blocklist.write`). The
`datarights` job deletes the rows of the covered targets from every ClickHouse table with a
target ID, and for a prefix entry the measurements whose resolved address lies in the prefix
(`../privacy.md`, "Deleting stored measurements"). The page "Data rights" shows when it is done;
the operator then confirms to the requester. An entry that covers no target is refused.

Blocklist entries are not published. A public list of networks that asked not to be measured
would itself be a disclosure.

## How operators handle reports

### An opt-out

1. Read the report. Work out the scope: prefix, name, suffix or AS.
2. Add the blocklist entry with origin `opt_out`. Do this before any further question.
3. Check the scope. If the request names something large or central (a public resolver, a root
   server, a large content network) and the sender is not obviously its operator, save the
   entry with an expiry of 30 days (recommended) and verify. Evidence that is enough: the mail
   comes from the organization's domain, the contact matches the abuse or technical contact in
   the registry data of the prefix, or the request was sent from an address inside the prefix.
4. If verification fails, let the entry expire and note that in the report. If it succeeds,
   remove the expiry.
5. Confirm to the requester: what was blocked, since when, and that agents out of contact stop
   within 6 hours at the latest.
6. Set the report to `resolved` with a resolution text.

Why verify at all: an opt-out for a prefix one does not operate is a way to blind the
observatory for a competitor's network or for a service many people depend on. Why not verify
first: because the far more common case is an operator with a real concern.

### An abuse report

An abuse report says that the traffic did harm or broke a rule: too many requests, the wrong
kind, or traffic to something that is not a public service.

1. Add a blocklist entry first, origin `abuse_report`.
2. Find out what was measured: the target, its plans, the nodes, the interval
   (`GET /api/admin/v1/assignments?target=`, the target's history, Explore).
3. Compare with the limits: the target's budget (`max_requests_per_min`, `max_nodes`), the
   interval floor of 30 seconds per task, the parameters.
4. Decide what went wrong:

   | Finding | Action |
   |---|---|
   | The target should never have been approved | reject it, review how it got in (`target_reviews`, the discovery source), check similar targets from the same source |
   | The plan was too aggressive | pause the plan, lower the budget, activate again |
   | One node sent more than its plan asked for | quarantine the node, inspect its results, consider revoking it |
   | Traffic does not match any plan | it may not be NetPulse traffic. Say so, with what was and was not measured |
   | The cause is unknown and traffic continues | global emergency stop |

5. Answer the reporter with facts: what was sent, how often, from how many nodes, since when,
   why the target was listed, and what was changed.
6. Resolve the report. If the cause was a defect, open an issue. If it was a security defect,
   follow the disclosure process in `security-concept.md`.

The platform cannot tell a reporter which addresses its nodes use. It can confirm whether a
given request pattern matches a plan.

### Removing an entry

Only on request of the party that asked for it, or when a temporary entry expires. Removal is a
blocklist change like any other: audit entry, new plan versions. The affected targets stay
`opted_out` until an operator reviews and approves them again.

## Measurement etiquette

The rules the platform holds itself to. Each one is enforced in code, and the place is named.

| Rule | Enforcement |
|---|---|
| **Documented targets only.** A measurement goes to a registry entry that a person approved, with a recorded reason: public service, documented by its operator, own infrastructure, explicit permission, or a reviewed community submission | `targets.status = 'approved'`, `approval_basis`, `target_reviews`. The scheduler reads nothing else |
| **No scanning.** No address ranges, no port ranges, no discovery by probing. Ports come from a closed list per measurement type | `protocol.AllowedPorts`, `Guard.CheckPort`. There is no module that takes a range |
| **Identify yourself.** HTTP requests carry a User-Agent with the project name and a link. The agent does not imitate a browser | `measure.Env.UserAgent`. `HTTPParams` has no field for headers |
| **Low rates.** One task runs at most every 30 seconds per node, traceroutes at most every 5 minutes. A target receives at most 60 requests per minute from the whole network, from at most 50 nodes, unless a reviewer sets other numbers for it | `protocol.MinTaskIntervalSec`, `protocol.MinTracerouteInterval`, `targets.max_requests_per_min`, `targets.max_nodes` |
| **Small requests.** Ping: at most 20 packets of at most 1400 bytes, at least 100 ms apart. HTTP: `GET` or `HEAD`, at most 1 MiB of the response is read, and it is discarded. Traceroute: at most 3 probes per hop | hard limits in `protocol/params.go`, checked by controller and agent |
| **No load tests against third parties.** Throughput measurements run only against endpoints the platform operates itself, and only on nodes whose operator switched them on | `ThroughputParams`, `LocalLimits.AllowThroughput` |
| **No cache busting on other people's resolvers.** Random query names are allowed only for the platform's own reference zones. The agent checks this against the zones its operator configured, not against the plan | `DNSParams.RandomPrefix`, `NETPULSE_DNS_REFERENCE_ZONES` |
| **No credentials, no cookies, no request bodies, no form submissions** | `HTTPParams` |
| **Private networks are never touched.** Loopback, private, link-local, carrier NAT, multicast and metadata addresses are refused, also after DNS resolution and redirects | `agent/internal/netguard` |
| **Spread in time.** Tasks start with a random offset so that nodes do not hit a target in the same second | `Task.JitterSec` |
| **Stop when asked.** Opt-out as described above, without a required reason | `target_blocklist`, plan blocklist |
| **Say what you measure.** The target list with origin and basis is documented | `../targets.md`, `../data-sources.md` |

The two "own infrastructure only" rules have a known weakness against a controller that is
itself hostile: they depend on the anchor mark, which the controller sets. The port list does
not: the anchor mark opens no port beyond `protocol.AllowedPorts` and the agent's own list
`netguard.AnchorPorts`, which is empty. The threat model describes this (`threat-model.md`,
B3-2).

The rate limit per target is enforced by the scheduler when it assigns nodes. The agent
enforces its own total rate and traffic limits, not a limit per destination. A cap per
destination inside the agent does not exist. The threat model names it as needed
(`threat-model.md`, B3-1).
