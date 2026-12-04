# Load test

`TestLoad` starts a throwaway NetPulse stack in Docker (PostgreSQL, ClickHouse, NATS and the
server with all roles) and runs the load generator `backend/cmd/netpulse-load` against it, once per
size. It records what the generator saw (latency per request type, results accepted, rejected,
dropped) and what the server side saw (rows in ClickHouse, ingest lag, CPU and memory per
container, PostgreSQL counters, scheduler runs, server metrics). Results go to
`artifacts/<project>-<size>/result.json`.

It answers "how does this build behave with N agents on this machine". It is not a capacity
promise for another machine, and the numbers in `docs/architecture/scalability.md` say where and
how they were measured.

## Run it

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
cd tests/load
NETPULSE_TEST_LOAD=1 NETPULSE_LOAD_AGENTS=100,500,1000 go test -v -count=1 -timeout 4h -run TestLoad .
```

Without `NETPULSE_TEST_LOAD=1` the test skips itself, so `go test ./...` stays fast.

| Variable | Default | Effect |
|---|---|---|
| `NETPULSE_TEST_LOAD=1` | | run the test |
| `NETPULSE_LOAD_AGENTS` | `50` | comma-separated sizes, one fresh stack per size, in this order. A failed size skips the larger ones |
| `NETPULSE_LOAD_WARMUP` | `3m` | time after the last enrollment before the measured window opens: the scheduler assigns, the agents fetch their plans, results start to flow |
| `NETPULSE_LOAD_DURATION` | `5m` | length of the measured window |
| `NETPULSE_LOAD_DRAIN` | `2m` | time after the window for the agents to upload what they hold |
| `NETPULSE_LOAD_READERS` | `0` | anonymous readers of the public API, one request every 2 s each |
| `NETPULSE_LOAD_SSE` | `0` | open event streams (`/api/v1/stream`) |
| `NETPULSE_LOAD_ENROLL_RATE` | `20` | enrollments per second during the ramp |
| `NETPULSE_LOAD_RATE_FACTOR` | `1` | results per task and plan interval. `1` is what the plans ask for. Above 1 every task reports that many times per interval, to drive ingest harder than the built-in catalog does; the server accepts it up to its per-node budget (its plan rate times 3 plus 120 results per minute, `agentapi.Config.ResultHeadroom`, `resultBaseline`) |
| `NETPULSE_LOAD_HEARTBEAT_SEC` | server default (30) | sets `agent.heartbeat_interval_sec` (10 to 600) by SQL before the agents enroll. A shorter interval puts the heartbeat load of more nodes on the server than are simulated: 4,000 agents at 10 s send as many heartbeats as 12,000 at 30 s. Recorded in the parameters and notes of `result.json` |
| `NETPULSE_LOAD_SKIP_BUILD=1` | | use the images `netpulse-load-server:local` and `netpulse-load-generator:local` as they are |
| `NETPULSE_LOAD_KEEP=1` | | leave the stack running at the end (the log names the `down -v` command) |
| `NETPULSE_LOAD_MACHINE` | | free text about the host (CPU, memory), copied into the result |

Every size uses its own compose project `np-load-<random>` with its own volumes and removes it
with `down -v`. It never touches the development stores of `compose.dev.yml`. Two runs at the
same time do not work, because the network has a fixed subnet (`10.233.0.0/24`, the server
trusts it as a proxy).

The generator can also run on its own against any server:

```bash
cd backend
go run ./cmd/netpulse-load -url https://agent.example.org -token "$TOKEN" -agents 200 \
  -warmup 3m -duration 10m -readers 20 -sse 50 -report report.json
```

`-xff-cidr` only makes sense when the server trusts the generator as a proxy
(`NETPULSE_TRUSTED_PROXIES`). Without it all agents come from one address, and GeoIP gives all of
them the same location.

## What the generator does

Per simulated agent, like `agent/`:

1. Enrollment with the token, a fresh Ed25519 key and the proof of possession bound to the
   audience. The controller keys of the answer are pinned. Agent `i` sends
   `X-Forwarded-For` with an address in `198.18.0.0/16`, one agent per /24 in turn.
2. Heartbeats at the interval the server announces (default 30 s), the first one with
   capabilities and local limits. The agents start spread over one interval.
3. When the heartbeat names a new plan version: the signed plan, checked against the pinned key.
4. For every task of the plan, a result per interval, first run spread over the first interval.
   The result has the detail of its type with plausible values (`results.go`), 97 % successful.
5. Uploads as signed gzip batches of at most 2,000 results at the flush interval the server
   announces (default 20 s). A failed upload keeps the results, waits for `retry_after_sec` or
   15 s, and the buffer drops the oldest results beyond 10,000. `backoff_ms` is honoured.

Readers ask for `/api/v1/overview`, `/globe`, `/incidents`, `/status`, `/services` and
`/countries` in turn, each reader with its own address in `198.19.0.0/16`. Streams hold
`/api/v1/stream` open and reconnect after the `retry:` hint.

The simulated agents measure nothing. A run says nothing about the agent's own resource use.

## Setup of the stack

- Server image from `backend/Dockerfile` (`netpulse-load-server:local`), generator image from
  `tests/load/Dockerfile`. The generator runs in the same Docker network as the server, so the
  port forwarding of Docker Desktop is not on the measured path. The generator shares the CPUs
  of the Docker VM with the server and the stores.
- No CPU or memory limits.
- Server settings at their defaults, the built-in catalog and plans as on a fresh install. All
  external feeds off. The only setup by SQL is the enrollment token (a platform token that
  approves its nodes, so the nodes are trusted).
- GeoIP: a fixed table written by the test, one entry per /24 of `198.18.0.0/16`: 256 networks
  (AS64600 to AS64855) over 24 cities in 22 countries.

## What is checked

The test does not fail on slow numbers. It fails when the stack is wrong:

- an agent could not enroll,
- the server rejected a generated result (the generator must produce valid results),
- ClickHouse holds fewer rows than the API accepted after ingest drained (loss),
- ClickHouse holds a result ID twice (duplicates).

## Result

`result.json` holds the generator report (`generator`), the server side (`server`) and a summary
line (`notes`). The fields:

| Field | Meaning |
|---|---|
| `generator.agents` | enrolled, with tasks, tasks in total, expected results per second from the plans |
| `generator.endpoints` | per request type: requests in the window, rate, p50, p95, p99, max in ms, status codes (0: transport error or an answer whose signature did not verify) |
| `generator.window`, `generator.total` | generated, accepted, duplicates, rejected, dropped, uploads, failed uploads, heartbeats, plan fetches |
| `server.window_rows_per_sec` | rows stored in ClickHouse per second whose `received_at` lies in the window |
| `server.ingest_lag_ms_p50_p95_p99` | `processed_at - received_at` of those rows |
| `server.containers` | mean and max CPU (percent of one core) and max memory per container in the window, from `docker stats` every 5 s |
| `server.scheduler_runs` | every scheduler run with its duration and number of assignments |
| `server.pg_*` | counters of PostgreSQL, among them the updates of `nodes` (bottleneck 1) |
| `server.metrics_mid`, `server.metrics_end` | backlog gauges, memory, CPU seconds and goroutines of the server |

## Measured runs

See the stage table in `docs/architecture/scalability.md`, section "Load tests".
