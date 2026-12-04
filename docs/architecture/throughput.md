# Throughput measurements

How NetPulse measures bandwidth without turning its nodes into a download botnet, an open proxy
or a drain on contributors' connections. This is the binding design. The threats it answers are
B3-6 and B3-15 to B3-19 in `../security/threat-model.md`. Operator settings are in
`../../agent/README.md`, section "Throughput measurements".

## Rules

1. **Only platform-operated far ends.** A throughput test runs only against an endpoint that the
   platform itself operates: a `netpulse-server` process with the role `throughput`. Never
   against a third party, never against a URL from the plan.
2. **Off unless the node operator switches it on.** `NETPULSE_ALLOW_THROUGHPUT=1` on the host.
   The controller cannot switch it on.
3. **The agent holds the budget.** A daily byte budget, a per-test byte cap, a per-test time cap,
   a test count per day, a gap between tests and a backoff after failures. All in the agent, all
   persisted, none of them raisable by the controller.
4. **Never on mobile or metered networks** as far as the agent can tell, and never where it
   cannot tell, unless the operator states that the network is not metered.
5. **Every connection through `netguard`.** Address policy, plan blocklist and port list apply at
   connect time like for every other module.
6. **The far end proves it is a NetPulse endpoint before volume moves.** A server that does not
   answer the throughput handshake gets a few hundred bytes, not megabytes.

## Parts

```
 agent (throughput module) ── HTTPS, Bearer token ──▶ netpulse-server, role throughput
      │                                                 GET  /throughput/v1/hello
      │ result (protocol.ThroughputResult)              GET  /throughput/v1/download?bytes=N
      ▼                                                 POST /throughput/v1/upload
 agent API ─▶ NP_RESULTS ─▶ ingest ─▶ ClickHouse measurements + throughputs
                                         │
                                         ▼
                           publicapi /measurements metric throughput_mbps
```

| Part | Code |
|---|---|
| Wire contract | `protocol/params.go` (`ThroughputParams`), `protocol/protocol.go` (`ThroughputResult`, `ThroughputGrant`, `Plan.Throughput`, `Plan.NetworkType`, `LocalLimits.ThroughputMBDay`), `protocol/throughput.go` (paths, headers, token format) |
| Endpoint | `backend/internal/throughput` (role `throughput`) |
| Token | minted by `backend/internal/agentapi` when it builds a plan, verified by `backend/internal/throughput` |
| Agent module | `agent/internal/modules/throughput` |
| Agent budget and consent | `agent/internal/limits/throughput.go` (gate, persisted in `state.json` as `throughput`), `agent/internal/netclass` (mobile and metered detection) |
| Targets | category `throughput` in the registry, approval basis `own_infrastructure` |
| Scheduler | `backend/internal/scheduler`: interval floor, one throughput assignment per node, network type and budget checks |
| Storage | ClickHouse `throughputs` (migration 0007), plus the usual row in `measurements` |
| Explore | `backend/internal/publicapi/explore.go`, metrics `throughput_mbps` and `throughput_upload_mbps` |

## Endpoints

The role `throughput` is never part of `NETPULSE_ROLES=all`. It has to be named:
`NETPULSE_ROLES=all,throughput` on a single server, or `NETPULSE_ROLES=throughput` on a separate
host. The routes sit on the normal listener (`NETPULSE_LISTEN`) behind the reverse proxy, which
terminates TLS on port 443 with a certificate from a public CA.

| Route | Answer |
|---|---|
| `GET /throughput/v1/hello` | `204`, headers below. No body |
| `GET /throughput/v1/download?bytes=N` | `200`, `Content-Type: application/octet-stream`, `Content-Length: N`, N bytes from a ChaCha8 stream seeded per request. Incompressible, so a compressing proxy cannot fake speed. `1 ≤ N ≤ protocol.ThroughputMaxBytes` |
| `POST /throughput/v1/upload` | reads and discards the body, at most `protocol.ThroughputMaxBytes`, answers `200` with `{"bytes": n}` |

Every answer carries `Cache-Control: no-store`, `X-NP-Throughput: v1` and echoes the request
header `X-NP-Throughput-Nonce` (16 to 64 characters of base64url) in a response header of the
same name. The agent requires both before it reads or sends volume.

Every request needs `Authorization: Bearer <token>`. The token is minted by the controller for one
node and lives as long as the plan it came with:

```
v1.<node_id>.<expires_unix>.<base64url(HMAC-SHA256(key, "v1." + node_id + "." + expires_unix))>
```

The key is `NETPULSE_THROUGHPUT_TOKEN_KEY` (32 bytes, base64) if set, otherwise derived from
`NETPULSE_SECRET_KEY` (HMAC with a fixed label). A separate throughput host then needs either the
same secret key or, better, only the token key. A token is not a secret that opens anything but
these three routes.

### Limits of the endpoint

| Limit | Default | Setting |
|---|---|---|
| bytes per request | 200 MiB (`protocol.ThroughputMaxBytes`) | fixed |
| time per request | 20 s, then the server ends the stream or stops reading | fixed |
| transfers at once, whole process | 16 | `NETPULSE_THROUGHPUT_MAX_STREAMS` |
| transfers at once, per token | 4 (`protocol.ThroughputMaxStreams`) | fixed |
| transfers at once, per source address | 4 | fixed |
| requests per source address | 30 per minute | fixed |
| bytes per node and UTC day | 1024 MiB | `NETPULSE_THROUGHPUT_NODE_MB_DAY` |

Over a limit the endpoint answers `429` (per address, per token) or `503` (whole process) with
`Retry-After`. Source addresses are kept in memory only, for the rate limit, as the /64 for IPv6.
They are never written to a log, a table or a metric. The log names the node ID of a node that
exceeds its daily volume, which is what abuse handling needs, and counts refusals per reason.
Prometheus counts bytes and refusals without labels that identify a client.

## Targets of kind throughput

A throughput endpoint is a registry target with:

- category `throughput` (new value, PostgreSQL migration 0017),
- `is_anchor = true`, because only anchors may be targets of throughput tests,
- `protocols` containing `throughput`, `ports` `{443}`,
- a hostname, not an IP literal: the agent verifies the certificate against the name,
- approval basis `own_infrastructure`. The registry refuses any other basis for this category.

`throughput` as a protocol is refused for every other category. A throughput target does not
appear in public target lists. Explore aggregates by node country and ASN, not by endpoint.

## Plan

Additive fields (`protocol.Plan`):

- `throughput`: `{hosts, token, expires_at}`. `hosts` lists the hosts of the approved throughput
  targets in this plan. It is part of the signed plan. The agent runs a throughput task only if
  the target host is in this list exactly, the target is an anchor, and the target uses port 443.
- `network_type`: the controller's classification of the node's access network (`MOB`, `RES`,
  ...). The agent uses it only to refuse: `MOB` stops throughput tests. A controller that claims
  a fixed network does not override the agent's own detection.

`NETPULSE_THROUGHPUT_HOSTS` on the node narrows the list further (exact names or suffixes such as
`.netpulse.example`). Operators who want the far ends fixed independent of the controller set it.

## Agent

### Order of checks for one test

1. The plan checker: `AllowThroughput` set, target is an anchor, host in `plan.throughput.hosts`
   and in `NETPULSE_THROUGHPUT_HOSTS` if set, port 443, params within the protocol maxima.
   Otherwise `local_limit` or `invalid_params`, reported once per hour.
2. The gate (`limits.ThroughputGate`), before every run:
   - network: the plan says `MOB`, the agent detects a mobile or tethered link, or it cannot
     tell and the operator did not set `NETPULSE_METERED=0`: `local_limit`.
   - one test at a time.
   - at least 15 minutes since the last test started, at most 24 tests per UTC day.
   - backoff after failures (below).
   - daily budget: the remaining bytes must allow at least 1 MiB. The test gets
     `min(params.max_bytes, NETPULSE_THROUGHPUT_MAX_TEST_MB, remaining)` bytes.
3. The general traffic budget of the node (hour, day, month) reserves the test's bytes like for
   every other module.
4. `netguard`: resolve, check every address, dial through the guarded dialer with the throughput
   port list (443 for anchors, `netguard.AnchorPorts`).
5. TLS with verification against the system roots and the target host name. No proxy.
6. Handshake: `GET /throughput/v1/hello` with a fresh nonce. Wrong status, missing
   `X-NP-Throughput: v1` or a wrong nonce echo ends the test with `blocked_by_policy`
   ("the far end is not a NetPulse throughput endpoint"). No volume has moved.
7. Transfer on the same connection: download or upload, until the byte cap or the time cap
   (`duration_sec`, at most 15 s) is reached, whichever comes first.

### Budget defaults

| Setting | Default | Hard bound in the agent |
|---|---|---|
| `NETPULSE_ALLOW_THROUGHPUT` | `0` | |
| `NETPULSE_THROUGHPUT_MB_DAY` | 100 MiB, profile `anchor` 2048 MiB | 20480 MiB |
| `NETPULSE_THROUGHPUT_MAX_TEST_MB` | 25 MiB | 200 MiB (`protocol.ThroughputMaxBytes`) |
| test time | `duration_sec` of the task, default 5 s | 15 s (`protocol.ThroughputMaxSec`) |
| streams | `streams` of the task, default 1 | 4 (`protocol.ThroughputMaxStreams`) |
| tests per UTC day | | 24 |
| gap between test starts | | 15 minutes |
| `NETPULSE_METERED` | `auto` | |

The counters (day start, bytes, tests, last start, failures, backoff end) are stored in
`state.json` under `throughput`, written with the traffic counters. A restart does not reset
them, a clock that steps back keeps the running day.

### Backoff

A test that failed for a reason other than a refusal of the agent itself (timeout, connection
error, TLS error, HTTP status, endpoint busy) doubles the wait before the next test: 15 minutes,
30, 60 and so on up to 12 hours. A `Retry-After` of the endpoint (`429`, `503`) is honoured up to
12 hours. A successful test clears the backoff.

### Mobile and metered networks

`NETPULSE_METERED`:

| Value | Meaning |
|---|---|
| `auto` (default) | detect. On Linux outside a container the agent looks at the interfaces that carry the default routes (`/proc/net/route`, `/proc/net/ipv6_route`) and treats a link as mobile when `/sys/class/net/<if>/uevent` says `DEVTYPE=wwan`, the name starts with `wwan`, `rmnet`, `ccmni` or `wwp`, or the driver is one of the USB tethering and modem drivers (`rndis_host`, `ipheth`, `cdc_ncm`, `cdc_mbim`, `qmi_wwan`, `huawei_cdc_ncm`, `cdc_ether`, `option`, `sierra_net`). On Windows the agent reads the adapter of the default route (IP helper `GetBestInterfaceEx`, `GetAdaptersAddresses`): mobile broadband (`IF_TYPE_WWANPP`, `IF_TYPE_WWANPP2`), PPP and the USB tethering adapters `Remote NDIS` and `Apple Mobile Device Ethernet` count as mobile. Otherwise the connection cost of the Network List Manager (`INetworkCostManager::GetCost`) decides: fixed or variable cost, roaming, over or near the data limit count as metered, an unrestricted cost as not metered, no cost as unknown. Elsewhere (macOS, a container) the agent cannot tell and refuses |
| `0`, `no` | the operator states that the network is not metered. The agent still refuses if it detects a mobile link or the plan says `MOB` |
| `1`, `yes` | the network is metered: never test |

Phone hotspots over Wi-Fi are not detectable on Linux without the network manager. The README says
so and asks operators on such links not to enable throughput. On Windows they are covered when
Windows marks the Wi-Fi network as metered (phones announce it, or the user sets it).

### Result

`protocol.ThroughputResult` (field `throughput` of a result):

| Field | Meaning |
|---|---|
| `direction` | `download` or `upload` |
| `http_version` | `1.1` or `2` |
| `streams` | connections used |
| `bytes` | payload bytes moved by all streams |
| `transfer_ms` | from the first payload byte to the last, longest stream |
| `mbps` | `bytes × 8 / transfer_ms / 1000`. 0 when nothing moved |
| `ttfb_ms` | time from sending the hello request on stream 0 to the first byte of its answer |
| `connect_ms`, `tls_ms` | of the first stream |
| `tcp_retransmits` | segments retransmitted by the agent's side, summed over the streams, from `TCP_INFO` on Linux. Absent elsewhere. No privileges needed |
| `limited_by` | `bytes` (byte cap reached), `time` (time cap reached) or `complete` (the transfer ended by itself) |
| `failed_phase` | `dns`, `connect`, `tls`, `hello`, `transfer` |

Error classes are the existing ones: `blocked_by_policy` for a far end that fails the handshake,
`local_limit` for every refusal of the gate, `http_status` for `429` and `503`, and the network and
TLS classes for the rest.

## Controller

### Scheduler

Throughput needs `scheduler.allow_throughput = true`, an active plan of type `throughput` and
approved throughput targets. On top of the general rules:

- the interval is at least 21,600 seconds (four runs a day). A shorter plan interval is raised,
- at most one throughput assignment per node (`scheduler.throughput_per_node`, default 1),
- no node whose network type is `MOB`,
- no node whose reported `throughput_mb_day` is smaller than one run of the plan,
- the agent spreads the runs over the interval by node key and task ID, like every task.

Throughput is never a diagnostic job and never part of the built-in plans.

### Ingest and storage

The result lands in `measurements` like every other (latency is null, bytes count as traffic)
and in `throughputs` (ClickHouse migration 0007) with direction, bytes, Mbit/s, TTFB, handshake
times, retransmits, `limited_by`, node country, ASN, network type, trust and quality. TTL 400 days.
Failed tests have `mbps` null, never 0.

### Explore

`GET /api/v1/measurements?metric=throughput_mbps` (download) and `throughput_upload_mbps`: the
median Mbit/s of successful tests with quality of at least 50 in each group. The groups are the
usual dimensions (time, type, IP version, country, ASN). The value obeys the privacy rules of
every measured value (`../api/privacy-aggregation.md`): it is null when the throughput tests of
the group come from too few nodes or networks, judged on the throughput tests alone, not on the
other measurements of the group. Per-target rows for throughput endpoints are never public.

The website offers both metrics on the Groups tab of Explore (`Download (Mbit/s)`,
`Upload (Mbit/s)`) and the measurement type `throughput` in the scope. The demo transport of
`packages/api-client` answers them with labelled synthetic values and withholds them by the same
rule, with a quarter of a group's nodes counted as testing nodes.

## What is not done

- No detection of metered links on macOS (it needs cgo for `NWPathMonitor`). The agent refuses there
  unless the operator sets `NETPULSE_METERED=0`. The Windows detection is tested with recorded
  values and on one Windows 11 machine with a wired, unmetered link, not on a metered or mobile one
  and not under the service account.
- No congestion-aware measurement (BBR probing, latency under load). The number is the goodput of
  one to four HTTPS streams over a few seconds.
- With `NETPULSE_SHARED_STATE=nats` the requests per address count for all throughput processes.
  Streams per address and node and the daily volume of a node are counted per process; the daily
  volume is also bounded by the token the controller grants and by the agent's own budget.
