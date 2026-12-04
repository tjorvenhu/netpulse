# End-to-end test

`TestEndToEnd` starts NetPulse as real processes in Docker and walks through the whole chain:
enrollment, scheduling, measurement, storage, rollups, admin and public API, an outage that
becomes an incident and is resolved again, a node that goes offline and comes back, and the
emergency stop. Nothing in it needs the Internet once the images are built.

`TestScenarios` brings up the same stack (steps 1 to 6 below) and then runs the scenarios of
"Scenarios": a node claimed into a contributor account, a blocklist entry and how fast the agents
stop measuring, a revocation that holds and forged ones that do not, a mass offline that reaches a
webhook as `platform.problem`, and a controller outage of three minutes.

## Run it

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
cd tests/e2e
NETPULSE_TEST_E2E=1 go test -v -count=1 -timeout 70m -run TestEndToEnd .
NETPULSE_TEST_E2E=1 go test -v -count=1 -timeout 90m -run TestScenarios .
```

Without `NETPULSE_TEST_E2E=1` both tests skip themselves, so `go test ./...` stays fast. Run them
one after the other, never at the same time (fixed subnets, below).

| Variable | Effect |
|---|---|
| `NETPULSE_TEST_E2E=1` | run the test |
| `NETPULSE_E2E_SKIP_BUILD=1` | use the images `netpulse-e2e-{server,agent,target}:local` as they are |
| `NETPULSE_E2E_KEEP=1` | leave the stack running at the end (the log names the `down -v` command) |

Duration: about 14 to 15 minutes with built images (see "Measured runs" below). The first build
pulls `golang:1.27-alpine`, `golang:1.27`, `distroless/static` and the store images, and
downloads the Go modules of server and agent.

Every run uses its own compose project `np-e2e-<random>`, its own volumes and networks, and
removes them with `down -v` at the end. It never touches the development stores of
`compose.dev.yml`. The server is published on a random loopback port. Two runs at the same time
do not work, because the networks use fixed subnets (below).

After each run the container logs and `report.json` (everything the test observed: node names,
counts, incident timeline) are in `artifacts/<project>/`.

## Setup

`compose.yml`: PostgreSQL, ClickHouse, NATS, the server (image from `backend/Dockerfile`, all
roles), two targets and five agents (image from `agent/Dockerfile`).

| Agent | Network | Fixed GeoIP entry (`geoip.json`) |
|---|---|---|
| agent-a | 10.231.1.0/24 | DE, Frankfurt am Main, AS65001, RES |
| agent-b | 10.231.2.0/24 | DE, Frankfurt am Main, AS65002, DC |
| agent-c | 10.231.3.0/24 | DE, Frankfurt am Main, AS65003, MOB |
| agent-d | 10.231.4.0/24 | FR, Paris, AS65004, RES |
| agent-e | 10.231.5.0/24 | US, New York, AS65005, DC |

The server sits on all five agent networks and sees each agent with its own address, which the
fixed table (`NETPULSE_GEOIP_FIXED_FILE`) turns into country, city and network. The agent networks
have masquerading switched off: the agents have a default route but no way out.

The targets (`target/`, a small Go program: HTTP on 80, DNS on 53, ping from the kernel) live on
an internal network `203.0.113.0/24` (TEST-NET-3): `target` at .10 and `control` at .20. The agents
may measure this range and nothing else private (`NETPULSE_ALLOW_PRIVATE_CIDRS=203.0.113.0/24`).
All external feeds of the server are off (`NETPULSE_GEOIP_AUTO_DOWNLOAD`, `NETPULSE_RIPESTAT_*`,
`NETPULSE_RIS_URL`, `NETPULSE_RPKI_URL`, `NETPULSE_DISCOVERY_SYNC`).

Services that only `TestScenarios` starts (by name, so `TestEndToEnd` never sees them):

| Service | Network | Role |
|---|---|---|
| `mitm` | `agents_f` (as `server`), `mitm_up` 10.231.6.0/24 | reverse proxy between agent-f and the server. Forwards, or forges answers on command (`target/mitm.go`). The server sees agent-f with the mitm's address: GB, London, AS65006, DC |
| `agent-f` | `agents_f` 10.231.7.0/24, `targets` | an agent with the enrollment token whose controller is the mitm |
| `agent-claim` | `agents_e`, `targets` | an agent without a token, for the claim |
| `hooks` | `hooks` 198.51.101.0/28, internal | HTTPS webhook receiver at 198.51.101.10, `hooks.e2e.netpulse.example` (`target/hooks.go`) |

The webhook receiver needs two things the notification engine refuses by design: it accepts
only https, and only public addresses (`notify/safedial`). The server has no switch for either,
and none was added. So the receiver lives on an internal network with an address outside every
special-purpose block (never routed beyond this compose project), and the test creates a
throwaway CA and certificate per run (`tls_test.go`, in `artifacts/<project>/tls`) that the
server trusts through `SSL_CERT_FILE`. The server has no other TLS peer in this network.

`mitm` and `hooks` are the target binary in another mode (`E2E_MODE`). Their control port listens
on the container's loopback only; the test reaches it with
`docker compose exec <service> /target ctl METHOD URL`.

## Steps

1. Build, start stores, server and targets, wait for `/readyz` (migrations applied).
2. Sign in as the bootstrap admin (one-time password from the server log), set a password,
   enrol TOTP. All later configuration goes through the admin API with this session.
3. Settings, targets, plans, enrollment token. Through the admin API: scheduler interval 30 s,
   heartbeat 10 s, the two targets (created and approved), four plans (http, dns, tcp, ping, every
   30 s, 5 nodes per target), built-in plans paused, an auto-approving enrollment token.
   Through SQL, labelled as test setup in the code: the loop timings of detector and incident
   engine (the admin API does not offer `intelligence.*` and `incidents.*`), and the catalog
   targets disabled (so diagnostics cannot pick them).
4. Start the agents with the token. All five enroll, are online and trusted, with names of the
   form `CC-LOC-TYPE-NNN` and the location and ASN of their network.
5. A scheduler run assigns 40 tasks: every node, both targets, four types.
6. Successful results of every type from every network in ClickHouse `measurements`, and data in
   `agg_1m`, `agg_5m`, `agg_1h`, `agg_1d` and `agg_perspective_1m`.
7. Admin node list and node detail with name, status, location, last result and assignments.
8. Public `/api/v1/overview` (5 nodes, 3 countries, 5 networks, measurements today, not demo) and
   `/api/v1/globe`: only aggregated cells (the three Frankfurt nodes in one 1 degree cell at its
   centre, Paris and New York at their country centre). No public response contains a node
   address, name, ID or exact coordinate.
9. `docker compose stop target`. The detector opens a target anomaly, the incident engine opens
   an incident, it is confirmed (at least 3 independent ASNs) and appears in `/api/v1/incidents`.
   The control target gets no anomaly.
10. `docker compose start target`. The incident goes to `monitoring` and then `resolved`; the
    timeline shows every step.
11. `docker compose stop agent-e`: the node goes offline after 3 heartbeat intervals plus the
    grace (45 s with the test settings). Started again it is online with the same ID and name
    (the state volume keeps the key), and no node was added.
12. Emergency stop through the admin API: every agent reports mode `stopped` without a plan and
    no measurement starts. The assignments stay in the table (the planner leaves them untouched
    while the stop holds, the agent API serves empty plans). After the release every agent is
    back in mode `running` and all five measure again.

## Scenarios

`TestScenarios` sets `NETPULSE_PUBLIC_REGISTRATION=true` and
`NETPULSE_NODE_MASS_OFFLINE_MINIMUM=3` (the default of 5 would need every node of a five node
stack), runs steps 1 to 6, then:

7. **Setup.** Platform webhook channel to `https://hooks.e2e.netpulse.example/netpulse` with a
   secret, verified by the channel test route (the receiver checks the HMAC signature of the test
   message), and a rule for `platform.problem`. agent-f enrolls through the mitm. The mitm
   checks the signature of every real answer with its own copy of the message format of
   `protocol/response.go`; every one must verify, so the forgeries below are built over the right
   bytes and fail only for the reason they are meant to.
8. **Claim.** Public enrollment is switched on through the admin settings. agent-claim enrolls
   without a token (status `pending`), `netpulse-agent status --json` shows its claim code. A
   contributor registers, confirms the address with the link from the server log (no SMTP in the
   test), signs in on the website origin, and claims the node with the code typed in lower case
   with spaces. The node is then the only node of the account (`/api/v1/me/contributor/nodes`),
   the admin view shows ownership `community`, and the same code is refused a second time.
   Public enrollment is switched off again and agent-claim stopped.
9. **Blocklist.** `POST /api/admin/v1/blocklist` with `cidr 203.0.113.10/32` (the target, not the
   control). For every agent that measured the target in the two minutes before: the time of the
   first `plan in effect` line of its log after the entry, and its last measurement of the target
   in ClickHouse. Asserted: every agent applied the new plan within the bound, none started a
   measurement of the target after it applied the plan (0.5 s tolerance for clock rounding), and
   no measurement of the target started later than the bound after the entry.
   **Bound** = 1.1 x heartbeat interval + 5 s = 16 s with the test's 10 s heartbeat. The entry
   bumps the plan version of every node in its transaction (`nodectl.BumpAllPlans`); the next
   heartbeat of an agent comes at most one interval plus 10 % jitter later
   (`engine.jittered`) and announces the version; the agent fetches, verifies and applies the
   plan before its heartbeat loop goes on (`engine.maybeFetchPlan`). 5 s cover that heartbeat and
   that plan request. A measurement that started before may finish; none starts later. With the
   production default of 30 s the same rule gives 38 s.
10. **Revocation.** The mitm forges answers to agent-f in four modes, each until the agent got at
    least three: `unsigned` (403 `revoked` without signature), `wrongkey` (403 `revoked` signed over
    the correct message by another key under the real key ID), `replay` (403 `revoked` with the
    signature of the last real answer), `command` (200 heartbeat answer with the command
    `revoked`, signed like `wrongkey`). After each, agent-f is in mode `running` and real answers
    flow again; at the end it is online with a fresh heartbeat. Then an administrator revokes the
    node (`POST /nodes/{id}/actions`, `revoke`). Asserted: the agent reports mode `revoked` within
    the same bound as the blocklist (the next heartbeat carries it), sends no request in the 30 s
    after, and the node is `revoked`.
11. **Platform failure.** agent-a, agent-b and agent-c stop together (3 of 5 online nodes). After
    the offline time (3 heartbeat intervals plus grace, 45 s) the node monitor raises a mass
    offline; the receiver must get a `platform.problem` webhook about it with a valid signature.
    Recorded: stop to mass offline (audit row) and mass offline to webhook. The three agents start
    again and are online.
12. **Controller outage.** The server is stopped for three minutes. Every 30 s every agent must
    be in mode `running` with a plan; the results it holds on disk are recorded (at most 20,000
    for the balanced profile, more than 0). After the restart (the published port is read again)
    every node must deliver results that started during the outage for every type it is assigned
    on the control target (read from the admin API before the stop), at least half of the
    expected count (one result per assigned type every 30 s), and results that started a minute
    after the restart. The layout is the scheduler's: after agent-f took a share and was revoked,
    a node may hold 3 of the 4 types (run 2 below). Asserted: `count()` equals `uniqExact(result_id)` over the
    whole table, and no node reports dropped results (`queue_dropped` of its last heartbeat).

## What is shortened, what is not

- Loop timings (`intelligence.interval_sec` 15, `watermark_sec` 45, `window_sec` 120,
  `recent_sec` 60, `open_min_duration_sec` 20, `recovery_sec` 60, `warmup_sec` 60;
  `incidents.interval_sec` 10, `confirm_min_duration_sec` 60, `recovery_window_sec` 60). Thresholds
  (samples, ASNs, failure rates, severity, confidence) keep their defaults.
- No baseline history is seeded. With fresh data the detector has no baseline and uses its
  documented warm-up rule (hard failure: success at most 10 %, at least 3 independent ASNs). The
  report records the rule (`details.rule`) of the anomaly. Detection against a learned baseline
  is covered by the scenario tests in `backend/internal/incidents`.
- `warmup_sec` is lowered so that the new nodes count as reliable observers.

## Measured runs

Two complete runs on Windows 11 with Docker Desktop, images already built:

| Run | Total | Stack up | Measurements | Outage to confirmed incident | Restart to resolved | Offline detected after stop |
|---|---|---|---|---|---|---|
| 1 | 848 s | 21 s | 88, all successful | 4 min 29 s | 4 min 7 s | 44 s |
| 2 | 853 s | 18 s | 141, all successful | 4 min 7 s | 4 min 25 s | 47 s |

Most of the time is waiting: about 2 minutes for the first rollups, about 4 minutes from the
outage to the confirmed incident (detector window plus confirmation time), about 4 minutes from
the restart to `resolved` (recovery and monitoring time).

### TestScenarios

Windows 11 Pro, AMD Ryzen 7 3700X, 32 GB, Docker Desktop 29.9.2, images built from the branch,
2026-12-04. Other test suites of parallel work were running on the same machine. `report.json`
has every value under `scenarios`.

| Run | Total | Blocklist: plan applied after the entry, per agent (bound 16 s) | Revocation: admin action to agent stopped | Forged answers ignored | Mass offline: stop to detection, detection to webhook | Outage: length, results per node started in it, last delivered after restart, duplicates |
|---|---|---|---|---|---|---|
| 1 | 840 s | 2.9, 5.7, 7.8, 7.9, 9.9 s (last 9.9 s) | 8.7 s, no request in 30 s after | 3 unsigned, 5 wrong key, 5 replay, 5 forged command | 46.4 s, 72 ms | 191 s, 18 to 21 (about 24 expected), 192 s, 0 of 454 rows |
| 2 | 869 s, failed | 1.5, 2.9, 3.3, 8.5, 8.8 s (last 8.8 s) | 10.2 s, no request in 30 s after | 8, 5, 5, 3 | 48 s, 348 ms | 201 s, 20 to 21, 164 s, 0 of 489 rows. Failed on the old check "every node has all 4 types": agent-e was assigned 3 (its plan had 3 tasks) and measured all 3. The check now reads the assignments |
| 3 | 814 s | 1.0, 2.0, 6.2, 9.5, 9.9 s (last 9.9 s) | 7.6 s, no request in 30 s after | 3, 3, 3, 4 | 49 s, 28 ms | 190 s, 19 to 21 (about 24 expected, 4 types assigned and measured per node), 211 s, 0 of 458 rows |

What the numbers say:

- The blocklist reaches every agent within one heartbeat interval plus the request; the spread
  is the position of each agent in its heartbeat cycle. Three of five agents had not started a
  measurement of the target since the entry; two started one 0.2 and 0.3 s after it, before the
  new plan arrived, as the bound allows.
- The outage results are queued mostly in memory: at most 8 to 19 results per agent were on disk.
  Delivery after the restart is spread over three minutes by the agents' backoff (up to 5
  minutes per attempt), not by the server.
- No second mass offline was reported when the server came back: the alarm has a cooldown of 5
  minutes (`nodes.MassOfflineCooldown`) and the one of step 11 was 3 minutes earlier.
