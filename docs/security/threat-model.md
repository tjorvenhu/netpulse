# Threat model

NetPulse asks strangers to run software that sends network traffic on command of a central
server, and it publishes conclusions drawn from what those strangers report. Both halves can be
abused. This document names the assets, the attackers, the boundaries and the threats, says what
the design does about each, and says what remains.

The constructive counterpart, with procedures, is `security-concept.md`.

## Scope and status

In scope: agent, controller, ingestion, scheduler, registry, intelligence, the two web
applications, the three API surfaces, the data stores, the update channel and the build.

Out of scope: physical security of servers, the security of the operator's host beyond what the
agent can influence, and the hosting provider.

State of the mitigations, checked against the code of branch `build/v1` on 2026-12-04:

- The column "Mitigations in this design" describes code that exists, with the package that
  implements it. Parts marked "proposed" or "planned" do not exist.
- The column "Residual risk" names what the code does not cover.
- A mitigation counts as done only when a test proves it. Not every row has a test of its own.
  Rows that say so (B1-3, B1-7, B3-11) lack one. The last section lists what is not done.

Method: STRIDE per trust boundary. S is spoofing, T tampering, R repudiation, I information
disclosure, D denial of service, E elevation of privilege.

## Assets

| ID | Asset | Why it matters |
|---|---|---|
| A1 | The measurement network as a traffic source | thousands of hosts in many networks that send packets on request. The most dangerous thing the platform owns |
| A2 | Operator hosts and their local networks | the agent runs inside homes and companies. It must never become a way into them |
| A3 | Node identities (Ed25519 private keys on nodes, public keys in `node_identities`) | whoever holds a key speaks as that node |
| A4 | Controller signing keys (`controller_keys`) | whoever holds one can sign plans |
| A5 | Release signing key | whoever holds it can ship code to every node that updates automatically |
| A6 | `NETPULSE_SECRET_KEY` | opens every sealed column: controller private keys, TOTP secrets, notification credentials |
| A7 | Integrity of measurements and of the conclusions (incidents, states, rankings) | the product is its credibility |
| A8 | Personal data: node addresses and locations, accounts, contact details in reports | residential addresses are personal data. A leak harms people who helped |
| A9 | Accounts and sessions, above all administrator accounts | the operations center can change everything |
| A10 | Availability of ingest, APIs and website | an observatory that is down during an outage is useless |
| A11 | Third parties: the targets | they did not ask to be measured. They must not be harmed |

## Actors

| ID | Actor | Capability | Typical goal |
|---|---|---|---|
| T1 | Anonymous Internet user | can call the public API, the agent API and the enrollment endpoint | scrape, overload, find node addresses, find bugs |
| T2 | Malicious community node operator | owns one or many valid node keys, controls the agent's host and network | poison statistics, fake incidents, win rankings, learn about the platform |
| T3 | Malicious target operator | controls a host that nodes measure, and its DNS | attack agents through responses, learn node addresses, be measured into looking good |
| T4 | Compromised controller | controls the server, the database and the plan signing keys | use the node network for attacks, reach into operator networks |
| T5 | Compromised contributor account | a signed-in user with role `contributor` | abuse own nodes, pivot through user-controlled features (webhooks, profile text) |
| T6 | Compromised administrator account | a session with role `administrator` or above | everything the operations center allows |
| T7 | Network attacker between agent and controller | can read and change traffic where TLS is terminated or broken: a hostile proxy, a corporate TLS inspection box, a mis-issued certificate | inject work, stop nodes, replay requests |
| T8 | Supply chain attacker | can alter a dependency, a base image, the build, the install script or a release artifact | code execution on servers or nodes |

## Trust boundaries

```mermaid
flowchart TB
  subgraph internet["Internet, untrusted"]
    U["Anonymous users and browsers"]
    TG["Targets"]
    EXT["External sources and webhook receivers"]
  end
  subgraph ophost["Operator host, trusted by its operator only"]
    AG["netpulse-agent"]
    LAN["Local network and cloud metadata"]
  end
  subgraph edge["Edge"]
    RP["Reverse proxy, TLS"]
  end
  subgraph platform["Platform, trusted"]
    API["netpulse-server api role"]
    WRK["Other roles"]
    WEB["apps/web and apps/admin"]
    PG[("PostgreSQL")]
    CH[("ClickHouse")]
    NA[("NATS")]
  end
  subgraph dockerhost["Docker host of the platform"]
    HU["netpulse-updater, root"]
  end
  subgraph build["Build and release"]
    CI["Build pipeline"]
    RK["Release key, offline"]
  end

  U -->|"B1 public API, sessions"| RP
  AG -->|"B2 agent API, signed"| RP
  RP --> API
  RP --> WEB
  AG -->|"B3 measurement traffic"| TG
  AG -.->|"B4 must never happen"| LAN
  API --> PG
  API --> NA
  WRK --> CH
  WRK -->|"B6 outbound fetches"| EXT
  CI -->|"B7 signed releases"| AG
  RK --> CI
  API -->|"B9 update request file"| HU
  CI -->|"B9 signed release"| HU
```

| ID | Boundary | Crossing it |
|---|---|---|
| B1 | Internet to public and admin API | HTTP requests, cookies, API keys, operator access tokens (MCP) |
| B2 | Agent to controller | signed requests, signed plans, unsigned responses |
| B3 | Agent to targets | measurement traffic out, hostile responses in |
| B4 | Agent to its own host and local network | must not be crossed at all |
| B5 | Platform internals | server to PostgreSQL, ClickHouse, NATS |
| B6 | Server to external systems | source connectors, status pages, GeoIP downloads, webhooks |
| B7 | Build and release to nodes and servers | binaries, images, install script |
| B8 | Public output | everything the platform publishes about nodes and people |
| B9 | Server to the host updater | a JSON file with an update request, written by the unprivileged server and read by root on the Docker host |

## B2: agent and controller

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B2-1 | Agent impersonation: someone sends requests as an existing node | S | forged results under a trusted identity, plan disclosure, deregistration | Ed25519 request signatures over method, path and query, node ID, timestamp, nonce and body hash (`protocol.RequestSigningMessage` in `protocol/signing.go`), verified in `backend/internal/agentapi` against `node_identities.public_key`. The private key is generated on the node and never sent. The server stores no agent secret, so a database leak does not allow impersonation | theft of the key file from the operator's host (B2-9) |
| B2-2 | Replay of a captured request | S, T | repeated uploads or heartbeats | timestamp within 90 seconds of server time (`protocol.MaxClockSkew`), nonce remembered for the replay window, signature covers the body hash. Signature domains (`NP1-REQUEST`, `NP1-ENROLL`, `NP1-PLAN`) prevent using a signature for another purpose. The enrollment proof includes the controller host as audience. Uploads are idempotent by result ID | with `NETPULSE_SHARED_STATE=nats` the nonce cache is shared by all API processes. Without it, and when NATS does not answer in time, it is per process and a request can be replayed once per process within the window. Effect is limited by idempotency |
| B2-3 | Forged results from a valid node, poisoning of statistics | T | wrong states, false incidents, hidden outages | results are accepted only for tasks assigned to that node (`unknown_task`, `not_assigned`), with timestamps no older than 24 hours and no more than 2 minutes ahead. Trust score with reference agreement and latency floor (`../trust.md`). New nodes are `pending` and their data stays out of the rollups (`quality < 50`). Duplicate detection is per node (JetStream message ID `<node id>/<result id>`, worker memory by node and result), so a node cannot suppress results of another node by sending their IDs first. Aggregates use medians and quantiles. An incident needs independent ASNs, not nodes. `targets.max_nodes` bounds the weight of any group | where a country or network has one node, that node is the only voice. The API marks such aggregates as `insufficient`, but a reader may ignore it |
| B2-4 | Sybil node farm: one operator presents many nodes as independent | S, T | fabricated agreement, fake incidents, gamed rankings | enrollment limits per address, per /24 or /48 and in total. Validation period before data counts. Perspective groups by /24 and /48, Sybil indicators I1 to I5 with soft and hard flags (`../trust.md`). Independence is counted in ASNs | an attacker with presence in many networks, enrolling slowly, passes. Cost scales with the number of networks, which is the thing being measured |
| B2-5 | Enrollment spam | D | name sequence and table growth, operator workload, noise in coverage | proof of possession over the `NP1-ENROLL` message. Small body limit for the unauthenticated endpoint. Limits per address, per prefix and global, configurable (`NETPULSE_ENROLL_*`). Public enrollment is off unless `NETPULSE_PUBLIC_ENROLLMENT=true`. Pending nodes get reference tasks only (`backend/internal/scheduler/eligibility.go`) | a distributed sender can fill the global hourly budget and block honest enrollment for that hour. No job removes nodes that enrolled and never sent a heartbeat: `backend/internal/cleanup` expires history rows, not nodes |
| B2-6 | Plan tampering by a proxy or cache | T, E | injected or altered measurement jobs | plans are signed with a controller Ed25519 key over the exact plan bytes (`protocol.PlanSigningMessage`). The agent verifies before decoding, with keys pinned at enrollment. A plan names its node, its issue time and its expiry (at most 6 hours). The agent refuses a plan issued before the one it runs (`plan.ErrRollback` in `agent/internal/plan`) | the first pinning is trust on first use (B2-8). A captured plan stays valid until it expires, as long as the agent has not accepted a newer one |
| B2-7 | Forged controller answer: a proxy injects commands, a false `revoked` or a false `server_time` | T, D | nodes paused, stopped or told they are revoked. With `revoked` the agent stops permanently. A false time could stretch plans and budgets | every answer of the agent API is signed, errors and refusals included (`signResponses` in `backend/internal/agentapi/respsign.go`). The signature covers status code, method, path and query, node ID, the request's nonce, the controller time and the SHA-256 of the body (`protocol.ResponseSigningMessage`, domain `NP1-RESPONSE`), with every valid controller key (header `X-NP-Response-Signature`). The agent checks each answer against its pinned controller keys before it reads status or body (`agent/internal/client`). An answer that fails is a transport error: retried with backoff, its code never acted on, a `Retry-After` honored up to one hour. A replayed answer fails on the nonce, a moved one on node, path or status. `revoked` and `key_replaced` count only when signed. Before any key is pinned, the enrollment answer must be signed by a key it announces itself. The command vocabulary stays closed (`protocol.CommandType`), and `server_time` moves the agent's clock by at most the bound of B3-4. Tests: `TestForgedAnswersAreTransportErrors`, `TestForgedAnswersAreIgnored`, `TestResponsesAreSigned`, `TestErrorAnswersAreSigned` | an attacker on the path can still drop answers or the connection: the node retries and keeps measuring on its current plan until it expires. The first pinning is trust on first use (B2-8), and the answers inherit it. Agents from before 2026-12-04 do not check answers: B2-7 stays open for them until they update |
| B2-8 | Trust on first use at enrollment: a man in the middle hands out his own controller key | S, E | that attacker signs plans and answers for the node from then on | TLS. The agent accepts a controller key configured out of band instead of pinning the first one seen (`EnrollResponse.ControllerKeys` comment in `protocol/protocol.go`). The agent still enforces every local rule against any plan | default installs pin on first use. Later keys come only from the key list of `GET /agent/v1/controller-keys`, which must be signed for the node's ID by an already pinned key (`protocol.VerifyKeyList`), so the window is the first enrollment alone. The install script has no option to pass a controller key. Proposed: the install command generated by the website carries the key fingerprint |
| B2-9 | Stolen node key | S | impersonation of one node until noticed | key file readable by the service user only (`StateDirectory` with mode 0700, `security-concept.md`). Revocation: `node_identities.revoked_at` and the `revoked` error code on every request. Key rotation without a new node: `netpulse-agent rotate-key`, or automatically with `NETPULSE_KEY_ROTATE_AFTER`. The request is signed with the old key and carries a proof of possession by the new one (`protocol.RotateKeyProofMessage`, domain `NP1-ROTATE`). The controller swaps the keys in one transaction, refuses a key it has seen before (`key_reused`), allows one rotation per hour, and keeps the history in `node_key_rotations`, `node_events` and `audit_logs` (`node.key_rotated`). A replaced key is refused with `key_replaced`, not as revoked (`TestNodeKeyRotation`, `TestAutomaticKeyRotation`). The trust score counts ASN changes over 7 days in its network stability component (`backend/internal/trust/score.go`), so a key used from a second network in alternation lowers the node's trust | no hardware-bound keys. Detection depends on the thief behaving differently from the node |
| B2-10 | Denial of service on ingest | D | lost or late results, API unavailable | cheap checks first, database only for well-formed requests. Wire size limit and a 4 MiB limit after decompression, so a compression bomb costs at most the limit. At most 2,000 results per batch. Rate limit per node. Backpressure to agents (`ResultAck.BackoffMs`). `NP_RESULTS` has a size cap and refuses new messages when full, the API then answers `unavailable` and agents keep their buffer | a flood of unsigned requests still costs parsing and a key lookup each. Rate limiting by source address at the reverse proxy is the operator's job |
| B2-11 | Repudiation: a node operator denies having sent results | R | disputes about bad data | every accepted request was signed by the node key. `node_events` and `audit_logs` record state changes | request signatures are verified and discarded, not stored. Proof after the fact is limited to logs |
| B2-12 | The enrollment token stays on the host or shows in the process list | I | another local user, a backup or a support dump enrolls foreign nodes into an organization until the token expires or is used up | the install script takes the token from a file or standard input (`--token-file`, `NETPULSE_ENROLLMENT_TOKEN_FILE`), so it is not in the process list. It writes the token to `/var/lib/netpulse/enrollment-token` (0600, service user), not into `agent.conf`, and the agent deletes the file after the first enrollment. An update of an older install removes the token line from `agent.conf` once the node is enrolled. Tokens are stored as SHA-256 with use limit and expiry on the server | `--token TOKEN` still exists and is visible in `ps` while the script runs, the help says so. A token in the configuration of a manual install stays until the operator removes it; the agent logs a reminder |
| B2-13 | Abuse of the path of the built-in node: its token is used from outside, a second node enrolls with it, or a request on the internal listener claims another source address | S, E | a foreign node enrolled as a platform node, approved and trusted without review; a node placed at a chosen location | the token is stored as SHA-256 with the purpose `local_node` and accepted only on the internal listener (`NETPULSE_AGENT_INTERNAL_LISTEN`), which has no host port and sits on a compose network that only `server` and `agent` join. On the public listener it is refused like an unknown token. One active node per token, under an advisory lock (409 otherwise). On the internal listener `X-Forwarded-For` is ignored; the location comes from the host's public address only. The listener serves the agent routes alone. The proof audience is the public agent host, so the server keeps one audience. Tests: `TestBuiltInNode`, `TestBuiltInNodeServer` | anyone who can read `.env` or start a container on the `localnode` network can enroll the one node, as long as no other is active. Those already hold every secret of the installation. Traffic on that network is plain HTTP: signed, not encrypted |

## B3 and B4: the agent as a traffic source

These are the threats that decide whether the platform is acceptable at all. The design rule is
that the agent enforces its limits by itself, against a buggy and against a hostile controller.

### Using the node network for attacks

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B3-1 | The controller (compromised, or an administrator) points many nodes at one victim | D, E | distributed denial of service from residential addresses | fixed measurement modules with typed parameters and hard maxima in `protocol/params.go`, checked by the controller and again by the agent before every run (`measure.Module.Validate`): ping at most 20 packets of at most 1,400 bytes, at least 100 ms apart. HTTP only GET and HEAD, no body, no custom headers, at most 1 MiB read. Task interval at least 30 seconds, at most 500 tasks, plan validity at most 6 hours. One-off jobs use the same bounds as the controller (`protocol.MaxPlanJobs`, `MaxJobRepeat`, `MaxJobRetries`): at most 200 per plan, 5 runs each with at least the task interval between them, whatever `repeat_gap_sec` says, and 2 retries after a failure. Operator limits (`protocol.LocalLimits`) can never be raised by the controller. Traffic budgets count per hour, day and month of the system clock, which the controller cannot move (B3-4). Controller side: only approved targets, `targets.max_requests_per_min`, `targets.max_nodes`, plan simulation before activation | the protocol maxima still allow real volume. 500 ping tasks of 20 packets with 1,400 bytes every 30 seconds are about 3.7 Mbit/s per node if no local budget stops it. The agent's built-in default budgets per profile are therefore a security control, and an agent-side cap per destination address is needed. That cap is not in the contract yet (proposed) |
| B3-2 | Port scanning through the agents | E | the network scans third parties | closed port list per measurement type (`protocol.AllowedPorts`), enforced by `Guard.CheckPort` in `agent/internal/netguard/guard.go`. There is no parameter that sets a port range | Closed for ports (2026-12-04): the anchor flag no longer opens any port beyond the agent's own list `netguard.AnchorPorts`, which holds 443 for `throughput` and nothing else. The guard enforces this before and at connect time. Remaining: the controller still decides which hosts count as anchors. For throughput the host must in addition be in the signed list of the plan (`Plan.Throughput.Hosts`), and the operator can fix the far ends locally with `NETPULSE_THROUGHPUT_HOSTS` (B3-6) |
| B3-3 | Remote code execution through the controller | E | full compromise of operator hosts | no shell, no code download, no plugin system (ADR 0010). The command vocabulary is closed. Updates are signed with a separate key (B7-1) | the update channel is the one path that delivers code. It is treated separately |
| B3-4 | Traffic that never stops: the controller disappears or is taken over and nodes keep running an old plan, or someone moves the agent's clock back so that an old plan never expires | D | unattended traffic | a plan expires at most 6 hours after it was issued. After that the agent stops measuring. The agent corrects its clock by the controller's `server_time` only within a bound (10 minutes, `NETPULSE_MAX_CLOCK_OFFSET` up to 24 hours, set by the operator only), and judges the expiry of plans, job leases and controller keys by the later of the corrected and the system clock, so an offset that puts the time back keeps nothing alive. The remembered issue time for the rollback check is capped at the system clock plus 5 minutes (`plan.CapIssuedAt`). Emergency stop: `POST /api/admin/v1/scheduler/emergency-stop` delivers `emergency_stop` to every node with the next heartbeat. The operator can stop the agent at any time | up to one heartbeat interval until a stop arrives, and up to 6 hours if the controller is unreachable. Fixed 2026-12-04: before, the agent took any `server_time` as its clock, including the `Date` header of an error answer, so a party on the path could keep a captured plan running for ever and a hostile controller could open a fresh monthly budget by claiming the next month. A host whose system clock is wrong by more than the bound cannot talk to the controller until the clock is fixed (`../../agent/README.md`, "Time") |
| B3-5 | Reflection and amplification through DNS or NTP modules | D | third parties receive amplified traffic | the agent only sends to the task target and reads the answer itself. Source addresses are never spoofed, the agent has no means to do so. DNS queries are fixed by typed parameters | Closed for cache busting (2026-12-04): `DNSParams.RandomPrefix` defeats resolver caches and makes the resolver ask the zone's name servers every time. The agent runs it only for names in the zones its operator lists in `NETPULSE_DNS_REFERENCE_ZONES` (empty by default, so off), the controller only for names in its reference zones (`Options.ReferenceZones` of `backend/internal/registry/params`, which no code path sets, so off). An anchor as target no longer allows it. Remaining: a plain query for an uncached name still reaches its name servers once per TTL and resolver, bounded by the task interval |
| B3-6 | Throughput tests as a bandwidth weapon against third parties | D | large traffic volume toward a victim | design in `../architecture/throughput.md`. The module (`agent/internal/modules/throughput`) talks only to a target that is an anchor, whose host is in the signed list of the plan (`Plan.Throughput.Hosts`) and, if the operator set it, in `NETPULSE_THROUGHPUT_HOSTS`, on port 443, with a certificate valid for that name. Before any volume moves the far end must answer `GET /throughput/v1/hello` with the marker header `X-NP-Throughput: v1` and echo a fresh nonce; a server that is not a NetPulse endpoint gets one small request and the test ends with `blocked_by_policy`. Per test at most 200 MiB (default 25 MiB) and 15 seconds, 4 streams. The agent refuses the task with `local_limit` unless the operator set `NETPULSE_ALLOW_THROUGHPUT`, and every connection passes `netguard` | a hostile controller can list a host it runs itself and let the nodes that opted in send their daily throughput budget there. That costs those contributors their budget (B3-16) and reaches no third party. A third party that deliberately implements the handshake is not a victim |
| B3-14 | An opt-out that only the controller enforces: a hostile or buggy controller plans measurements of a network that asked not to be measured | D, R | traffic to someone who asked to be left alone, loss of trust in the opt-out | the controller keeps blocked targets out of the plan and every plan carries the blocklist, which the agent's guard enforces before every packet (`abuse-and-opt-out.md`). Domain suffixes go out as `.example.org` and block the name and everything below it. AS entries go out as the prefixes the controller knows for the AS (routing watchlist, RIS Live announcements, at most 512 per AS and 4096 per plan). Hostnames and suffixes also apply to the query name of DNS measurements, so no resolver is asked for a blocked name: the controller leaves such tasks out, the agent refuses them (`Guard.CheckName`) | the agent can only enforce what the plan names. A controller that drops entries from the plan blocklist is not detected by the agent. An AS without routing data, or with more prefixes than fit, is enforced by the controller only. A resolver may still query a blocked zone on its own account, for example for names that point into it through CNAME records. Accepted |
| B3-15 | The throughput endpoint as a free bandwidth service or open proxy | D, E | the platform's uplink is burned by strangers, or the endpoint forwards traffic | the endpoint (`backend/internal/throughput`) has three fixed routes. It never fetches or forwards anything, takes no URL and no host from a request, and answers only to a token minted by the controller for one enrolled node and valid as long as the plan (at most 6 hours). The token is an HMAC over node ID and expiry with `NETPULSE_THROUGHPUT_TOKEN_KEY` or a key derived from `NETPULSE_SECRET_KEY`. The role is off unless named in `NETPULSE_ROLES` | a node owner can use the token of their node for their own speed tests until the plan expires, bounded by the per-node day volume (1 GiB by default) |
| B3-16 | Throughput tests eat the contributor's data plan or slow the household | D | cost and annoyance for the people the platform depends on, loss of trust | off by default (`NETPULSE_ALLOW_THROUGHPUT`). The agent keeps a daily byte budget (default 100 MiB, hard maximum 20 GiB), a per-test cap, at most 24 tests a day, 15 minutes between starts, one test at a time and a backoff after failures of up to 12 hours (`limits.ThroughputGate`). Counters live in `state.json`, so a restart does not reset them, and the day runs on the system clock. The node never tests on a link it detects as mobile or tethered, when the plan says `MOB`, or where it cannot tell unless the operator set `NETPULSE_METERED=0`. The scheduler adds an interval floor of 6 hours and one throughput assignment per node | a phone hotspot over Wi-Fi looks like any Wi-Fi to the agent. The README asks operators on such links not to enable throughput. Metered detection exists on Linux only |
| B3-17 | Denial of service against the throughput endpoint | D | the endpoint, or the API on the same process, becomes unavailable | at most 200 MiB and 20 seconds per request, 16 transfers per process (`NETPULSE_THROUGHPUT_MAX_STREAMS`), 4 transfers and 30 requests a minute per source address, 4 transfers per token. Unauthenticated requests are refused before any body is read. Refusals carry `Retry-After`, agents back off | the limits are per process. A flood of TLS handshakes is the reverse proxy's problem. The role can run on its own host to keep it away from the API |
| B3-18 | A throughput token leaks or is replayed | S | someone else spends a node's endpoint volume | the token is in the signed plan only, sent only over verified TLS to the listed hosts, bound to one node ID, expires with the plan. The per-node day volume caps what a leaked token can cost | no revocation list. Changing `NETPULSE_THROUGHPUT_TOKEN_KEY` invalidates every token at once; nodes get new ones with their next plan |
| B3-19 | The throughput endpoint or its results reveal contributors | I | addresses of nodes in endpoint logs, connection speed of identifiable households in public data | the endpoint never logs or stores source addresses; they live in memory for the rate limit only, IPv6 as the /64. The log names the node ID of a node over its day volume and nothing else. Results are public only as aggregates by country, ASN, type and time under the rules of `../api/privacy-aggregation.md`, judged on the throughput tests of the group alone. Throughput endpoints never appear in public target lists | the per-node results are visible to administrators, like every measurement |
| B3-20 | A node reports throughput it never achieved | T | inflated or deflated speeds by country or network | medians over many nodes, the quality score and trust levels of the ingest pipeline, the privacy minimums that require several nodes and networks per value | the endpoint counts the bytes it served per node and day but does not compare them with the reported results. Proposed: a cross-check of reported bytes against the endpoint's counters |

### Reaching private networks and cloud metadata (SSRF through the agent)

The address policy is `agent/internal/netguard/policy.go`. It refuses a destination unless it is
a public unicast address. As implemented, it blocks:

| Class | Ranges |
|---|---|
| "This network" and unspecified | `0.0.0.0/8`, `::` |
| Loopback | `127.0.0.0/8`, `::1` |
| Private (RFC 1918) | `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16` |
| Carrier-grade NAT | `100.64.0.0/10` |
| Link-local | `169.254.0.0/16`, `fe80::/10`, any address with a zone |
| Cloud metadata | `169.254.169.254`, `fd00:ec2::254`, `168.63.129.16`, `100.100.100.200`, `192.0.0.192` |
| Unique local IPv6 | `fc00::/7` |
| Multicast and broadcast | `224.0.0.0/4`, `ff00::/8`, `255.255.255.255` |
| Reserved and protocol assignments | `192.0.0.0/24`, `192.88.99.0/24`, `240.0.0.0/4`, `2001::/23`, `2001:20::/28`, and all IPv6 space outside `2000::/3` |
| Documentation and benchmarking | `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24`, `2001:db8::/32`, `3fff::/20`, `198.18.0.0/15` |
| Addresses that embed an IPv4 address | IPv4-mapped (`::ffff:0:0/96`) is unwrapped and judged as IPv4. NAT64 (`64:ff9b::/96`, `64:ff9b:1::/48`) and 6to4 (`2002::/16`) are unwrapped, the embedded address is checked, and the address is refused even if the embedded one is public. Teredo (`2001::/32`) and IPv4-compatible addresses are refused as a whole |

Hostnames refused regardless of what they resolve to (`Guard.CheckHost`): the empty name,
`localhost`, names ending in `.localhost`, `.local`, `.internal`, `.lan`, `.home.arpa`, and any
name without a dot.

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B4-1 | A plan names a private address or a metadata endpoint | I, E | the agent reads from the operator's network or cloud account | `netguard.CheckAddr` as listed above, applied by every module through `measure.Env.Guard`. Only approved registry targets enter plans in the first place | none known for literal addresses |
| B4-2 | DNS rebinding: a public name resolves to a private address, or changes between check and connect | I, E | same | `Guard.Resolve` returns only addresses that pass, and modules connect to the address, not the name. `Guard.Dialer` sets a `Control` hook that checks the real destination address of every socket at connect time, after any resolution. A name whose addresses are all refused is an error (`blocked_by_policy`), not a fallback | the hook covers sockets opened through `net.Dialer`. Raw ICMP sockets are not dialed. Modules that use them must call `Guard.CheckAddr` on the resolved address themselves. That is a rule for module authors and must be covered by tests |
| B4-3 | Redirect to a private address | I, E | same | every redirect target passes the policy again because every connection goes through the guard's dialer. Redirects stay on the target host by default (`HTTPParams.SameHostRedirectsOnly`). At most 5 redirects | none known, provided the HTTP module dials only through the guard |
| B4-4 | Smuggling an IPv4 destination inside an IPv6 address | I, E | same | unwrapping as listed in the table above | none known |
| B4-5 | The operator's own exemption opens too much | I | measurements into a private network reach the controller | `Options.AllowPrivate` can only be set in the local agent configuration, never by the controller. The plan blocklist wins over exemptions | Reduced (2026-12-04): cloud metadata addresses (including 169.254.169.0/24, 169.254.170.0/24, fd00:ec2::/64 and their mapped, NAT64 and 6to4 forms) and the unspecified address can never be exempted. Loopback needs its own switch `NETPULSE_ALLOW_LOOPBACK`. Exemptions are reported in `LocalLimits.PolicyOverrides`. Remaining: any other private range the operator lists is reachable for plans |
| B4-6 | The agent as a way into the host | E | host compromise | no listening port. No shell. Static binary, no external tools. Unprivileged user with at most `CAP_NET_RAW`. systemd sandboxing and container hardening (`security-concept.md`) | a memory safety bug in a dependency. Go limits that class, it does not remove it |

### Hostile targets

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B3-7 | Oversized responses | D | memory and traffic exhaustion on the node | HTTP reads at most `MaxBodyBytes` (default 64 KiB, hard maximum 1 MiB) and reports `response_too_large` or `body_truncated`. The body is never stored or uploaded. Response headers are limited to 64 KiB and transparent decompression is off (`agent/internal/modules/http`). DNS answers are cut to 16 normalized records. Result error text is limited to 200 characters without payload data (`measure.Fail`) | none known |
| B3-8 | Slow responses that hold connections open | D | exhausted concurrency on the node | every run has a total deadline (`Task.TimeoutMs`, at most 60 seconds) carried by the context. Concurrency is bounded by local and plan limits | a target that answers just inside the deadline costs one slot per task for that time. Bounded by the task count |
| B3-9 | Redirect loops and redirects to third parties | D, E | traffic to hosts that were never approved | at most 5 redirects (default 3), `too_many_redirects`. Same host only by default. Every redirect target passes the guard again, including the plan blocklist: since 2026-12-04 that blocklist also carries domain suffixes (`.example.org`) and the known prefixes of opted-out AS numbers, so a redirect into an opted-out network is refused by the agent (B3-14) | plans that switch `SameHostRedirectsOnly` off send requests to whatever the target names. The address policy and the blocklist still apply. The controller does not restrict who may switch it off (`backend/internal/registry/params` checks only the protocol limits). Proposed: allow it for own infrastructure only |
| B3-10 | Hostile TLS certificates | T, I | parser crashes, misleading results, script injection through certificate fields | parsing by the Go standard library. The agent reports facts (`chain_valid`, `hostname_valid`, dates, fingerprint) and never trusts the certificate for anything but the measurement. Issuer and subject are strings from an untrusted source and are treated as such on display (B1-7) | certificate strings reach the operations center. See B1-7 |
| B3-11 | DNS answers built to break parsers | D | agent crash | parsing by `github.com/miekg/dns`. Modules must not panic (`measure.Module.Run` contract). The executor recovers a panic of a run (`agent/internal/executor`), and the DNS, NTP, QUIC and traceroute modules recover in their own parsers. Answers are normalized before upload. Fuzz tests of the DNS stream exchange, NTP replies, ICMP and traceroute packets, HTTP responses and every module's params (`../testing.md`) | `github.com/miekg/dns` itself is reached only through the module |
| B3-12 | The target learns the addresses of nodes | I | a target operator can list nodes that measure it | inherent: a measurement is a packet from the node. Bounded by review of targets, by `targets.max_nodes`, and by regional assignment | a submitted target that is approved sees the addresses of the nodes assigned to it. Reviewers must treat "who runs this host" as part of the approval |
| B3-13 | The target answers nodes differently to look healthy | T | wrong picture | the agent identifies itself honestly (User-Agent with a link, `abuse-and-opt-out.md`). That is a deliberate choice of etiquette over stealth | a target can recognize and favour measurement traffic. Accepted |

## B1: public API, sessions and the web applications

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B1-1 | Account takeover | S | control of nodes and channels, for administrators of the platform | argon2id password hashes. Lockout counters (`users.failed_logins`, `locked_until`). TOTP with recovery codes. Passkeys bound to the site (phishing resistant), challenges single use, signature counters checked (`api/authentication.md`). A second factor is mandatory for `administrator` and `super_administrator` in the admin scope (`auth.Role.RequiresMFA`). Session tokens are stored as SHA-256 only. Reset and verification tokens are single use, hashed and expire. Rate limits on all `/auth` routes | contributors can run without a second factor. Whoever controls a contributor's mailbox can reset the password |
| B1-2 | Privilege escalation in the admin API | E | a lower role performs actions of a higher one | every route checks a permission derived from the role on the server. Admin sessions are a separate scope (`sessions.scope = 'admin'`). Administrators manage only users below their own role. Role changes and emergency stop reset need `super_administrator` (`backend/internal/auth/rbac.go`). Controller key rotation has no API route: it is the server command `netpulse-server controller-key`, which needs access to the server. Every mutation writes `audit_logs` | a super administrator is not subject to a second approval. One compromised top account is total |
| B1-3 | Access to another user's nodes or channels | E, I | data of other contributors | ownership is part of the SQL statement (`WHERE owner_user_id = $session_user`), not a check after loading. Patch bodies are typed and list the changeable fields (`ContributorNodePatch`) | none known beyond implementation bugs. Needs tests per route |
| B1-4 | Cross-site request forgery | T | actions with the victim's session | the session cookies `np_session` and `np_admin_session` are `HttpOnly`, `Secure`, `SameSite=Lax`. Every mutating request must carry `X-NP-CSRF: 1` and an `Origin` that matches a configured site URL. GET routes never change state | a script injection on the same site defeats all of it (B1-7) |
| B1-5 | SQL injection through Explore | T, I | reading or changing data in ClickHouse | `GET /api/v1/measurements` takes `group_by`, `metric` and filters. Names are looked up in a fixed map of allowed columns and expressions and are never copied into SQL. Values are bound parameters. No endpoint accepts SQL | none known if the rule is kept. All roles share one ClickHouse account (`NETPULSE_CLICKHOUSE_URL`). Proposed: a read only account for the public API, so that a mistake cannot write |
| B1-6 | Expensive public queries | D | ClickHouse overloaded, platform blind | caps from `../api/contract.md`: 500 points per series, 20 series, 10 seconds, 1 GB per query. Every query carries the time and memory caps as ClickHouse settings (`chq.PublicLimits` in `backend/internal/chq`). The server chooses the resolution. Only fixed ranges. Rate limits per address and per key. `Cache-Control` and `ETag` on public GET responses | many distinct cheap queries from many addresses. Mitigated by caching at the edge, not solved |
| B1-7 | Stored cross-site scripting through strings the platform did not write | E | session theft in the operations center, the most privileged place | see the list of sources below. React escapes text by default. Untrusted strings are never rendered as HTML. Length limits and removal of control characters when the string enters the system. Both applications send a Content-Security-Policy with a nonce per request (`apps/web/src/proxy.ts`, `apps/admin/src/proxy.ts`, policy built in `packages/api-client/src/security.ts`): scripts only from the own origin with the nonce, no plugins, forms and base URI on the own origin | `style-src-attr 'unsafe-inline'` is allowed. No automated test feeds hostile strings through every view |
| B1-8 | Injection into exports and feeds | T | formulas executed in a spreadsheet, broken feeds, mass mentions in chat channels | CSV exports (`/nodes/export.csv`, Explore with `Accept: text/csv`) prefix cells that start with `=`, `+`, `-`, `@`, tab or carriage return with `'` (`csvText` in `backend/internal/adminapi/nodes.go`, `csvSafe` in `backend/internal/publicapi/explore.go`). The feeds are written with `encoding/xml`. Notification templates escape per channel format, and Discord messages go out with empty `allowed_mentions` (`backend/internal/notify/send.go`) | tests exist for the Explore CSV (`publicapi/api_test.go`) and for the Discord and Slack escaping (`notify/channels_test.go`), not for every format |
| B1-9 | Log injection | T, R | forged log lines, misleading operators | `log/slog` with the JSON handler: values are JSON strings, line breaks and control characters are escaped. Agent supplied text is length limited before logging | a log viewer that renders values as HTML would reintroduce B1-7 |
| B1-10 | Scraping and enumeration | I | bulk collection of whatever is public | rate limits. Aggregation (B8). Identical answers for unknown and private handles | public data is public |
| B1-11 | Operator access token (MCP) stolen or misused, or the AI service it feeds learns private data | I, E | an attacker or the AI provider reads the operations center | a token of scope `read` (default) only reads: it holds the `*.read` permissions of its owner and is accepted only by `POST /api/admin/v1/mcp`, every other admin route ignores it. Mandatory expiry (at most 90 days), revocation, SHA-256 storage, shown once, rate limit per token, `Origin` check against DNS rebinding, refusal when the owner is disabled or lacks a required second factor. Creating and revoking are audited. Answers are picked field by field and pass a last mask for addresses, emails, URLs and `host:port`, so node addresses, host names, exact locations, node names and owners and personal data do not reach the AI service (`../api/mcp.md`) | reads through a token are not audited, only `last_used_at` is kept. The token holder sees everything the owner may read, incident texts and target names included. A host name without a port inside free text is not masked |
| B1-12 | Operator access token of scope `write` stolen, or the assistant that holds it acts wrongly (a prompt injection in data it reads, a misunderstood request) | T, E | changes to the platform in the name of the owner without the owner deciding each one | the scope is chosen explicitly at creation (default `read`, a visible warning for `write`) and needs a role with the permissions and an account with a second factor; the token stops working when the second factor goes. It holds only `discovery.sync`, `nodes.write`, `settings.write` and `targets.review`, and only where the role holds them, and it reaches only five fixed tools (source on or off, source sync, target review, approval of pending nodes, one editable setting). Each tool calls the admin route of the matching button in process, so permission check, validation and audit are those of the Operations Center. Nothing that deletes, grants access, revokes or quarantines nodes, touches the blocklist, releases, updates, retention or the emergency stop is reachable. Every change is audited with the owner and the token (label and `via_mcp_access`), at most 30 changing calls per minute per token, short mandatory expiry, revocation at once. Answers pass the same masking as reads | a stolen write token can approve every pending node and target and switch the scheduler or public enrollment off until it is revoked or expires; the audit log shows what to undo, and undoing is done by hand in the Operations Center (a wrongly approved node is revoked or quarantined there) |

Sources of untrusted strings (B1-7):

| Source | Fields |
|---|---|
| Node operators | `nodes.display_name`, tags set by the owner |
| Agents | version, OS family and version, `time_source`, `last_error`, `capabilities.missing` reasons, `error_detail` |
| Targets, through measurements | TLS issuer and subject, DNS answers, NSID, ALPN, HTTP version strings, traceroute hop data |
| External sources | AS names, organization names, IXP and facility names, status page titles and texts, BGP communities |
| Users | profile display name, bio, website, incident notes, report texts, saved view names, channel names |

## B5: platform internals

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B5-1 | NATS reachable from outside | S, T | anyone who can publish to `np.results.*` injects results without a signature. Anyone who can read sees results | NATS is inside the trust boundary and must not be published. In the Compose deployment it has no host port. Credentials and TLS when it crosses hosts (`../operations/deployment.md`) | a NATS server without an authorization block accepts every client, and its monitoring port is unauthenticated. Safety rests on network isolation unless the operator configures authentication |
| B5-2 | ClickHouse or PostgreSQL reachable from outside | I, T | full data disclosure and tampering | no published ports, credentials, separate accounts per purpose (proposed: read only account for the public API) | same dependence on network isolation |
| B5-3 | Secrets leak | I, E | see A4 and A6 | configuration only through `NETPULSE_*` variables. `.gitignore` excludes `.env`, `*.pem`, `*.key`. Bearer secrets are stored as SHA-256 (sessions, API keys, enrollment tokens, claim codes). Reversible secrets are sealed with AES-256-GCM under a key derived from `NETPULSE_SECRET_KEY` with HKDF, one derivation per purpose. `/metrics` answers only to loopback, trusted proxy networks or a bearer token. The secret key is not part of a backup | one root key for everything. It rotates with a key ring and `netpulse-server rekey` (`../operations/secret-key-rotation.md`), but values known to an attacker stay known: after a leak TOTP secrets and channel credentials must be replaced, not only re-sealed. Anyone with access to the container runtime can read the environment |
| B5-4 | Controller key compromise | E | the attacker can sign plans | the private key is sealed at rest. What a signed plan can do is bounded by the agent (B3). Rotation with overlapping keys (`controller_keys.active`, `not_after`, `GET /agent/v1/controller-keys`) | a planned rotation works without operator action: `netpulse-server controller-key create`, agents verify the new key with the old one (see B2-8). Retiring and deactivating reach the agents: the signed key list names retired keys with their end of validity, agents take an earlier end for a pinned key (never a later one) and drop expired keys while another pinned key stays valid. Before 2026-12-04 a pinned key stayed valid on agents for ever, whatever the server did, and after eight rotations no new key could be pinned. A key missing from the list is deliberately not dropped. After a real compromise, a rotation announced over the same channel proves nothing: the attacker could announce a key too, or sign a list that ends the honest keys on the nodes it reaches. Clean recovery needs a pin delivered out of band (new agent release or re-enrollment, or `NETPULSE_CONTROLLER_KEY`, which the agent never changes from the network). See the runbook in `security-concept.md` |
| B5-5 | Tampering with the audit log | R | actions cannot be attributed | append only by convention, written in the same transaction as the action. Minimum retention enforced by the API | anyone with database access can edit it. Shipping audit entries to an external log store is the operator's choice |

## B6: outbound requests from the server

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B6-1 | Webhook SSRF: a user enters a notification URL that points into the platform's network | I, E | requests to PostgreSQL, ClickHouse, NATS monitoring, cloud metadata, with the server's network position | the notification sender uses its own address guard, `backend/internal/notify/safedial`. It refuses private, loopback, link-local, CGNAT, multicast, documentation and the other special-purpose blocks, and every IPv6 address outside `2000::/3`. The check runs on the socket at connect time, so a DNS answer that changes after validation is refused. HTTPS only, no credentials in the URL. Webhooks follow no redirects. Short timeouts. The response body is not returned to the user. A channel must be verified before use (`notification_channels.verified_at`) | `safedial` is a second copy of the policy next to `agent/internal/netguard` (the backend module cannot import the agent's), and the two can drift. Unlike `netguard`, `safedial` has no explicit list of cloud metadata addresses, so `168.63.129.16` (Azure) is not refused |
| B6-2 | Hostile or broken external sources | T, D | wrong registry data, parser crashes, oversized downloads | connectors propose, reviewers approve (`targets.status = 'pending_review'`). Size and time limits on every fetch. Source health is tracked (`external_sources.health`). Strings from sources are untrusted (B1-7) | a source that slowly feeds wrong but plausible data. Review is the only defence |
| B6-3 | Server-side fetches of administrator-supplied URLs (status pages, source URLs, target validation) | I | SSRF by a compromised operator account | the discovery connectors, which include the status page fetches, go through the same guard as B6-1, with at most 3 redirects, each checked again (`backend/internal/discovery/fetch.go`). Target validation only resolves names and fetches nothing (`backend/internal/registry`) | same as B6-1. GeoIP downloads and the routing feeds use plain HTTP clients without the guard. Their URLs are fixed in code or set by the server's configuration, not in the operations center |
| B6-4 | Wrong public address of the host for the built-in node | T | the built-in node is placed in another country or network | the answer from RIPEstat (`whats-my-ip`) is used only when it is a public address, cached for six hours, retried with backoff, never logged. `NETPULSE_AGENT_INTERNAL_PUBLIC_IP` replaces the lookup, `NETPULSE_RIPESTAT_MODE=off` disables it | a forged answer needs control over the TLS connection to RIPEstat. On a host with several uplinks the answer can be correct and still not the address measurements leave from |

## B7: build, release and update

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B7-1 | Update channel compromise: the controller or a mirror serves a malicious agent | E | code execution on every node that updates | every agent build is signed per platform with the Ed25519 release key over a manifest of version, platform, SHA-256 and size (`protocol.ReleaseManifest`, domain `NP1-RELEASE`). The release key is separate from the controller keys. Its public keys are built into the agent at release time (`-ldflags`), more can be added in the root-owned `agent.conf` (`NETPULSE_RELEASE_KEY`). The agent checks signature and manifest before the download and the file after it. The controller checks the same before it offers a release (`backend/internal/releases`) and the admin API on input. The new binary is kept in the state directory. The installed binary, owned by root and read-only for the service, checks it again before every start, so a process with the rights of the service user cannot make a modified file persistent. Staged rollouts that pause themselves when too many updates fail (`agent_rollouts.percent`, `max_failure_pct`). A release can be withdrawn. Automatic update is off in the agent default; the install script switches it on for new installs unless `--no-auto-update` is given | compromise of the release key. The private key is a GitHub Actions secret (`NETPULSE_RELEASE_SIGNING_KEY`), not an offline key: whoever can run a workflow with access to it can sign, for example a repository administrator, a stolen maintainer account or a compromised action in the release job. This was chosen so that releases are built and signed without a manual step. It is bounded by an environment `release` with required reviewers and tag protection (`../operations/deployment.md`), which the project has to configure. Rotation is described in `security-concept.md` |
| B7-2 | Downgrade to a vulnerable release | E | known bugs return | the controller offers only versions newer than the one a node runs. The agent refuses a release that is not newer than its own version unless `NETPULSE_ALLOW_DOWNGRADE=1`, and the installed binary drops a staged release that is not newer than itself. Withdrawn releases are not offered. A version that was rolled back on a node is not installed there again automatically | a signed release has no expiry. An operator who sets `NETPULSE_ALLOW_DOWNGRADE=1` accepts every older release the key ever signed |
| B7-3 | The agent fetches URLs named by the controller | I, D | a hostile controller makes all agents download from a victim, or probes addresses | the URL is not signed, it is checked: HTTPS only, the host must be on the agent's list (`NETPULSE_UPDATE_HOSTS`, by default the controller host and the hosts built into the release), no proxy, at most 3 redirects, each checked the same way. Every address other than the controller's is dialed through `netguard`. The download stops at the signed size, at most 256 MiB, and after 10 minutes. The release is fetched once per offered version; after a failure the agent waits an hour before it tries again | within the host list a hostile controller can still make each agent download up to 256 MiB once per version it offers |
| B7-4 | Dependency or base image tampering | E | malicious code in server or agent | few dependencies, standard library first. `go.sum` and the pnpm lockfile pin versions and hashes. The release workflow (`.github/workflows/release.yml`) writes an SPDX bill of materials for the agent binaries and one per image with build provenance, and signs the checksum file and the images keyless with Sigstore `cosign`. Agent builds use `CGO_ENABLED=0`, `-trimpath` and `-buildvcs=false`, and CI checks that two builds have the same SHA-256. Base images and actions are pinned by digest and commit. `govulncheck` and `pnpm audit` run on every change and weekly (`.github/workflows/supply-chain.yml`), Dependabot proposes updates (`security-concept.md`, Build and supply chain) | a pinned digest or commit is only as good as the review of the update that changes it. Container images are not checked for reproducibility. `pnpm audit` and `govulncheck` know only published advisories |
| B7-5 | Tampered install script | E | code execution as root on new nodes | the script is generated by the server from configuration and is short enough to read. The documented install path shows the script first (`../community/contributing-a-node.md`). The script checks the SHA-256 of the download and, with OpenSSL 3, the Ed25519 signature against the release keys it names, before it runs the binary. With `--release-key KEY` it checks against a key the operator got elsewhere and refuses anything else. Docker images can be pinned by digest | whoever controls the web server controls the script, and the keys it names come from the same place. They catch a binary swapped at the download location, not a hostile server. Only `--release-key` with a key from an independent source does. Without OpenSSL 3 the script falls back to the SHA-256 unless `--require-signature` is given |

## B9: server to host updater

The host updater runs as root on the Docker host and updates the stack when the operations
center asks for it (`security-concept.md`, "Server updates from the operations center"). The
server and the updater share one directory. The server writes `request/request.json`; the
updater writes `state/`, which the server sees read-only. This is the only place where a
process inside the platform can cause root on the host to act. It is safe as long as the
request can only choose among releases that the host would install anyway.

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| B9-1 | A compromised server process, or a stolen super administrator session, writes a hostile request | E, T | root on the host runs what the request names | of the request only an ID (UUID pattern) and a version (`X.Y.Z`, digits) are used. The version must be a published release, not a draft or pre-release, not older than the installed one, with a `release-manifest.json` that verifies with the release key in `.env`, and the git tag must point at the commit the key signed. Images, repository, backup, compose files and keys come from `.env` and the checkout, never from the request. No value is passed to a shell unquoted. The API needs `system.update` (super administrators, who have a second factor) and audits the request | the attacker can choose any signed release that is not older, and trigger an update or repair at will: restarts and backups cost availability. Pre-update backups are capped at 3 |
| B9-2 | File tricks in the shared directory: a symbolic link, a hard link or a directory as `request.json`, a huge file | E, I | root reads or deletes a file it should not touch | the request directory belongs to the server user, the parent and `state/` to root. The updater renames the request into the root-only `work/` before it looks at it, then refuses a link, anything that is not a regular file, a link count other than 1 and more than 4 KiB. The content never leaves the host | relies on the kernel's `protected_hardlinks`, the default on current distributions, so that the server user cannot hard-link a file it does not own |
| B9-3 | Forged state shown in the operations center | S, T | an operator is told an update succeeded, or is shown hostile release notes | `state/` is read-only in the container and belongs to root. The server also treats it as foreign input: size limits, symbolic links ignored, versions, IDs, states, reasons and backup names checked against patterns, the release URL must be `https://github.com/`, notes and log lines cut and shown as plain text | none known beyond B1-7 |
| B9-4 | A release that passes the checks but is not what the key signed | E | malicious images on the host | the signature binds version and commit, and the tag must point at that commit | the images are pulled by tag from the registry. Their digests are not part of the signed manifest, and the keyless Sigstore signatures of the images are not checked by the updater. A compromised registry account can publish other images under a signed version |
| B9-5 | The release check is run by attacker-controlled code | E | the check is skipped | the check runs in the installed server image, which root already runs, in a throwaway container: read-only, no capabilities, uid 65532, no data volume, no databases, no Docker socket. Only its exit code and three `key=value` lines that are checked again are used | a compromised image of the installed version was already game over |
| B9-6 | An update leaves the platform broken | D | outage | backup first, a failed backup stops the update. Without a schema change the old images run again. With a schema change the status names the backup and the manual steps; an old server is never started against a newer schema | a release whose migrations fail half way needs the backup. Restoring it is manual (`../operations/backup-restore.md`) |
| B9-7 | Secrets in the status | I | passwords or keys reach everyone with `system.read` | the status carries log lines only for a failed update, at most 60, with passwords, tokens, keys and credentials in URLs removed by pattern | a secret in an unexpected format can pass the patterns. Host paths and service names are visible to analysts |

## B8: what the platform publishes

### Node addresses and locations

Rule: public responses never contain node addresses, hostnames, exact coordinates, owners or
internal names. Community nodes appear only in grid cells of at least 1 degree, and a cell is
published with its real position only if that does not single out a node
(`../api/privacy-aggregation.md`).

Aggregation is not anonymity. The honest list of what remains:

| ID | Threat | Impact | Mitigations | Residual risk |
|---|---|---|---|---|
| B8-1 | Small groups: a cell, a country or a network with one or two nodes | "one node in this cell, in this network" narrows a residential operator to a few households | one rule for every public breakdown by country, region, continent, network, network type and their combinations (`backend/internal/privacy`): a group is described only with at least `NETPULSE_PRIVACY_MIN_GROUP` (default 3) community nodes of as many distinct operators. Smaller groups are left out or marked `suppressed`, `meta.privacy` counts them. Measured values also need that many nodes. Cells merge under the same rule. Applied to globe, probes, countries, networks, Explore (JSON and CSV), time series, latency matrix, targets, coverage gaps, replay, stream, the community coverage map, needs and feed, and the demo transport. `TestPublicAPI/SmallGroups` walks every public route with small groups of the fixture. `public_visibility = 'hidden'` removes a node from public counts | operators are accounts, organizations or /24 and /48 prefixes: one household with two accounts counts twice. Platform totals and incidents are not gated by this rule (incidents have their own thresholds). Public profiles publish what their owners choose (C-5). Owned by `../api/privacy-aggregation.md` |
| B8-2 | Differencing: subtracting two answers that differ by one node | the difference is that node's contribution: its latency, its failures, its join time | cached responses (5 to 300 seconds). Every node is in at most one cell. Replay judges the past by the snapshot of its time: `coverage_snapshots` holds community counts and operator tokens per row and cell (ClickHouse 0011), keyed per snapshot so tokens cannot be linked across snapshots. Rows from before 0011 publish no cells and no counts per country | a group that crosses the minimum is published from then on, and two answers around that moment differ by a whole group. Long time series of a group that passes still carry the contribution of each of its nodes, mixed with at least `k - 1` others |
| B8-3 | Timing: live signals reveal when a node is active | a cell that goes from 1 to 0 when a home connection drops is a record of that household's connectivity. `cell_activity` events show when a node uploads | activity events only for cells above the minimum count, delayed and batched | for single-node regions the only safe answer is not to publish the cell. Coverage maps then look emptier than the network is. That is the correct trade |
| B8-4 | Targets learn node addresses (B3-12) | a target operator maps part of the network | target review | inherent |
| B8-5 | Correlating `public_id` | linking an operator's public statements to a node | `public_id` is shown to the owner only and is not derivable from other identifiers | an owner who posts it publishes it |
| B8-6 | Traceroute hops describe the operator's own network | the private address of the home router, the provider's CGNAT range and link-local addresses map the operator's LAN and access network | the agent reports only global hop addresses and addresses inside the operator's own exemptions. Others leave the node as their class (`TracerouteHop.masked`, for example `private`), with replies and round trip times. The path hash is computed over the class, so it does not carry the address either (`agent/internal/modules/traceroute`, `maskHops`) | public addresses of the provider's first routers stay visible and narrow a node to an access network. Inherent to traceroute; the operator can turn traceroute off (`ALLOWED_TYPES`) |

### Rankings, awards and public profiles

The community system adds incentives to cheat and new personal data. Contract:
`../api/contract-community.md`.

| ID | Threat | STRIDE | Impact | Mitigations in this design | Residual risk |
|---|---|---|---|---|---|
| C-1 | Gaming the score with a node farm | T | undeserved rank, pressure to run pointless nodes | perspective deduplication: nodes with the same ASN and city, or in the same /24, count as one perspective (`node_contributions.perspective_key`, `is_representative`). Minimum node age (`community.min_node_age_days`, 7) and account age (14) before anything counts. Trust acts as a multiplier, and pending or quarantined nodes do not count. The score has no volume input, so more requests earn nothing (ADR 0014). Administrator flags for many nodes in one /24, synchronized enrollment and score jumps (`AdminContributor.flags`). Moderation action `exclude_from_leaderboard` | rented servers in many networks and countries are cheap and are real, distinct vantage points. They earn coverage points. Whether data center nodes earn less rarity than residential ones is decided in `../community/contribution-score.md` |
| C-2 | Fake locations to claim rare places or "first node in country" awards | T | false awards, wrong coverage map | the country used for scoring comes from the platform's location estimate, and an operator correction is limited to city level and is flagged (`location_override`). The latency floor of the trust engine contradicts locations that are physically impossible. The network type comes from the ASN, not from the operator | a tunnel or relay in the claimed country is a real vantage point there, though not a residential one |
| C-3 | Handle impersonation and squatting | S | users misled about who a contributor is, names held hostage | `reserved_handles` (brand, roles, routes). Handles are ASCII only (`^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$`), so no look-alike characters from other scripts. Case-insensitive uniqueness. Change interval of 30 days. A released handle is free again only after 90 days. Moderation action `reset_handle`. `backend/internal/namecheck` folds look-alikes (Latin diacritics, Cyrillic and Greek twins, fullwidth forms, leet digits and symbols, spaced letters) and refuses the brand, role words and refused words in handles, the profile `display_name` and the account `display_name` at self-service sign-up; the last two also check the rows of `reserved_handles` (field error code `reserved_name`) | look-alikes that are not in the folding table (`rn` and `m`, other scripts). `display_name` is free text and "shown instead of the handle": it must always be shown together with the handle. Names set by administrators are not checked |
| C-4 | Enumeration of private profiles | I | learning that a person takes part | `GET /community/contributors/{handle}` answers 404 for private, hidden and unknown handles with identical body and timing. Rankings list only those who opted in and state how many did not | `PUT /me/contributor/profile` answers `409 conflict` for a taken handle, private ones included. A signed-in user can therefore test whether a handle exists. Profile and pledge writes share a limit of 20 per minute and account (`community.Options.ProfileWritesPerMinute`), which slows such tests down but does not prevent them. `member_number` is sequential and reveals join order |
| C-5 | Deanonymization of a residential operator by combining public details | I | a handle gets linked to a provider, a region and a time, and through reuse of the handle elsewhere to a person | every switch defaults to private. Countries, networks and "contributing since" are separate switches. Nothing finer than a country is ever public. "Since" is a month, not a day. The context of an award is shown only as far as the switches allow. The dashboard names the countries and networks in which the user is the only operator of community nodes (`exposure`), and the profile page asks for confirmation with `useConfirm`, naming them, before it newly lists them. Unnamed feed events about a country below the minimum group are not shown (B8-1) | the combination is the problem. A country list, a network list and the time of an award such as "first node in country X" can describe exactly one household. The warning covers groups of one, not groups of two. Award times can still be matched with the moment a cell appeared on the public map. Someone who opts in fully can be found |
| C-6 | Harassment and abuse through profile text | T | insults, doxxing of others, spam links on the platform's domain | bio is plain text of at most 280 characters. Website is HTTPS only and rendered with `rel="nofollow"`. Report route (`POST /api/v1/reports`). Moderation tools below | moderation is reactive. There is no review before publication and no automatic filter |
| C-7 | Abuse of manual awards by insiders | T, R | unearned distinctions | manual awards record `origin = 'manual'` and `awarded_by`, need `community.write`, and are audit logged | none beyond a dishonest operator, who is visible in the log |

Moderation tools (all need `community.write`, all are audit logged):

| Tool | Route | Effect |
|---|---|---|
| Hide or unhide a profile | `POST /api/admin/v1/community/contributors/{user_id}/moderation` with `hide`, `unhide` | sets `hidden_by_admin` and a reason. The public profile answers 404 |
| Reset a handle | same route with `reset_handle` | replaces the handle with a neutral one |
| Exclude from or include in rankings | same route with `exclude_from_leaderboard`, `include` | removes the contributor from boards without touching the profile |
| Revoke or grant an award | `POST .../achievements` | keeps the row with `revoked_at`, `revoked_by` and reason |
| Switch off rankings or public profiles for everyone | `PATCH /api/admin/v1/community/settings` | `community.leaderboard_enabled`, `community.public_profiles_enabled` |
| Recompute | `POST /api/admin/v1/community/recompute` | applies changed rules at once |

## Residual risks, by priority

Priority weighs impact against how exposed the weakness is today.

| # | Risk | Refers to | Why this rank |
|---|---|---|---|
| 1 | Compromise of the release signing key | B7-1 | code execution on every auto-updating node. Highest impact. The key is a CI secret, protected by the repository settings, not kept offline |
| 2 | A hostile controller can concentrate traffic within the protocol maxima and choose which hosts count as anchors | B3-1, B3-2 | the central promise of the agent is enforcement against a hostile controller. The port bypass through the anchor flag is closed; concentration within the maxima remains |
| 3 | Closed on 2026-12-04: forged `revoked` and `emergency_stop` in controller answers | B2-7 | answers are signed now. What remains is dropping them, which delays a node but does not stop it. Agents that have not updated stay exposed |
| 4 | Trust on first use for controller keys | B2-8 | one intercepted enrollment gives lasting control over a node's plans |
| 5 | The server-side address guard (`notify/safedial`) is a separate copy of the agent policy and misses one metadata address | B6-1, B6-3 | user-controlled URLs are a contributor feature. A gap in the guard is a direct path into the platform network |
| 6 | Poisoning where coverage is thin | B2-3, B2-4 | single nodes speak for whole countries or networks in the early network |
| 7 | Privacy: small groups, differencing and timing | B8-1 to B8-3 | affects exactly the residential operators the platform depends on |
| 8 | NATS, ClickHouse and PostgreSQL are protected by network isolation alone unless configured otherwise | B5-1, B5-2 | one published port ends the game |
| 9 | One root secret | B5-3 | it rotates with `netpulse-server rekey` (`../operations/secret-key-rotation.md`); the procedure has not been run on a production system |
| 10 | Script injection surface in the operations center, without a test that feeds hostile strings through every view | B1-7 | many untrusted strings meet the most privileged users. The Content-Security-Policy limits the damage, it does not remove the risk |
| 11 | Deanonymization of contributors who opt in | C-5 | by consent, but easy to underestimate |
| 12 | Replay cache and rate limits fall back to process memory when NATS does not answer | B2-2 | only relevant with several API processes |
| 13 | Update URLs supplied by the controller | B7-3 | bounded by host list, size, `netguard` and rate |
| 14 | Server images are pulled by tag, not bound to the signed release manifest | B9-4 | needs a compromised registry account. The tag, the commit and the signature still have to match |

## Security work that is not done yet

Stated plainly, so that nobody assumes otherwise:

- No external audit or penetration test.
- Fuzzing is local and nightly only (`../testing.md`, `.github/workflows/fuzz.yml`), each fuzzer for
  minutes, not days. No coverage-guided campaign of the routing and discovery parsers in this set.
- No automated script injection test of the web applications. Both applications send a
  Content-Security-Policy with a nonce per request (B1-7).
- No address guard shared by agent and server. The server has its own copy,
  `backend/internal/notify/safedial`, used for webhooks and the discovery connectors (B6-1,
  B6-3).
- No per-destination traffic cap in the agent contract, no anchor list signed separately from the plan.
  Throughput far ends are listed in the signed plan and can be fixed by the operator
  (`NETPULSE_THROUGHPUT_HOSTS`).
- No metered-link detection on Windows and macOS; the agent refuses throughput there unless the
  operator states the link is not metered (B3-16).
- `NETPULSE_SECRET_KEY` rotates with `netpulse-server rekey`, controller keys with
  `netpulse-server controller-key create`, `retire` and `deactivate`, node keys with
  `netpulse-agent rotate-key`. None of these procedures has been exercised on a production
  system.
- No offline ceremony for the release key has been performed. No hardware security module.
- The images of website and operations center are not reproducible (Next.js writes a random
  build ID and Server Actions key). Agent binaries and the agent and server images are checked.
  Image digests, actions, vulnerability scans and Dependabot are in place (B7-4).
- One load test series on a developer machine (`../architecture/scalability.md`, Load tests). It
  measures behaviour under expected load, not resistance to a deliberate denial of service.
- No data protection impact assessment. `../privacy.md` is an engineering description.
- No bug bounty. Reports go through the disclosure process in `security-concept.md`.

Most of these are planned for phase 4 (hardening). The contract changes (items 2 and 13 of
the residual risks) need a decision first, because they extend `protocol/`.

### Signed answers: why the controller keys, and what agents enrolled earlier do

The answers are signed with the controller keys that already sign plans and key lists, under
their own signature domain. A separate response key, configured with its own `NETPULSE_*`
variable, was considered and not taken:

- Every enrolled agent already pins these keys: on first use at enrollment, or out of band with
  `NETPULSE_CONTROLLER_KEY`. A new key would need a second trust bootstrap. For agents enrolled
  before, that would be trust on first use over a running connection, which is exactly the
  window an attacker on the path needs. With the existing keys there is no new window.
- Rotation and retirement of the keys (B5-4) reach the agents through the signed key list, so
  the response signatures rotate with them. The controller signs with every valid key, at most
  four, so an agent that has pinned only the older key of an overlap still verifies.
- A second key in the same process, sealed with the same `NETPULSE_SECRET_KEY`, adds no
  protection against a compromise of the controller.

Order of upgrade: controller first, then the agents. An updated agent treats every answer of a
controller from before 2026-12-04 as unverified and does not enroll or measure against it. An
agent from before ignores the new headers and works on as before, without the protection. No
data or key migration is needed.

