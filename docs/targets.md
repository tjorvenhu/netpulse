# Targets

What NetPulse measures, why it may measure it, and how an endpoint gets on or off the list.

Code: `backend/internal/registry` (service), `registry/catalog` (built-in content),
`registry/netpolicy` (address rules, blocklist matching), `registry/params` (measurement params).

## Entities and targets are different things

An **infrastructure entity** is a thing that exists: a resolver service, a root server letter, a
cloud region, an exchange. It has a name, an operator, a place. It carries no permission to measure
anything. Creating or importing an entity never causes a single packet.

A **target** is one endpoint that may be measured: a host, an address family, the protocols and
ports that are allowed, a request budget, and the basis for measuring it at all. A target can point
at an entity. Only a target that is approved, enabled, passes validation and is not on the
blocklist is given to nodes.

This separation is why a sync of 1,000 exchanges from a public registry is harmless: it creates
entities. A person decides which of them become targets.

## What a target must satisfy

`registry.CheckTarget` checks every input before it is stored. The same rules run again when a
target is approved or enabled.

| Field | Rule |
|---|---|
| `host` | An IP address or a fully qualified hostname. No port, no path, no single label. |
| `host`, address | Must be a public address: not private, loopback, link-local, carrier grade NAT, multicast, documentation, benchmarking, unique local, cloud metadata, or an IPv4 address of those kinds embedded in IPv6. |
| `host`, name | Not a special-use name (`localhost`, `local`, `internal`, `lan`, `home.arpa`, `onion`, `test`, `invalid`, `example` and others) |
| `ip_version` | 4 or 6 for an address, matching it. 0, 4 or 6 for a name (0: both). |
| `protocols` | Known measurement types. `throughput` only for targets of category `throughput`. |
| `category` `throughput` | Anchor, hostname (no IP literal), approval basis `own_infrastructure`. See "Throughput endpoints". |
| `ports` | Each port must be on `protocol.AllowedPorts` for one of the listed protocols. Anchors are NetPulse nodes and may use other ports. |
| `measurement_config` | Only for listed protocols. Interval not below the protocol minimum (30 s, traceroute 300 s). Port from `ports`. Params pass the protocol's limits, unknown keys are refused. |
| `max_requests_per_min` | 1 to 600, across all nodes |
| `max_nodes`, `min_nodes` | 1 to 500, `min_nodes` not above `max_nodes` |
| `priority` | 1 to 100 |
| `scope` | `global`, `continental`, `regional`, `local`. An anycast target is global or continental. A regional or local target needs coordinates or a country. |
| Blocklist | Host and AS number must not be covered by an entry |
| Duplicates | One target per host and address family |

### Validation status

| Status | Meaning |
|---|---|
| `ok` | The rules hold. For a hostname: every address it resolved to is public. |
| `unknown` | The name has not been resolved yet, or does not resolve at the moment |
| `failing` | A rule is broken, the blocklist covers the target, or the name resolves to an address that is not public. A failing target is not measured, and its assignments are removed at once. |

A name that does not resolve is `unknown`, not `failing`: an outage of a target's DNS is something
to measure, not a reason to stop measuring. `Service.Run` revalidates all targets every six hours.
A name that starts to resolve to a private address after its approval (DNS rebinding) fails at the
next revalidation. Independent of that, every agent checks every address at connect time.

### Address rules

The controller's address rules are a copy of the agent's (`agent/internal/netguard`), because the
backend must not import the agent module. Two tests keep them equal:

- `TestRulesMatchAgentSource` reads the agent's `policy.go` and compares every prefix, the cloud
  metadata addresses and networks and the reason names with the copy.
- `TestCheckAddrVectors` runs 77 addresses with their expected verdicts
  (`registry/netpolicy/testdata/vectors.json`). The table was checked against the agent's real
  `netguard.CheckAddr` with a temporary test in the agent module, last after the netguard hardening
  (metadata networks of AWS, GCP and Tencent).

The agent stays the authority: it checks at connect time, after DNS resolution and on every
redirect. The controller's copy only keeps bad targets from being planned.

## Review workflow

```
pending_review ── Approve ──▶ approved ── Disable ──▶ disabled
pending_review ── Reject ───▶ rejected               disabled ── Enable ──▶ approved
rejected ──────── Reopen ───▶ pending_review
any status ────── OptOut ───▶ opted_out ── Reopen (administrator only) ──▶ pending_review
```

Where a new target starts depends on where it comes from:

| Origin | Starts as | Note |
|---|---|---|
| Built-in catalog | `approved` | Basis and note come from the catalog entry and were reviewed in the repository |
| Discovery (sync of an external source) | `pending_review` | |
| Community suggestion | `pending_review` | Basis `community_submitted`. That is not a basis for approval: the reviewer has to name one. |
| Operator in the admin | `pending_review` | |

An approval needs a basis and a note that says what the basis rests on:

| Basis | Meaning |
|---|---|
| `public_service` | The operator runs the endpoint for use by the public (a public resolver, a root server, a public time server) |
| `operator_documented` | The operator documents the endpoint for this kind of use (a regional service endpoint, a trace endpoint) |
| `own_infrastructure` | NetPulse or the operator of the instance runs it |
| `explicit_permission` | The operator agreed in writing. The note says who and when. |

Rules of the workflow:

- Every change writes a row to `target_reviews` with who, what and the difference
  (`{"field": {"from": ..., "to": ...}}`).
- A target that stops being measurable loses its assignments and open jobs in the same
  transaction, and exactly the nodes that had them get a new plan version.
- An edit that changes what is measured (host, address family, anchor flag) sends an approved
  target back to `pending_review`, unless an administrator made the edit. An approval is for an
  endpoint, not for a row.
- `opted_out` is final. Only an administrator can reopen it, and the target then needs a new
  approval.
- A duplicate is merged into the target that stays (`merged_into`). It keeps its row, because
  results point at its ID, leaves every list and is never measured again.

## Blocklist and opt-out

An operator who does not want to be measured writes to the contact on the public site. The request
becomes a blocklist entry: an address range, a hostname, a domain suffix or an AS number.

`AddBlocklistEntry` enforces the entry before it returns:

1. Every target the entry covers is disabled, with a review row that names the entry.
2. Its assignments are deactivated and its open jobs cancelled.
3. Every node gets a new plan version, because every plan carries the blocklist and the agents
   enforce it at connect time as well.

After that nothing under the entry can be created, approved or enabled. The scheduler checks the
blocklist again on every run.

Removing an entry does not bring targets back. A person enables them one by one.

An entry can have an expiry. Expired entries stop blocking and are removed by `PruneBlocklist`.

A suffix needs at least two labels. A whole top-level domain is refused as a probable typo.

## Anchor targets

A node with `ownership = 'platform'` and `role = 'anchor'` becomes a target by itself. The
Prepare step of every scheduler run calls `registry.SyncAnchors` (`backend/internal/registry/anchors.go`):

- One target per anchor and address family the node has (`nodes.ipv4`, `nodes.ipv6`): category
  `anchor`, `is_anchor`, `anchor_node_id`, protocol `ping`, slug `anchor-<public id>-v4` or `-v6`,
  `source_ref` `anchor-node:<node id>:v4`. Created approved (origin `anchor`) with the basis
  `own_infrastructure`.
- The host, network and location follow the node. A change of the host keeps the approval: the
  endpoint is the same platform machine.
- The target is measured while the node is `online`, `degraded` or `updating`. Otherwise, when the
  node stops being a platform anchor or loses the address, `enabled` is switched off and the
  assignments end; the status stays `approved`, so the target resumes without a new review.
- A target that cannot be created or moved (blocklisted address, another target with the same
  host) is skipped and logged. One that cannot follow a new address is paused, never left on the
  old one.
- Rows are recognised by `source_ref` only. An anchor target an operator created by hand is never
  touched, and a status an operator set (disabled, rejected, pending review) stands.

Anchor targets are measured by the plan `anchors-ping` in the bucket `node_to_node`. A node takes
part only when its operator sets `NETPULSE_ALLOW_NODE_TO_NODE=1`; without that the anchors have
targets but no observers.

## Throughput endpoints

Throughput tests move megabytes, so their far end is never a third party. A throughput endpoint is
a `netpulse-server` process with the role `throughput` that the platform runs itself
(`architecture/throughput.md`). It becomes a target like this:

1. Run the role behind the reverse proxy with a public certificate on port 443, for example as
   `speed-fra.netpulse.example`.
2. Create a target in the operations center: category `throughput`, the host name, anchor on,
   protocols `throughput` (ping, tcp and tls may be added), ports `443`.
3. Approve it with the basis `own_infrastructure` and a note that names where the process runs.
   The registry refuses any other basis for this category.
4. Create a measurement plan of type `throughput` and switch `scheduler.allow_throughput` on.

What the registry enforces for the category:

| Rule | Error |
|---|---|
| `throughput` in `protocols` only for category `throughput` | `throughput_needs_category` |
| category `throughput` is an anchor | `throughput_needs_anchor` |
| category `throughput` has a hostname, not an IP literal | `throughput_needs_hostname` |
| category `throughput` lists the protocol `throughput` | `throughput_needs_protocol` |
| category `throughput` offers port 443 | `throughput_needs_port` |
| approval of category `throughput` only with basis `own_infrastructure` | `throughput_needs_own_infrastructure` |

An anchor of category `anchor` cannot carry `throughput` any more: the protocol needs the
category `throughput`. The operations API answers the same rules as field errors (`is_anchor`,
`host`, `protocols`, `ports`).

Throughput endpoints are not listed on the public site. The agent accepts a throughput task only
for hosts the plan lists in its signed field `throughput.hosts`, which the controller fills from
approved targets of this category.

## Built-in catalog

The catalog ships with the controller as YAML in `backend/internal/registry/catalog`. Version
researched on 2026-12-03 from the operators' own documentation.

| File | Content | Targets |
|---|---|---|
| `dns-resolvers.yaml` | Public recursive resolvers of 14 operators: UDP and TCP 53, DoT, DoH where the operator offers them | 54 |
| `dns-root.yaml` | The 13 root server letters, IPv4 and IPv6 | 26 |
| `dns-tld.yaml` | Name servers of large top-level domains | 40 |
| `ntp.yaml` | Public time servers of operators that publish them for general use | 16 |
| `cloud-aws.yaml` | One regional service endpoint per AWS region | 34 |
| `cloud-gcp.yaml` | One regional service endpoint per Google Cloud region | 43 |
| `cloud-azure.yaml` | One regional service endpoint per Azure region | 32 |
| `cloud-other.yaml` | Oracle Cloud, DigitalOcean, OVHcloud, Scaleway, Hetzner | 75 |
| `cdn-reference.yaml` | A trace endpoint that the operator documents for diagnosis | 1 |
| `providers-status.yaml` | Providers with their public status pages, no targets | 0 |
| `plans.yaml` | The 13 built-in measurement plans | |

In total: 72 providers, 268 entities, 321 targets (136 on the basis `public_service`, 185 on
`operator_documented`), 13 plans. No catalog target is an anchor and none allows throughput.

Every entry carries the URL of the operator's documentation it rests on (`source_url`) and a note
that says what the operator documents (`approval_note`). `catalog.Check` refuses an entry without
them, and it holds catalog targets to tighter budgets than the admin allows: at most 240 requests
per minute across all nodes and at most 100 nodes.

### What is deliberately not in the catalog

Each file has an `excluded` list: 73 endpoints that were looked at and left out, with the reason
and the source. The decision is kept so that it is not made again by accident. The main groups:

- **Terms that forbid it.** `pool.ntp.org` (the pool asks for at most one request per 30 minutes
  from a client and forbids fixed-interval use and default configuration without agreement),
  resolvers whose terms exclude automated or commercial use or limit use to individuals.
- **No statement that the public may use it.** Connectivity checks that vendors run for their own
  clients (Android, Apple, Windows, Firefox, Ubuntu), `time.apple.com`, `time.windows.com`.
- **Documented for a single diagnosis by hand only.** The Fastly and Gcore debug endpoints.
- **Could not be verified.** Operators whose documentation was not reachable or does not name the
  endpoints. One root server letter does not answer ICMP and is measured with DNS only.
- **Services that were shut down or announced their end.**

### Loading

`LoadEmbeddedCatalog` runs at every controller start. It is safe to run any number of times.

- Rows are matched by slug through the table `registry_catalog_state`, which remembers what the
  loader wrote last time.
- A field is updated only when the row still holds the value the loader wrote. Anything an
  administrator changed stays, and so does a status an administrator set. The report counts fields
  where the catalog and an administrator disagree (`fields_kept`).
- A second load of the same catalog writes nothing and does not trigger the scheduler.
- A new catalog target that the blocklist covers, or whose host already exists as another target,
  is skipped and named in the report.
- A row with the slug of a catalog entry that the loader did not write is adopted without changes.
- A target that left the catalog is disabled, with a review row. A plan that left it is paused.
- A row an administrator deleted is not created again.
- A catalog that fails `catalog.Check` is not loaded at all.

### Built-in plans

All are marked `built_in`, can be edited and are not deleted by the loader.

| Plan | Type | Interval | Observers per target | Networks at least | Bucket |
|---|---|---|---|---|---|
| Public resolvers, DNS over UDP | dns | 120 s | 12 | 6 | global_reference |
| Public resolvers, encrypted DNS (DoT) | dns | 300 s | 8 | 4 | global_reference |
| Public resolvers, encrypted DNS (DoH) | dns | 300 s | 8 | 4 | global_reference |
| Root servers | dns | 300 s | 15 | 8 | global_reference |
| TLD name servers | dns | 1,800 s | 6 | 4 | global_reference |
| Reference ping | ping | 60 s | 12 | 6 | global_reference |
| Cloud regions, HTTPS | http | 300 s | 6 | 3 | regional, within 3,000 km |
| Cloud regions, TCP connect | tcp | 300 s | 8 | 4 | supra_regional |
| Connectivity check endpoints, HTTPS | http | 300 s | 12 | 6 | global_reference |
| TLS certificates | tls | 21,600 s | 3 | 2 | global_reference |
| Traceroute to reference targets | traceroute | 1,800 s | 8 | 5 | global_reference |
| NTP | ntp | 900 s | 6 | 3 | global_reference |
| Anchors, node to node ping | ping | 60 s | 10 | 4 | node_to_node |

A target can slow a plan down for itself (`measurement_config.<type>.interval_sec`) and the
scheduler stretches intervals further when a target's request budget is tight. See
`docs/architecture/scheduler.md`.

## Limits of this version

- Coordinates of cloud regions are approximations from the operators' region descriptions (city or
  metropolitan area), with an accuracy value per entry.
- The anycast flag of an entry rests on the operator's documentation where there is one, and on
  the observed behaviour otherwise.
- A merge does not move tags, budgets or protocols to the surviving target.
- A blocklist entry by address range covers hostnames only through revalidation and through the
  agents' check at connect time, not at the moment it is added.
- The catalog loader does not delete rows. Removing a provider or an entity from the catalog leaves
  the row and only forgets its bookkeeping.
