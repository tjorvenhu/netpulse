# End-to-end test

`TestEndToEnd` starts NetPulse as real processes in Docker and walks through the whole chain:
enrollment, scheduling, measurement, storage, rollups, admin and public API, an outage that
becomes an incident and is resolved again, a node that goes offline and comes back, and the
emergency stop. Nothing in it needs the Internet once the images are built.

## Run it

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
cd tests/e2e
NETPULSE_TEST_E2E=1 go test -v -count=1 -timeout 70m -run TestEndToEnd .
```

Without `NETPULSE_TEST_E2E=1` the test skips itself, so `go test ./...` stays fast.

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
