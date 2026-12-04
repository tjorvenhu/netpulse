# NetPulse agent

`netpulse-agent` is the measurement node of NetPulse. It enrolls with a controller, receives a
signed plan, runs the measurements in it on its own clock and uploads the results. It opens
outbound connections only and needs no inbound port.

One static binary, no cgo, no external tools.

What it never does:

- It runs no shell and starts no other program.
- It loads no code into itself. The one program it ever starts is a new release of itself, and
  only with `NETPULSE_AUTO_UPDATE=1` on Linux under systemd or on Windows as a service, signed
  with a release key. See "Updates".
- It accepts no free-form commands. The controller can send six commands: `pause`, `resume`,
  `emergency_stop`, `refresh_plan`, `report_capabilities`, `revoked`. Anything else is logged and
  ignored.
- It measures no private, loopback, link-local, multicast, reserved or cloud metadata address,
  whatever the plan says.

## Quick start

```bash
# Binary
NETPULSE_CONTROLLER=https://controller.example.org netpulse-agent selftest
NETPULSE_CONTROLLER=https://controller.example.org netpulse-agent enroll   # prints the claim code
NETPULSE_CONTROLLER=https://controller.example.org netpulse-agent          # runs the node

# Docker Compose (from the repository root, builds the image)
NETPULSE_CONTROLLER=https://controller.example.org \
  docker compose -f agent/packaging/docker-compose.yml up -d

# systemd: see the header of agent/packaging/netpulse-agent.service
# Windows: see "Windows" under "Packaging"
```

`enroll` is optional. `run` enrolls by itself when the node is not enrolled yet.

## Commands

| Command | What it does |
|---|---|
| `run` (default) | Operates the node until SIGINT or SIGTERM. |
| `enroll` | Creates the node key if needed, registers the node, prints name, node ID and claim code. Does nothing when the node is enrolled already. Not possible while `run` is active on the same state directory. |
| `claim-code` | Enrolls again with the node key and prints a fresh claim code (valid 24 hours). A node that belongs to an account gets none. Stop the agent first: like `enroll` it needs the state directory for itself. `--json` for machines. |
| `rotate-key` | Replaces the node key with a new one and prints both fingerprints. The node keeps its ID, name and owner, the controller refuses the old key from then on. Stop the agent first. `--json` for machines. See "Node key rotation". |
| `status` | Prints the local state: key fingerprint, node, mode, cached plan, clock offset, traffic counters, results waiting on disk. Reads files only, works next to a running agent. `--json` for machines. Exit status 1 if a file is damaged. |
| `selftest` | Checks configuration, state directory, key, address policy, modules, IPv4 and IPv6, and whether the controller answers. `--json` for machines. Exit status 1 if a check fails. It creates nothing, enrolls nothing and contacts only the controller (plus the resolver for its name). |
| `version` | Prints version, commit, protocol version, Go version and platform. `--json` for machines. |
| `service` | Windows only: `install`, `uninstall`, `start` or `stop` the Windows service. Needs administrator rights. `service help` explains the actions. See "Windows". |
| `help` | Prints commands and settings. |

Exit status: 0 success, 1 failure at run time, 2 wrong usage or invalid configuration.

`status` shows what the state file says. It cannot tell whether an agent process is alive.

## Configuration

Settings come from three places. A flag wins over the environment, the environment wins over the
file.

- File: `/etc/netpulse/agent.conf` (Windows: `%ProgramData%\NetPulse\agent.conf`) if it
  exists, or the file named with `--config`. One
  `KEY=value` per line, `#` starts a comment, quotes around the value are optional. Unknown keys
  are an error.
- Environment: `NETPULSE_*`.
- Flags: the key without the prefix, lower case, dashes instead of underscores. Switches take a
  value: `--paused=1`.

| Key | Default | Meaning |
|---|---|---|
| `NETPULSE_CONTROLLER` | none, required | Base URL of the controller. Must be `https`. |
| `NETPULSE_ALLOW_INSECURE_CONTROLLER` | `0` | `1` accepts an `http` URL. For local tests, and for the node built into the server stack, which reaches the server on a network of their own (`docs/operations/deployment.md`). Token and plans travel in the clear. |
| `NETPULSE_CONTROLLER_AUDIENCE` | host of `NETPULSE_CONTROLLER` | The controller host the enrollment and key rotation proofs are signed for: a URL (`https://agents.example.org`) or a host with an optional port. Only for an agent that reaches the controller under another address than the controller's public agent URL, like the built-in node of the server stack (`http://server:8081`). The controller accepts proofs for its public agent host only. |
| `NETPULSE_ENROLLMENT_TOKEN` | empty | Binds the node to an organization or a private network. Empty for a public community node. Never logged. Not needed after the first enrollment: the agent logs a reminder to remove it. |
| `NETPULSE_ENROLLMENT_TOKEN_FILE` | empty | File with the token on its first line, instead of `NETPULSE_ENROLLMENT_TOKEN` (not both). The agent deletes the file after the first enrollment, so put it where the agent may write, such as the state directory. A missing file means no token. The install script uses `/var/lib/netpulse/enrollment-token`, mode 0600, `install.ps1` uses `%ProgramData%\NetPulse\state\enrollment-token`. |
| `NETPULSE_STATE_DIR` | `/var/lib/netpulse` (Windows: `%ProgramData%\NetPulse\state`) | Node key, state, plan cache, result queue. |
| `NETPULSE_PROFILE` | `balanced` | `minimal`, `balanced`, `high_performance`, `anchor` or `custom`. See below. |
| `NETPULSE_CHANNEL` | `stable` | `stable`, `beta` or `canary`. The controller offers releases of this channel and of the more stable ones. |
| `NETPULSE_AUTO_UPDATE` | `0` | `1` installs signed releases the controller offers. Linux under systemd and Windows as a service only. See "Updates". |
| `NETPULSE_RELEASE_KEY` | empty | Release public key(s), base64, comma separated, in addition to the keys built into a release build. |
| `NETPULSE_UPDATE_HOSTS` | controller host and the hosts built in | Hosts a release may be downloaded from, comma separated. Replaces the default. |
| `NETPULSE_ALLOW_DOWNGRADE` | `0` | `1` lets automatic update install a version lower than the running one. |
| `NETPULSE_CONTROLLER_KEY` | empty | Pinned Ed25519 public key(s) of the controller, base64, comma separated. See "Controller key". |
| `NETPULSE_KEY_ROTATE_AFTER` | empty, never | Replaces the node key automatically once it is this old, such as `90d` or `2160h`, `1d` to `3650d`. See "Node key rotation". |
| `NETPULSE_MAX_CONCURRENT` | profile | Most measurements running at once. |
| `NETPULSE_MAX_RPS` | profile | Most measurement starts per second. |
| `NETPULSE_MAX_TRAFFIC_MB_HOUR` | profile | Traffic budget per hour (UTC clock hour). |
| `NETPULSE_MAX_TRAFFIC_MB_DAY` | profile | Traffic budget per day (UTC). |
| `NETPULSE_MAX_TRAFFIC_MB_MONTH` | profile | Traffic budget per calendar month (UTC). |
| `NETPULSE_MAX_QUEUE` | profile | Most results buffered while the controller is unreachable. |
| `NETPULSE_ALLOWED_TYPES` | all | Measurement types this node runs, comma separated. |
| `NETPULSE_ALLOWED_CATEGORIES` | all | Target categories this node measures. |
| `NETPULSE_DENIED_CATEGORIES` | none | Target categories this node never measures. |
| `NETPULSE_ALLOW_NODE_TO_NODE` | `0` | `1` lets the node take part in node-to-node measurements. Without it, tasks in the bucket `node_to_node` are refused with `local_limit`. |
| `NETPULSE_ALLOW_THROUGHPUT` | `0` | `1` allows bandwidth measurements against NetPulse throughput endpoints. Without it they are refused with `local_limit`. See "Throughput measurements". |
| `NETPULSE_THROUGHPUT_MB_DAY` | 100, profile `anchor` 2048 | Daily budget of throughput tests in MiB (UTC day), at most 20480. Counted apart from the traffic budget and on top of it. |
| `NETPULSE_THROUGHPUT_MAX_TEST_MB` | 25 | Most MiB one throughput test moves, at most 200. |
| `NETPULSE_THROUGHPUT_HOSTS` | the plan's list | Throughput endpoints this node may test against: host names, or suffixes with a leading dot (`.netpulse.example`), comma separated. Narrows the signed list of the plan, never widens it. |
| `NETPULSE_METERED` | `auto` | `auto`, `0` or `1`. `1` refuses every throughput test. `auto` detects mobile and tethered links on Linux, and on Windows also connections Windows marks as metered; it refuses where it cannot tell (containers, macOS). `0` declares the network unmetered where detection cannot tell. A link detected as mobile is refused even with `0`. |
| `NETPULSE_PUBLIC_VISIBILITY` | `aggregate` | `aggregate` or `hidden`. Reported to the controller. |
| `NETPULSE_ALLOW_PRIVATE_CIDRS` | none | CIDRs exempt from the address policy. See "Address policy". |
| `NETPULSE_ALLOW_LOOPBACK` | `0` | `1` lets `NETPULSE_ALLOW_PRIVATE_CIDRS` include loopback addresses, the host itself. For tests only. |
| `NETPULSE_PAUSED` | `0` | `1` starts paused: heartbeat only, no measurements. The controller cannot lift it. |
| `NETPULSE_DNS_REFERENCE_ZONES` | empty | Zones whose name servers DNS measurements may ask with a random label in front of the name (`random_prefix`, cache busting), comma separated, at least two labels each. Empty: the agent refuses every such measurement with `blocked_by_policy`. The controller cannot widen this. |
| `NETPULSE_MAX_CLOCK_OFFSET` | `10m` | Largest correction of the system clock the agent takes from the controller, `1m` to `24h`. See "Time". |
| `NETPULSE_INFO_URL` | controller URL + `/about/measurements` | URL named in the User-Agent of HTTP measurements. |
| `NETPULSE_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `NETPULSE_LOG_FORMAT` | `json` | `json` or `text`. Logs go to stderr, timestamps are UTC. |

Other `NETPULSE_*` variables in the environment are ignored, because the server uses the same
prefix. In the file they are an error.

Keep the enrollment token out of the command line, where other users of the host can read it.

## Profiles and limits

A profile is a set of default limits.

| Profile | Concurrent | Starts per second | Traffic per hour | per day | per month | Queued results | Queue size |
|---|---|---|---|---|---|---|---|
| `minimal` | 4 | 2 | 50 MB | 500 MB | 10 GB | 5 000 | 16 MB |
| `balanced` | 16 | 10 | 200 MB | 2 GB | 40 GB | 20 000 | 64 MB |
| `high_performance` | 64 | 50 | 1 GB | 10 GB | 200 GB | 100 000 | 256 MB |
| `anchor` | 128 | 100 | 4 GB | 40 GB | 1 TB | 200 000 | 512 MB |
| `custom` | 16 | 10 | 200 MB | 2 GB | 40 GB | 20 000 | 64 MB |

Rules:

- With a named profile, a `NETPULSE_MAX_*` value can only lower the default. A higher value is
  ignored.
- `custom` starts from the values of `balanced` and takes every `NETPULSE_MAX_*` value as given,
  up or down. Hard ceilings apply to every profile: 256 concurrent, 500 starts per second,
  1 000 000 queued results.
- The plan carries limits too. The limit in force is the smallest of profile, operator and plan.
  The controller can lower a limit and never raise it.
- The node reports its limits to the controller at enrollment and with the heartbeat.

What happens at a limit:

- Start rate or concurrency reached: runs wait in a queue ordered by task priority. A run whose
  next occurrence comes due while it still waits is skipped and counted.
- Traffic budget used up: runs are skipped and counted (`measurements_skip`), no result is
  produced for a skipped run, and the heartbeat reports the state `limited` until the hour, day
  or month ends. Before a run the module's upper estimate is reserved, afterwards the bytes
  actually counted are booked. Counters survive a restart.
- The operator does not allow a type or category: the task is reported once per hour with the
  error class `local_limit` and does not run.

Traffic is counted by the modules: the bytes of each connection or packet, plus an estimate for
handshakes and headers. The traffic with the controller is not part of the budget.

## Throughput measurements

A throughput test moves real volume over the contributor's connection. It is off unless the
operator switches it on, and it only ever talks to endpoints the platform runs.

To enable it:

```bash
NETPULSE_ALLOW_THROUGHPUT=1
NETPULSE_THROUGHPUT_MB_DAY=100        # optional, the default
NETPULSE_THROUGHPUT_MAX_TEST_MB=25    # optional, the default
NETPULSE_METERED=0                    # only where the agent cannot tell, see below
```

What the agent enforces, whatever the plan says:

- Far ends: only hosts in the signed throughput list of the current plan (`throughput.hosts`),
  narrowed by `NETPULSE_THROUGHPUT_HOSTS` if set. The target must be marked as a NetPulse anchor,
  named by host name, on port 443 (`netguard.AnchorPorts`). Every connection passes the address
  policy after DNS resolution.
- Before any volume moves, each connection asks `/throughput/v1/hello` and needs status 204,
  the header `X-NP-Throughput: v1` and its random nonce echoed back. Anything else ends the test
  with `blocked_by_policy`. TLS is verified against the system roots, no proxy is used.
- Budget: the daily budget above, at most 24 tests per UTC day, at least 15 minutes between two
  starts, one test at a time. The byte cap of a test is the smallest of plan, operator setting
  and what is left of the day. The counters are kept in the state file and survive a restart.
- Backoff: after a failed test the agent waits 15 minutes, doubling with every failure in a row
  up to 12 hours. A `Retry-After` of the endpoint is honoured up to 12 hours.
- Metered networks: never on a link the agent detects as mobile or tethered (Linux: default
  route over a device of type `wwan`, interfaces named `wwan*`, `wwp*`, `rmnet*` or `ccmni*`,
  RNDIS, CDC, QMI and iPhone tethering drivers), never when the controller classifies the network as mobile, never
  with `NETPULSE_METERED=1`. Windows: default route over a mobile broadband, PPP or USB tethering
  adapter, or a connection Windows marks as metered (Settings, Network, "Metered connection").
  In a container or on macOS the agent cannot tell and refuses unless `NETPULSE_METERED=0`.

A refused test produces a result with the error class `local_limit` and moves no data.
`netpulse-agent status` shows the bytes and tests of the current day, the budget and a running
backoff. The design and the threat model are in `docs/architecture/throughput.md`.

## Identity and state directory

| File | Content |
|---|---|
| `identity.pem` | The node's Ed25519 private key, PKCS#8, mode 0600. Created on the first start, written atomically, replaced only by a key rotation. |
| `identity.next.pem` | Only during a key rotation: the new key, until the controller confirmed it. Same format and mode. |
| `state.json` | Node ID, name, pinned controller keys, time of the last key rotation, clock offset, traffic counters, mode, pending acknowledgements. |
| `plan.json` | The signed plan as received. Verified again on every start. |
| `queue/` | Results waiting for upload, gzip segments. |
| `agent.lock` | Lock that keeps a second agent off the directory. |
| `update/` | Staged releases (`netpulse-agent-<version>`, on Windows with `.exe`, at most two) and `status.json`: current and previous release, start count, versions rolled back, last update report. |

The key is the node. A restart keeps it, and the node keeps its ID and name. If the file is
damaged the agent refuses to start instead of creating a new key, because a new key is a new node.
The one way to change the key of an existing node is a rotation.
The private key never leaves the host. Every request is signed with it.

The directory is created with mode 0700. On Windows it gets a protected access list instead:
full control for SYSTEM, Administrators and the account that creates it, nothing for anybody
else (`agent/internal/winacl`). An existing directory keeps its list; `selftest` and the start of
`run` warn when Everyone, Users, Authenticated Users or a similar group can read it. In a
container it has to be a volume.

### Controller key

Plans are signed by the controller. The agent verifies the signature before it decodes a plan.
The same keys sign every answer of the controller (see "Signed answers").

- Without `NETPULSE_CONTROLLER_KEY` the agent pins the keys the controller names at the first
  enrollment (trust on first use). A later enrollment answer does not change the pin.
- With `NETPULSE_CONTROLLER_KEY` only the configured keys count, from the first contact on, and
  nothing from the network is added. If a configured key is removed again, the old pin stays
  until the state directory is deleted.

Key rotation, for keys pinned on first use: every 12 hours, and when a plan names a key ID that
is not pinned (at most once in 10 minutes), the agent asks `GET /agent/v1/controller-keys` with
a signed request. The answer counts only if its key list is signed for this node by a key the
agent already pins (`protocol.VerifyKeyList`). From such a list:

- a new key is pinned in addition to the pinned keys, at most 8 in total. A pinned key ID that
  comes back with another public key is refused, an expired key is not taken.
- a pinned key that the list names with an earlier `not_after` (the controller retired or
  deactivated it) takes that end. A later end, or none, changes nothing: a list can end a key,
  never extend it.
- pinned keys past their end are dropped, as long as another pinned key stays valid. If the list
  would end every pinned key, nothing changes and the agent logs an error.
- a pinned key the list does not name stays pinned. Ending a key needs an entry in the signed
  list, not just its absence.

Residual risk: whoever holds a pinned private key (a stolen controller key) can sign a list that
adds a key or ends the other keys. Such a party can sign plans anyway. Recovery after a
compromise does not use the network: a new release or `NETPULSE_CONTROLLER_KEY`
(`docs/security/security-concept.md`). What a plan can do is bounded by the agent's own rules:
address policy, port lists, limits, closed command list. Nodes with `NETPULSE_CONTROLLER_KEY`
never change their keys from the network.

### Signed answers

Every answer of the controller carries a signature over status code, method, path, node ID, the
nonce of the request, the controller time and the body (`protocol.ResponseSigningMessage`). The
agent checks it against its pinned controller keys before it reads the answer.

- An answer without a valid signature counts as a failed connection: the agent logs
  `not signed by a pinned controller key`, retries with backoff and keeps measuring on its
  current plan. It never acts on what such an answer says, so a forged or replayed `revoked` or
  emergency stop changes nothing. A `Retry-After` in it is honored up to one hour.
- Before any key is pinned, only enrollment works, and its answer must be signed by one of the
  keys it announces.
- The controller must be from 2026-12-04 or later. An older controller does not sign: this
  agent then neither enrolls nor measures. Update the controller first, then the agents.

### Node key rotation

`netpulse-agent rotate-key` (agent stopped) or `NETPULSE_KEY_ROTATE_AFTER` (in a running agent,
checked after each heartbeat) replaces the node key:

1. The agent creates the new key and writes it to `identity.next.pem`.
2. It sends `POST /agent/v1/rotate-key`, signed with the old key, with the new public key and a
   signature by the new key over the request (proof of possession).
3. The controller swaps the keys in one transaction and records the rotation. From then on it
   refuses the old key with `key_replaced`.
4. On the signed answer the agent moves `identity.next.pem` to `identity.pem`. The old private
   key is gone.

If the answer is lost, `identity.next.pem` stays. The agent asks the controller with the new key,
right away and again when the controller refuses the old key, and takes it over if the controller
holds it. A state directory restored from a backup older than the rotation has only the old key:
the agent logs `THE CONTROLLER KNOWS THIS NODE UNDER A NEWER KEY` and keeps trying, it does not
count as revoked.
Such a node needs the newer `identity.pem` back, or a new state directory and with it a new node.

The controller takes one rotation per node and hour and never a key it has seen before. A failed
rotation leaves the node on its old key. Revocation is unchanged: it ends the node, whatever key
it has.

### Changing the controller, revocation

- A different `NETPULSE_CONTROLLER` URL makes the node enroll again with the same key. Pinned
  controller keys and the cached plan of the old controller are dropped.
- If the controller no longer knows the node (`unknown_node`), the agent enrolls again with the
  same key.
- If the controller revokes the node in a signed answer, the agent stops for good: no measurements, no heartbeat, no
  new enrollment, also after a restart. The process stays up and idle so that a service manager
  does not restart it in a loop. To take part again, remove the state directory. That creates a
  new identity.

## Plans

- The agent fetches a plan when the heartbeat names a new version, when the plan in effect is
  close to expiry, and on `refresh_plan`.
- A plan is refused as a whole if the signature is wrong, the signing key is not pinned, it was
  issued for another node, it is expired, it is valid for more than 6 hours, it has more than
  500 tasks, or it is older than a plan already accepted. The plan in effect keeps running and the
  heartbeat carries the reason in `last_error`.
- Every task and job is validated by its module. An invalid one is dropped alone and reported
  once per hour as a result with `invalid_params` or `unsupported`. The rest of the plan runs.
- After `expires_at` the agent stops measuring until it has a new plan. The cached plan lets a
  restarted node continue while the controller is down, until the plan expires.
- `emergency_stop` cancels running measurements and deletes the plan. It survives a restart and
  ends with `resume`.

Stricter than the protocol requires: a task whose `config_version` this build does not know is
reported as `unsupported`. Jobs are capped at 500 per plan, 100 repeats, 5 retries. A blocklist
has at most 20 000 entries.

## Address policy

Every destination passes `internal/netguard` at the moment of the connection: after DNS
resolution, for every address tried, and again for every HTTP redirect. A name that resolves to a
blocked address is blocked. The policy refuses:

- loopback, private (RFC 1918), carrier-grade NAT, link-local, unique local, multicast,
  broadcast, reserved, documentation and benchmarking ranges, for IPv4 and IPv6,
- IPv6 forms that embed a blocked IPv4 address (mapped, NAT64, 6to4, Teredo),
- cloud metadata addresses such as `169.254.169.254`,
- names such as `localhost` and special-use suffixes,
- every port outside the list of the protocol for the measurement type. A target the plan marks
  as a NetPulse anchor may also use the ports of a short list fixed in the agent
  (`netguard.AnchorPorts`: port 443 for `throughput`), never any port: the anchor mark comes from the
  controller, and the agent does not trust it to open ports,
- everything on the blocklist of the current plan (addresses, networks, names, name suffixes).
  Entries for autonomous systems (`AS64500`, `asn:64500`) are logged and left to the controller,
  which keeps their targets out of the plan. The agent cannot map an address to its AS, so such
  an entry blocks nothing on the node and opens nothing.

A refused destination produces a result with the error class `blocked_by_policy`, at most one per
task and hour.

`NETPULSE_ALLOW_PRIVATE_CIDRS` exempts networks from the address ranges above. It exists for
private measurement networks and for tests. It is announced with a warning at every start,
reported to the controller as `policy_overrides`, and shown by `selftest`. Prefixes shorter than
/8 (IPv4) or /7 (IPv6) are refused. What no exemption opens:

- cloud metadata services: `169.254.169.0/24`, `169.254.170.0/24`, `169.254.0.23`,
  `100.100.100.200`, `192.0.0.192`, `168.63.129.16`, `fd00:ec2::/64`, `fd20:ce::254`, also in
  their mapped, NAT64 and 6to4 forms,
- multicast, broadcast and the unspecified address (`0.0.0.0/8`, `::`),
- loopback (`127.0.0.0/8`, `::1`), unless `NETPULSE_ALLOW_LOOPBACK=1` is set as well. An exemption
  that covers loopback without it is a configuration error,
- anything on the plan's blocklist.

## What the node reports about its host

Capabilities: which modules can run, whether IPv4 and IPv6 work, whether ICMP is available over
raw or unprivileged sockets, TCP and UDP, the number of CPU cores, total memory, free space in the
state directory, the kind of time synchronisation found, and the reason for everything that is
missing. Build facts: version, commit, operating system, distribution family and version,
architecture, and whether it runs natively or in a container.

IPv4 and IPv6 are checked against the local routing table and against the controller. No third
party is contacted for it.

Process metrics with every heartbeat: CPU share and resident memory of the agent process,
goroutines, queue length, counters, traffic counters, clock offset, restart count, last error.
They describe the agent process and not the host. They are read without cgo: from `/proc/self` on
Linux, from the process API on Windows.

Not collected: hostname, user names, process lists, interface names, MAC addresses, Wi-Fi names.

## Time

- `scheduled_at`: when the run was due on the task's grid.
- `started_at`: when the measurement started.
- Both are corrected by the clock offset against the controller. The offset comes from
  `server_time` in the controller's answers, with the round trip halved.
- A request refused with `clock_skew` makes the agent adopt the controller's time and retry once.
- The offset is bounded: at most 10 minutes either way, or what the operator set with
  `NETPULSE_MAX_CLOCK_OFFSET` (at most 24 hours). A controller time beyond the bound is not
  adopted: the offset stays at the bound and the agent logs an error at most every 10 minutes.
  The controller, or a party that rewrites `server_time` on the way, can therefore move the
  agent's time by the bound and no further.
- Traffic budgets (hour, day, month) run on the system clock alone. The controller's time does
  not move them. A system clock that steps back keeps the running windows.
- The expiry of a plan, of a job lease and of a controller key is judged by the later of the
  corrected and the system clock. An offset that puts the agent's time back does not keep
  anything alive. The issue time remembered for the rollback check is capped at the system
  clock plus 5 minutes, so a plan dated ahead blocks newer plans for minutes at most.
- A host whose clock is off by more than the bound (a Raspberry Pi without a real time clock
  before NTP has synchronized) gets its requests refused with `clock_skew` and measures nothing.
  The log says so. Once the system clock is right, the next answer fixes the offset and the
  agent continues. Fix the clock, raise `NETPULSE_MAX_CLOCK_OFFSET` only where that is not
  possible.
- Durations inside a result come from the monotonic clock and do not depend on the offset.
- Every task runs on a fixed grid: interval boundaries since the Unix epoch plus an offset derived
  from node key and task ID. The offset spreads nodes and tasks evenly and stays the same across
  restarts. A small random jitter is added to each run.

## Result buffer

Results go into a bounded queue: memory first, then gzip segments in `queue/`. Uploads are
batched and compressed. A batch leaves the queue when the controller acknowledges it, including
results the controller rejected. A failed upload is sent again with the same result IDs (UUIDv7),
so the controller can drop duplicates. `backoff_ms` from the controller is honoured. When the
queue is full the oldest results are dropped and counted (`queue_dropped`).

The queue is written to disk when an upload fails and when the agent stops. Results that are only
in memory are lost if the process is killed in between.

## Modules in this README

| Type | What it measures | Limits |
|---|---|---|
| `ping` | ICMP echo, IPv4 and IPv6: loss, min, avg, median, max, jitter | At most 20 requests, at least 100 ms apart, payload up to 1400 bytes. Unprivileged datagram sockets first, raw sockets as fallback. On Windows the IP helper API (`IcmpSendEcho2`, method `icmp_iphlpapi`), which needs no privileges. |
| `tcp` | One TCP handshake, timed, then closed | No payload. Ports 53, 80, 443, 853, 8080, 8443. |
| `tls` | TLS handshake: version, cipher, ALPN, certificate chain, validity | The handshake completes, then the chain is verified, so a bad certificate still gives a full result. Ports 443, 853, 8443. |
| `http` | DNS, connect, TLS, first byte and total time, status | GET and HEAD only, no body sent, no cookies, no credentials. At most 5 redirects, each checked by the address policy. The response body is read up to a cap (1 MB at most) and discarded. Ports 80, 443, 8080, 8443. |
| `throughput` | Download or upload rate over HTTPS: bytes, transfer time, Mbit/s, first byte, connect and TLS time, TCP retransmits (Linux) | Off by default. Only NetPulse throughput endpoints of the signed plan list, port 443, HTTP/1.1 or HTTP/2, 1 to 4 streams, at most 200 MiB and 15 s. See "Throughput measurements". |

`netpulse-agent selftest` lists the modules a build contains and whether each one can run on the
host.

## Updates

The agent installs a new release itself when all of this holds: `NETPULSE_AUTO_UPDATE=1`, Linux,
not in a container, started by systemd, a release build (not `dev`), and at least one release
key built in or configured. `netpulse-agent version --json` lists the key IDs it knows
(`release_keys`). Otherwise it logs once per version that a newer release is available and why
it does not install it. On Windows the agent has to run as the service (see "Windows"); on
macOS install the new version by hand; in a container pull the new image.

What happens:

1. The heartbeat response names a newer release. The agent fetches it from
   `/agent/v1/release`: the build for its platform with a manifest signed by the release key.
2. Before anything is downloaded the agent checks the signature with its own release keys (never
   with a controller key), the version (newer than its own unless `NETPULSE_ALLOW_DOWNGRADE=1`,
   not rolled back before), the platform, the size (at most 256 MiB) and the URL: `https`, a
   host from `NETPULSE_UPDATE_HOSTS`, no proxy, at most three redirects that pass the same
   check. Addresses other than the controller's go through the address policy.
3. The download is limited to the signed size and must match the signed SHA-256. It is written
   to `update/` in the state directory, synced, renamed into place, and recorded in
   `update/status.json`.
4. The agent exits with status 3. systemd starts the installed binary again
   (`SuccessExitStatus=3`, `RestartForceExitStatus=3` in the unit). The installed binary checks
   the staged file once more with its own keys and replaces itself with it (`execve`: same
   process, same unit, same sandbox). The installed binary in `/usr/local/bin` is never
   changed; the service cannot write there.
5. The new version confirms itself with the first heartbeat the controller accepts and reports
   `updated`. If it does not get there within 10 minutes it exits. After two starts without
   confirmation the installed binary drops it, runs the previous confirmed release or itself,
   and reports `rolled_back`. That version is not installed again automatically.

Every step is reported to the controller in the heartbeat (`update`: `staged`, `updated`,
`failed` with a reason class such as `signature`, `sha256`, `download`, or `rolled_back`).
A refused or failed release is tried again at the earliest after an hour.

To undo an update by hand: stop the service, delete `update/` in the state directory, start it.
The installed binary runs. Installing a newer binary to `/usr/local/bin` also wins over a staged
release that is not newer.

On Windows a running program cannot be replaced, and there is no `execve`. Step 4 is different
there: the agent ends with status 3, and the service process, which runs the installed program,
checks the staged file with its own keys and starts it as a child process with the same
arguments. The child runs in a job object, so it ends with the service. A stop of the service
closes the standard input of the child, which then stops like on SIGTERM; after 25 seconds it
is ended. A release that fails ends the service with an error status, the service manager starts
it again after 10 seconds, and the start count in `update/status.json` leads to the rollback as
above. `C:\Program Files\NetPulse\netpulse-agent.exe` is never changed by an update; the service
cannot write there. To undo an update by hand: `netpulse-agent service stop`, delete
`%ProgramData%\NetPulse\state\update`, `netpulse-agent service start`.

After a change of the release key the installed binary may not know the new key. It then starts
the previous confirmed release, which knows both keys and checks the new one. A node that missed
that release needs the new key in `NETPULSE_RELEASE_KEY` or a fresh install.

## Packaging

### Docker

```bash
docker build -f agent/Dockerfile \
  --build-arg VERSION=1.0.0 --build-arg COMMIT="$(git rev-parse --short HEAD)" \
  -t netpulse-agent:1.0.0 .
```

The build context is the repository root, because the agent module uses `../protocol`. The image
is `scratch` plus the binary and root certificates: no shell, no package manager. It runs as user
65532. For several architectures use `docker buildx build --platform linux/amd64,linux/arm64`; the
build stage cross-compiles.

`agent/packaging/docker-compose.yml` runs it without privileges: no capabilities, read-only root
file system, `no-new-privileges`. Ping works there through unprivileged ICMP sockets.

Raw ICMP sockets need `CAP_NET_RAW`. The binary carries it as a permitted-only file capability.
It therefore starts with or without the capability, and makes it effective itself when the
container has it (`cap_add: [NET_RAW]`). The compose file explains the switch.

### systemd

`agent/packaging/netpulse-agent.service` runs the agent as its own user with `CAP_NET_RAW` as the
only capability, `NoNewPrivileges`, a read-only file system except the state directory, and limits
for memory, CPU, tasks and open files. The limits fit `minimal` and `balanced`. Raise `MemoryMax`
and `CPUQuota` for `high_performance` and `anchor`. Exit status 3 is the restart after an update
was staged; keep `SuccessExitStatus=3` and `RestartForceExitStatus=3` when you change the unit.

The install script that the controller serves at `/install.sh` (`backend/internal/installer`)
creates the user `netpulse`, writes `/usr/local/bin/netpulse-agent`, `/etc/netpulse/agent.conf`
and this unit (an embedded copy, kept equal by a test), and starts the service. `--help` lists
its options, `--dry-run` shows what it would do.

### Windows

Builds exist for `windows/amd64` and `windows/arm64`, with the flags of the Linux builds
(`CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`). A release has two assets per architecture:
`netpulse-agent-windows-<arch>`, the signed program that the release manifest names and that
install script and self-update download, and `netpulse-agent-windows-<arch>.zip` with the same
bytes as `netpulse-agent.exe` for an installation by hand. Both are in `SHA256SUMS`.

The install script that the controller serves at `/install.ps1` does on Windows what
`/install.sh` does on Linux. In PowerShell opened with "Run as administrator":

```powershell
Invoke-WebRequest -UseBasicParsing https://controller.example.org/install.ps1 -OutFile netpulse-install.ps1
notepad netpulse-install.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File .\netpulse-install.ps1
```

Its options are those of `install.sh` in PowerShell form (`-TokenFile`, `-Profile`, `-Channel`,
`-Paused`, `-ReleaseKey`, `-RequireSignature`, `-NoAutoUpdate`, `-DryRun`, `-Uninstall`,
`-Purge`, `-Help`). It checks the SHA-256 and the Ed25519 signature of the release manifest itself,
in PowerShell, with no other tool. Then it runs `netpulse-agent service install`, writes the
configuration and starts the service.

By hand, from the unpacked archive:

```powershell
.\netpulse-agent.exe service install
notepad C:\ProgramData\NetPulse\agent.conf     # NETPULSE_CONTROLLER=https://...
.\netpulse-agent.exe selftest
& "C:\Program Files\NetPulse\netpulse-agent.exe" service start
```

`service install` sets up this layout. Run it again from a newer program to update the installed
one; configuration, node key and logs stay.

| Path | Content | Access |
|---|---|---|
| `%ProgramFiles%\NetPulse\netpulse-agent.exe` | the installed program | that of `Program Files`: Administrators write, other accounts read and run |
| `%ProgramData%\NetPulse\agent.conf` | configuration | SYSTEM and Administrators full control, the service reads |
| `%ProgramData%\NetPulse\state\` | node key, state, result queue, staged releases | SYSTEM, Administrators and the service full control |
| `%ProgramData%\NetPulse\logs\agent.log` | log, JSON lines, moved to `agent.log.1` at 10 MiB | as `state\` |

The access lists are protected: nothing is inherited from `ProgramData`, where every user may
create files. An entry for OWNER RIGHTS takes from the owner of a file the implicit right to change
its access list. `service install` refuses to continue when it finds files of other accounts below
these directories, because somebody could have put a key or a configuration there.

The service `netpulse-agent`:

- runs as the virtual account `NT SERVICE\netpulse-agent`. Windows manages it; it has no password
  and no administrator rights. The access lists above name its SID.
- keeps one privilege, `SeChangeNotifyPrivilege` (the service manager removes the others from its
  token, and the agent removes everything else it finds at start).
- starts automatically (delayed) at boot. After a failure the service manager starts it again
  after 10, 30 and 60 seconds; the count resets after a day. An exit with an error status counts
  as a failure. Exit status 2 (invalid configuration) stops it without a restart, like
  `RestartPreventExitStatus=2` of the systemd unit, and says so in the event log.
- drains on a stop and at system shutdown (pre-shutdown, 30 seconds): the result queue is written
  to disk, as on SIGTERM.
- writes start, stop and failures to the Application event log (source `netpulse-agent`) and
  everything else to the log file: `Get-Content -Wait C:\ProgramData\NetPulse\logs\agent.log`.

`netpulse-agent service uninstall` stops and removes the service and leaves the files.
`install.ps1 -Uninstall` removes program, configuration and logs and keeps the node key;
`-Uninstall -Purge` removes `%ProgramData%\NetPulse` as well.

What runs on Windows, and what does not:

| | Windows |
|---|---|
| `ping` | yes, IP helper API, no privileges |
| `traceroute` | ICMP only, through the same API with a rising TTL. UDP and TCP probes need raw sockets, which Windows gives to administrators only, so they are reported missing. No Paris mode. The hop limit of IPv6 replies is not reported by the API. |
| raw ICMP sockets | no: they need administrator rights, which the service does not have. Reported missing. |
| `tcp`, `tls`, `http`, `dns`, `ntp`, `quic` | as on Linux |
| time source | `w32time` when the Windows Time service runs |
| automatic update | yes, as the service (see "Updates") |

A release build carries its release keys and download hosts, set at build time:

```bash
go build -ldflags "-X main.version=1.5.0 -X main.releaseKeys=<base64 public key> -X main.updateHosts=github.com,release-assets.githubusercontent.com" ./cmd/netpulse-agent
```

## Footprint

Measured on 2026-12-04 with `TestFootprint` in `cmd/netpulse-agent/bench_test.go`.

Method: the test builds the real binary and starts it as its own process. It builds with
`-tags netpulse_testhooks`, which adds one switch: anchors may use any port, so that the targets
can listen on random loopback ports. A release build does not contain it. The test process holds a
fake controller and three targets on loopback: a TCP listener, an HTTP server with a 16 KiB answer
and a TLS server. The plan has 100 tasks with an interval of 30 s: 40 `tcp`, 30 `http`, 20 `tls`
and 10 `ping` with 5 echo requests each. Profile `balanced`, heartbeat every 30 s, upload every
10 s, log level `warn`. CPU time and peak memory are the figures the operating system recorded for
the agent process, so controller and targets are not in them. The agent's own heartbeat metrics
are listed next to them.

| | Linux (container, amd64) | Windows 11 (amd64) |
|---|---|---|
| Duration with the plan in effect | 5 min 1 s | 3 min 0 s |
| Results uploaded | 977, all successful (392 tcp, 291 http, 196 tls, 98 ping) | 569, all successful (228 tcp, 171 http, 114 tls, 56 ping) |
| Measurements per second | 3.25 | 3.16 |
| CPU time of the process | 5.14 s (2.16 s user, 2.98 s system) | 1.42 s (0.75 s user, 0.67 s system) |
| CPU on average | 1.71 % of one core | 0.79 % of one core |
| CPU per heartbeat interval, self-reported | median 1.23 %, highest 6.18 % | median 0.70 %, highest 1.49 % |
| Peak resident memory, from the kernel | 15.3 MB | not measured |
| Memory, self-reported with the heartbeat | median 15.2 MB, highest 15.6 MB (resident set) | median 52.9 MB, highest 53.3 MB (working set) |
| Goroutines at a heartbeat | at most 9 | at most 11 |
| Traffic counted for the measurements | 5.7 MB | 3.2 MB |
| Binary, stripped | 8.0 MB | 8.2 MB |

The container image built from `agent/Dockerfile` is 12.3 MB according to `docker image inspect`.

The Windows working set also counts the pages of system libraries mapped into the process. It is
not the same quantity as the resident set on Linux. On Windows the test ends the process without
a signal, on Linux with SIGTERM.

Go 1.27.4, a desktop machine with 16 logical CPUs. The Linux run used the `golang:1.27` container
of Docker Desktop.

The binary sizes in the table and the image size above are from a build with the four core
modules. With `dns`, `ntp`, `quic` and `traceroute` linked in as well, the stripped Windows
binary is 10.4 MB and the image 15.6 MB (measured 2026-12-04).

What these numbers do not show:

- Targets on loopback answer within microseconds. Real targets keep runs open for tens or hundreds
  of milliseconds, so more of them overlap and more goroutines and sockets exist at once. The work
  per measurement stays the same.
- On a small machine with one slow core the same work is a larger share of that core.
- Only the four core modules and the profile `balanced` were measured. Plans for
  `high_performance` and `anchor` were not.

Run it again:

```bash
NETPULSE_BENCH=1 NETPULSE_BENCH_DURATION=5m go test -run TestFootprint -v -timeout 15m ./cmd/netpulse-agent/
```

## Development

```bash
cd agent
gofmt -l .                                          # must print nothing
go vet ./... && GOOS=linux go vet ./...
go test ./...                                       # no Internet needed

# Linux paths (ICMP sockets, /proc, flock, capabilities) and the race detector, from the repository root:
MSYS_NO_PATHCONV=1 docker run --rm -e CGO_ENABLED=1 \
  --sysctl net.ipv4.ping_group_range="0 2147483647" \
  -v "$(pwd -W):/src" -w /src/agent golang:1.27 go test -race ./...
```

Tests never leave the machine. Tests that need real Internet targets hang on
`NETPULSE_TEST_INTERNET=1`.

`internal/testcontroller` is a controller for tests: it verifies enrollment proofs and request
signatures the way the protocol demands and can be told to fail, to shift its clock, to revoke a
node or to lose acknowledgements. `internal/engine` is tested against it end to end.

| Package | Role |
|---|---|
| `cmd/netpulse-agent` | Command line |
| `internal/config` | Settings from file, environment and flags |
| `internal/state` | State directory, node key, lock |
| `internal/client` | Controller client: enrollment, signed requests, clock, backoff |
| `internal/plan` | Plan verification and validation |
| `internal/executor` | Scheduling, limits, budgets, jobs |
| `internal/engine` | Runtime: heartbeat, plan handling, commands, uploads |
| `internal/queue` | Result buffer |
| `internal/limits` | Profiles, effective limits, traffic budgets |
| `internal/sysinfo` | Capability discovery, process metrics |
| `internal/netguard` | Address policy, guarded resolver and dialer |
| `internal/measure` | Module interface and helpers |
| `internal/modules/*` | Measurement modules |
| `internal/privs` | Makes a permitted `CAP_NET_RAW` effective; on Windows removes the privileges of the process token |
| `internal/winacl` | Windows access lists: state directory, service directories, check for open lists |
| `internal/winicmp` | Windows IP helper API for ICMP echo (ping and traceroute) |

## Known limitations

- No deregistration call. The agent never calls `/agent/v1/deregister`, although the controller
  implements it (`backend/internal/agentapi/heartbeat.go`).
- Automatic update only on Linux under systemd and on Windows as the service. It was tested with
  unit tests, a real `execve` in a Linux container and a real child process on Windows, not yet
  on a host under systemd or under the Windows service manager.
- Windows: `service install`, `start`, `stop` and `uninstall` need administrator rights and are
  not part of the automated tests; their argument handling, the paths, the access lists and the
  refusal without administrator rights are. The programs are not Authenticode-signed: started
  from Explorer, SmartScreen may warn. The check that counts is the release signature.
- Windows: only ICMP traceroute. The agent reports the methods that work in
  `capabilities.traceroute_methods`, and the controller assigns only those
  (`backend/internal/scheduler/eligibility.go`).
- A release staged before it was withdrawn on the controller still starts.
- A revoked identity cannot be reactivated. Removing the state directory creates a new node.
- Results that are only in memory are lost when the process is killed without a signal.
- A resend after a lost acknowledgement delivers results twice. The controller drops the copy by
  node and result ID: the result stream rejects a message ID it saw within
  `NETPULSE_INGEST_DEDUP_WINDOW` (default 10 minutes), and the ingest worker remembers recently
  stored IDs. A resend later than that window can be stored twice.
- The error class `packet_loss` is never produced. Partial loss is part of a successful ping
  result.
- Windows: the clock of the Go runtime is coarse. Ping and traceroute take their round-trip
  times from the IP helper API and the performance counter; the other modules measure with the
  coarse clock, so their timings below a millisecond are less precise than on Linux. macOS: memory is the figure of the Go runtime and not the resident set.
- Linux CPU accounting assumes 100 clock ticks per second, the value on all common kernels.
- The systemd unit has been checked with `systemd-analyze verify`. It has not been run under
  systemd as part of the tests.
