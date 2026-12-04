# NetPulse

NetPulse observes the Internet from many places at once. Measurement agents on volunteer and
operator machines run fixed, bounded measurements (ping, DNS, HTTP, TCP, TLS, NTP, QUIC,
traceroute) against approved public targets. A controller schedules the work, collects and checks
the results, detects anomalies, correlates them into incidents and publishes what it can support
with data on a public website. An operations center runs the installation.

The documentation starts at [`docs/README.md`](docs/README.md). The binding overview is
[`docs/architecture/overview.md`](docs/architecture/overview.md).

## Repository

| Path | Content |
|---|---|
| `protocol/` | Go module: wire protocol between agent and controller, signing, release manifests |
| `agent/` | Go module: the measurement agent `netpulse-agent` and its address guard (`internal/netguard`) |
| `backend/` | Go module: `netpulse-server`, one binary with the roles api, scheduler, ingest, intelligence, routing, discovery, notify |
| `backend/migrations/` | PostgreSQL and ClickHouse schemas, forward only |
| `apps/web` | public website (Next.js) |
| `apps/admin` | operations center (Next.js) |
| `packages/ui` | design system: tokens, components, charts |
| `packages/globe` | the 3D globe of the website |
| `packages/api-client` | typed client for the public and admin API, with the labelled demo data |
| `packages/i18n` | dictionaries and formatting, English and German |
| `infrastructure/docker` | Compose files for development databases and for a single-server installation |
| `tests/e2e`, `tests/load`, `tests/ui` | end-to-end test and scenarios of the whole system, load test, browser smoke tests of both apps |
| `docs/` | architecture, API contracts, security, operations, community guides, ADRs |

## Requirements

- Go 1.27, no cgo
- Node 24 and pnpm (the version is pinned in `package.json`)
- Docker, for the databases in development and for the test suites that need them

## Development

```bash
# Databases: PostgreSQL 18, ClickHouse, NATS JetStream on loopback ports
docker compose -p netpulse-dev -f infrastructure/docker/compose.dev.yml up -d

# Server: copy .env.example to .env, fill in the required values, point the
# NETPULSE_*_URL variables at the development databases, then
(cd backend && go run ./cmd/netpulse-server)

# Frontend
pnpm install
pnpm --filter @netpulse/web dev      # website, port 3000
pnpm --filter @netpulse/admin dev    # operations center, port 3001
```

Without a server, both apps run as a labelled demo with synthetic data:
`NEXT_PUBLIC_NETPULSE_DEMO=1 pnpm --filter @netpulse/web dev`. Every page then says that its
numbers are not measured.

## Tests

```bash
(cd protocol && go test ./...)
(cd agent && go test ./...)
(cd backend && go test ./...)
pnpm -r typecheck && pnpm -r lint && pnpm -r test
pnpm test:ui                         # browser smoke tests of both apps
```

Integration tests create their own throwaway databases (`np_test_*`) and skip themselves when no
database is reachable. Agent code for Linux (raw sockets, capabilities) is tested in a container:

```bash
docker run --rm -v "$(pwd):/src" -w /src/agent golang:1.27 go test ./...
```

The end-to-end test runs with `NETPULSE_TEST_E2E=1` (`tests/e2e/README.md`), the load test with
`NETPULSE_TEST_LOAD=1` (`tests/load/README.md`). Fuzz tests run their seeds in `go test ./...` and
nightly in `.github/workflows/fuzz.yml`. Overview of all kinds of tests: `docs/testing.md`.

## Deployment

One server with Docker Compose, or Coolify with the Dockerfiles of the three images, behind a
reverse proxy that terminates TLS and compresses. Variables, proxy examples, first start, upgrades,
backups and agent releases: [`docs/operations/deployment.md`](docs/operations/deployment.md) and
[`docs/operations/backup-restore.md`](docs/operations/backup-restore.md).

Running a node: [`docs/community/contributing-a-node.md`](docs/community/contributing-a-node.md).

## Security

The agent has no shell, loads no code and runs only its fixed measurement modules. Every target
address passes the address guard at connect time, also after DNS resolution and on every redirect.
Plans are signed by the controller, requests by the agent. Public answers never contain IP
addresses, host names, exact coordinates or owners of community nodes. Details:
[`docs/security/security-concept.md`](docs/security/security-concept.md),
[`docs/security/threat-model.md`](docs/security/threat-model.md). To stop measurements against
your own systems: [`docs/security/abuse-and-opt-out.md`](docs/security/abuse-and-opt-out.md).
To report a vulnerability: [`SECURITY.md`](SECURITY.md).
