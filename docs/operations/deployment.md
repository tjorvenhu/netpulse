# Deployment

How to run a NetPulse installation on one server: with Docker Compose, or with Coolify and
Dockerfiles, behind a reverse proxy of your choice.

State of the pieces:

| Piece | State |
|---|---|
| `backend/Dockerfile`, `infrastructure/docker/compose.yml` (server, stores, web, admin), `.env.example` | exist |
| `apps/web/Dockerfile`, `apps/admin/Dockerfile` | exist. Built for amd64 (web also for arm64), and the whole Compose stack started with them: all six services healthy, `/api/v1/meta` answered through web |
| Agent image | `agent/Dockerfile`. The release workflow publishes it as `ghcr.io/<owner>/netpulse-agent` |
| Install script | generated and served by the server: `GET /install.sh` (Linux), `GET /install.ps1` (Windows) and `GET /install/manifest.json` (`backend/internal/installer`). See `../community/contributing-a-node.md` |
| Release workflow | `.github/workflows/release.yml`. Needs the GitHub environment `release` with the secret `NETPULSE_RELEASE_SIGNING_KEY`, which the operator of the repository creates (see "Agent releases") |

Where this document and the files disagree, the files are right. `.env.example` is the
authoritative list of variables.

The reverse proxy examples were written from the documentation of each proxy. The HAProxy
example passed `haproxy -c` (version 3.2) and the Caddy example passed `caddy validate`
(image `caddy:2-alpine`). That checks syntax only. None of the examples was run against a
NetPulse stack, and the Traefik labels were not loaded into a Traefik instance. Run the three
checks in "Verify the proxy" after setting one up.

## What runs

| Service | Image | Port inside | State on disk | Public |
|---|---|---|---|---|
| `server` | built from `backend/Dockerfile` | 8080 | none | through the proxy only |
| `web` | built from `apps/web/Dockerfile` (Next.js, standalone output) | 3000 | none | through the proxy only |
| `admin` | built from `apps/admin/Dockerfile` | 3001 | none | through the proxy only, ideally restricted |
| `postgres` | `postgres:18-alpine` | 5432 | volume `pgdata` at `/var/lib/postgresql` | never |
| `clickhouse` | `clickhouse/clickhouse-server:26.8-alpine` | 9000 native, 8123 HTTP | volume `chdata` at `/var/lib/clickhouse` | never |
| `nats` | `nats:2.15-alpine` with JetStream | 4222, monitoring 8222 | volume `natsdata` at `/data` | never |

The server is one binary. Which parts run in a process is set with `NETPULSE_ROLES`. On one
server leave it at `all`.

## Requirements

All numbers in this section are estimates. The only measurements so far are local load tests on
one developer machine (`../architecture/scalability.md`, section "Load tests"): up to 2,000
simulated nodes with the built-in catalog on one host, no component saturated, ClickHouse the
largest container at under 700 MiB. They cover the node count, not the results volume of a large
catalog. Treat the table as a starting point and watch the real usage.

| Network size | CPU | Memory | Disk | Note |
|---|---|---|---|---|
| Trial, up to about 10 nodes | 2 cores | 4 GB | 40 GB SSD | everything on one host |
| Up to about 100 nodes | 4 cores | 8 GB | 100 GB SSD | everything on one host |
| Up to about 1,000 nodes | 8 cores or more | 32 GB or more | 500 GB SSD or more | split roles and stores over hosts, see `../architecture/scalability.md` |

- ClickHouse uses most of the memory and disk. The storage formulas are in
  `../architecture/data-retention.md`.
- Disk for NATS: the result stream is limited to 2 GiB by default
  (`NETPULSE_RESULTS_STREAM_MAX_MB`). NATS gives JetStream 75 % of the disk space that is free
  when it starts, and the server reserves the full limits of its streams (about 3 GiB together).
  With less free space the server stops at start with `insufficient storage resources
  available`. Free disk space (old Docker images and build cache are the usual cause:
  `docker system df`) or lower `NETPULSE_RESULTS_STREAM_MAX_MB`, 512 is enough for a small
  network.
- ClickHouse keeps its own diagnostic tables (`system.*_log`) for a few days only and does not
  write the profiling ones (`infrastructure/docker/clickhouse/system-logs.xml`). After the
  first start with this file ClickHouse renames the older tables to `<name>_0`. They are no
  longer written and can be dropped:

  ```bash
  netpulse exec clickhouse sh -c 'clickhouse-client --user netpulse --password "$CLICKHOUSE_PASSWORD"'
  ```

  ```sql
  SELECT name FROM system.tables WHERE database = 'system' AND (match(name, '_log_[0-9]+$')
    OR name IN ('trace_log', 'metric_log', 'asynchronous_metric_log', 'processors_profile_log',
                'query_views_log', 'query_metric_log', 'latency_log'));
  -- for each name listed:
  DROP TABLE system.<name>;
  ```
- Software: Docker with the Compose plugin, or Coolify. A reverse proxy that terminates TLS.
- The clock of the server must be synchronized. Agent requests more than 90 seconds off are
  rejected.
- Outbound access from the server: HTTPS to the data sources that are enabled, and a WebSocket
  to RIS Live when the `routing` role runs.
- DNS names and certificates for the public hosts.

## Domains

The server answers on one port for three audiences. The applications answer on their own
ports.

| Path | Goes to | Audience |
|---|---|---|
| `/agent/v1/*` | `server:8080` | agents |
| `/api/v1/*` | `server:8080` | the website, API users |
| `/api/admin/v1/*` | `server:8080` | the operations center |
| `/install.sh`, `/install.ps1`, `/install/manifest.json` | `server:8080` | people who install an agent |
| `/healthz`, `/readyz`, `/metrics` | `server:8080` | monitoring. Do not route them publicly |
| everything else on the public host | `web:3000` | visitors |
| everything else on the admin host | `admin:3001` | staff |

Both applications forward `/api/*` to the server themselves
(`NETPULSE_API_INTERNAL_URL`). A proxy can therefore send a whole host to an application and
it works. Routing `/api/*` straight to the server is better: event streams then do not pass
through Node.js.

### Four hosts

| Host (example) | Variable | Proxy rule |
|---|---|---|
| `netpulse.example.org` | `NETPULSE_PUBLIC_URL` | `/api/v1/` to `server`, the rest to `web` |
| `admin.netpulse.example.org` | `NETPULSE_ADMIN_URL` | `/api/` to `server`, the rest to `admin` |
| `api.netpulse.example.org` | `NETPULSE_API_URL` | `/api/v1/` and `/install/` to `server`. Nothing else |
| `agents.netpulse.example.org` | `NETPULSE_AGENT_URL` | `/agent/`, `/install.sh`, `/install.ps1` and `/install/` to `server`. Nothing else |

This is the recommended layout. Agents get their own host, so that it can move to another
address later without touching the website, and so that the admin API is not reachable through
it.

Two things to know about the agent host:

- The install script. The website shows `<NETPULSE_AGENT_URL>/install.sh` as the download
  (`install_script_url` in `GET /api/v1/meta`). The script itself fetches
  `<NETPULSE_API_URL>/install/manifest.json`. Both are served by the server
  (`backend/internal/installer`), so the agent host needs `/install.sh`, `/install.ps1` and `/install/`, and the
  API host (or the public host, when `NETPULSE_API_URL` is not set) needs `/install/`. The
  proxy examples below include these paths.
- The agent puts a link into the User-Agent of its HTTP measurements. Its default is
  `<NETPULSE_AGENT_URL>/about/measurements`, built from the controller address it was
  configured with. The page lives on the public website. With a separate agent host, either
  redirect `/about/measurements` on the agent host to
  `<NETPULSE_PUBLIC_URL>/about/measurements`, or have the installer set `NETPULSE_INFO_URL` in
  the agent configuration. Otherwise the link that explains the traffic to the people who
  receive it leads nowhere.

### One host

| Host | Variables | Proxy rule |
|---|---|---|
| `netpulse.example.org` | `NETPULSE_PUBLIC_URL`, `NETPULSE_AGENT_URL` and `NETPULSE_API_URL` all set to it | `/agent/`, `/api/v1/`, `/install.sh`, `/install.ps1` and `/install/` to `server`, the rest to `web` |

The operations center still needs an origin of its own: a second host name, or the same name on
another port that only staff can reach. Serving it under a path of the public host would need a
build of the admin application with a path prefix, which is not provided.

Three rules that hold in every layout:

1. **`NETPULSE_AGENT_URL` is permanent.** Its host name is part of what an agent signs when it
   enrolls, and every installed agent has it in its configuration. Choose it once.
2. **Never rewrite agent requests.** The agent signs method, path, query and the body as sent.
   A proxy that strips a prefix, changes the path, or decompresses and recompresses the body
   breaks every request. Forward `/agent/` unchanged.
3. **Never rewrite agent answers.** The controller signs status, body and the headers
   `X-NP-Response-Timestamp` and `X-NP-Response-Signature` of every answer under `/agent/`.
   The agent ignores an answer that the proxy changed or produced itself, such as an error
   page, and retries. Pass these headers through and leave the body alone.

## Environment variables

`.env.example` in the repository root documents every variable of the server with its default.
The table lists them by purpose. Values are set in `.env` for Compose and in the service
settings for Coolify. Never commit a filled `.env`.

### Required

| Variable | Meaning |
|---|---|
| `NETPULSE_PUBLIC_URL` | origin of the public website. Claim links point here |
| `NETPULSE_AGENT_URL` | origin agents connect to. See the rules above |
| `NETPULSE_SECRET_KEY` | 32 random bytes in base64: `openssl rand -base64 32`. Seals secrets in the database, among them the key that signs plans. Keep a copy outside the server. With another key the server does not start |
| `NETPULSE_SECRET_KEY_PREVIOUS` | optional, only during a rotation: former secret keys, comma separated. They open stored values and never seal. `secret-key-rotation.md` |
| `NETPULSE_SHARED_STATE` | `memory` (default) or `nats`. With `nats`, request nonces and rate limits are shared by all server processes. Set it when more than one process runs the role `api` |
| `NETPULSE_MIGRATIONS_ACCEPT_CHANGED` | emergency only: comma-separated migration files (`postgres/0003_x.sql`) whose changed checksum the server accepts at start. ADR 0012 |
| `POSTGRES_PASSWORD`, `CLICKHOUSE_PASSWORD` | Compose only: passwords of the two databases. Letters and digits, because they become part of URLs: `openssl rand -hex 24` |
| `NETPULSE_DATABASE_URL`, `NETPULSE_CLICKHOUSE_URL`, `NETPULSE_NATS_URL` | required when the server runs outside the Compose stack. Inside it they are built from the passwords |

### Identity

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_BRAND_NAME` | `NetPulse` | name in the interface, in mails and in the agent |
| `NETPULSE_ADMIN_URL` | empty | origin of the operations center. Needed for the origin check of admin requests |
| `NETPULSE_API_URL` | the public URL | public base of the API |
| `NETPULSE_AGENT_IMAGE`, `NETPULSE_REPOSITORY_URL` | empty | shown in install instructions |

### Server

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_LISTEN` | `:8080` | listen address inside the container |
| `NETPULSE_HTTP_BIND` | `127.0.0.1:8080` | Compose only: address on the host |
| `NETPULSE_ROLES` | `all` | `api`, `scheduler`, `ingest`, `intelligence`, `routing`, `discovery`, `notify`; `throughput` only when named, as in `all,throughput` |
| `NETPULSE_THROUGHPUT_TOKEN_KEY` | derived from the secret key | 32 bytes, base64. Signs the tokens agents present to the throughput endpoint. A separate throughput host gets this key instead of the secret key. `../architecture/throughput.md` |
| `NETPULSE_THROUGHPUT_MAX_STREAMS` | `16` | transfers at once in one throughput process |
| `NETPULSE_THROUGHPUT_NODE_MB_DAY` | `1024` | MiB one node may move through one throughput process per UTC day |
| `NETPULSE_TRUSTED_PROXIES` | empty | networks of the reverse proxies and of the Docker network of the stack. See "Client address" |
| `NETPULSE_PUBLIC_RATE_PER_MIN` | `600` | requests per minute of one client address to the public API without an API key, 10 to 100000. The pages the website renders count for the visitor. A value out of range stops the start |
| `NETPULSE_PUBLIC_ENROLLMENT` | `false` | whether nodes may enroll without a token. The runtime setting `enrollment.public_enabled` overrides it |
| `NETPULSE_DEMO_MODE` | `false` | allows labelled demo data. Never in production |
| `NETPULSE_DB_MAX_CONNS` | `20` | PostgreSQL pool size per process |
| `NETPULSE_NATS_PREFIX` | empty | when several installations share one NATS server |
| `NETPULSE_RELEASE_KEY` | empty | public release keys, base64, comma separated. Agent releases are offered, listed by the installer and accepted by the admin API only with artifacts signed by one of them. Empty: no release is offered. See "Agent releases" |

### Observability

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_LOG_LEVEL` | `info` | logs are JSON lines on standard output |
| `NETPULSE_METRICS_TOKEN` | empty | bearer token for `/metrics` from outside loopback and proxy networks |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | empty | OTLP over HTTP endpoint for traces. Empty switches tracing off |

### Tuning

Enrollment limits (`NETPULSE_ENROLL_*`), node state (`NETPULSE_NODE_*`) and the result pipeline
(`NETPULSE_INGEST_*`, `NETPULSE_RESULTS_STREAM_MAX_MB`) have working defaults. They are
explained in `.env.example`. Do not change them before `monitoring.md` gives a reason.

### External sources

These four values can also be set in the operations center (Discovery, column Credentials, needs
`settings.write`). A value saved there wins over the variable; the variable stays the fallback and
counts again once the stored value is removed. Stored secrets are sealed with
`NETPULSE_SECRET_KEY` (table `source_credentials`) and never shown again; the page shows where the
value comes from and at most its last four characters. Both paths take effect at the next run of
the source, without a restart.

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_CLOUDFLARE_RADAR_TOKEN` | empty | API token for the source `cloudflare_radar` (permission Account, Radar, Read). Without it the source does not run. Setting it in the operations center starts a sync of the enabled source at once |
| `NETPULSE_PEERINGDB_API_KEY` | empty | optional key for the source `peeringdb`, raises the request limit |
| `NETPULSE_HETZNER_API_TOKEN` | empty | optional read-only Cloud API token. Enables the Hetzner part of `cloud_regions` |
| `NETPULSE_ROUTEVIEWS_COLLECTORS` | empty | RouteViews collectors for the routing role, comma separated. Empty or `off`: the archive reader is off. The routing role reads the list again before every poll, so a change needs no restart |

Details per source: `../data-sources.md`.

### Applications

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_API_INTERNAL_URL` | `http://server:8080` in the images, `http://127.0.0.1:8080` outside of them | where the application server reaches the API. Read per request at run time. The build argument of the same name only sets the fallback in the route table of `next.config.ts` |
| `NETPULSE_PUBLIC_URL`, `NETPULSE_ADMIN_URL`, `NETPULSE_API_URL`, `NETPULSE_BRAND_NAME` | | same values as for the server. Compose passes `NETPULSE_PUBLIC_URL` as `NETPULSE_API_URL` when that is empty |
| `NETPULSE_DEFAULT_LOCALE` | `en` | `en` or `de` |
| `NETPULSE_SECURITY_CONTACT` | unset | website only: where people report security problems with this installation, for `/.well-known/security.txt` (RFC 9116). E-mail addresses or `mailto:`, `https:` or `tel:` URIs, comma separated. Unset or invalid: the file does not exist (404) |
| `NETPULSE_SECURITY_POLICY_URL` | unset | website only: `https` URL of your disclosure policy, the `Policy` field of `security.txt` |
| `NETPULSE_WEB_BIND`, `NETPULSE_ADMIN_BIND` | `127.0.0.1:3000`, `127.0.0.1:3001` | Compose only: addresses on the host |
| `NETPULSE_SERVER_IMAGE`, `NETPULSE_WEB_IMAGE`, `NETPULSE_ADMIN_IMAGE` | `netpulse-*:local` | Compose only: image names. Set them to the published images to run without building |
| `NEXT_PUBLIC_NETPULSE_DEMO` | unset | `1` builds an application that shows fixtures and labels them. Build argument only, a running container ignores it. Never in production |

The application containers get only these variables. Compose does not hand them the `.env`
file, so the secrets of the server stay out of them.

### Application images

`apps/web/Dockerfile` and `apps/admin/Dockerfile` build from the repository root as context:

```bash
docker build -f apps/web/Dockerfile -t netpulse-web .
docker build -f apps/admin/Dockerfile -t netpulse-admin .
```

| Property | Value |
|---|---|
| Base | `gcr.io/distroless/nodejs24-debian12:nonroot`: Node.js without shell, package manager, `curl` or `wget` |
| User | `nonroot` (65532). Code and dependencies belong to root and are read only for it. Only `.next` belongs to the user, for the cache of Next.js |
| Port | web 3000, admin 3001 (`PORT`). Listens on all interfaces (`HOSTNAME=0.0.0.0`) |
| Health check | in the Dockerfile: Node.js asks its own `/healthz` |
| Compression | off (`compress: false`). The proxy compresses |
| Platforms | `linux/amd64`, `linux/arm64`. Native modules are built on the target platform |
| Size | about 260 MB unpacked (65 MB compressed), of which about 215 MB is the base image and 45 MB the application |

Build arguments: `NEXT_PUBLIC_NETPULSE_DEMO` and `NETPULSE_API_INTERNAL_URL` (see above). The
images published by the release workflow are built without the demo.

Compose runs both with a read-only root file system, a `tmpfs` at `.next/cache`, no
capabilities and `no-new-privileges`.

## Install script

`infrastructure/install-server.sh` does the steps of the next section with the published images:
it fetches the repository to `/opt/netpulse`, asks for the domain, the first administrator, where
the reverse proxy runs and the mail server, generates the secrets, adds the ClickHouse backup
disk, starts the stack, waits until every service is healthy and prints the proxy routes and the
one-time password. When a service does not start it prints the end of its log, where the server
names the wrong variable. Running it again updates the installation and keeps `.env` and its
secrets; `--reconfigure` asks the questions again. It installs the command `netpulse`
(`netpulse ps`, `netpulse logs server`), which runs `docker compose` with the right files. On a
host with systemd it also installs the host updater, which lets the operations center update the
stack ("Updates"); `--no-updater` leaves it out.

```bash
curl -fsSLO https://raw.githubusercontent.com/tjorvenhu/netpulse/build/v1/infrastructure/install-server.sh
sudo bash install-server.sh --lang de
```

A private fork needs GitHub tokens; the script asks for them when an anonymous download is
refused.

The options and the environment variables for an unattended run are in the head of the script.

## Docker Compose on one server

1. Install Docker with the Compose plugin. Clone the repository.

2. Create the configuration.

   ```bash
   cp .env.example .env
   chmod 600 .env
   ```

   Fill in `NETPULSE_PUBLIC_URL`, `NETPULSE_AGENT_URL`, `NETPULSE_ADMIN_URL`, and generate the
   three secrets:

   ```bash
   openssl rand -base64 32   # NETPULSE_SECRET_KEY
   openssl rand -hex 24      # POSTGRES_PASSWORD
   openssl rand -hex 24      # CLICKHOUSE_PASSWORD
   ```

   Store `NETPULSE_SECRET_KEY` in a password manager now. It is not part of any backup.

3. Add the ClickHouse backup disk, so that `scripts/backup.sh` works. The steps are in
   `backup-restore.md`. Doing it now avoids a restart later.

4. Start the stack from the repository root.

   ```bash
   docker compose --env-file .env -f infrastructure/docker/compose.yml up -d --build
   ```

   The project is called `netpulse`. The server is published on `127.0.0.1:8080`, web on
   `127.0.0.1:3000` and admin on `127.0.0.1:3001`. The stores have no host ports. Web and admin
   start once the server reports healthy.

5. Wait until the server is ready.

   ```bash
   curl -s http://127.0.0.1:8080/readyz
   ```

   The answer is JSON with a status and one entry per check. Status code 503 means not ready.
   On the first start the server applies all migrations to both databases before it listens.

6. Put the reverse proxy in front (next section) and set `NETPULSE_TRUSTED_PROXIES` to its
   network. Restart the server after changing `.env`:

   ```bash
   docker compose --env-file .env -f infrastructure/docker/compose.yml up -d
   ```

7. Create the first administrator ("First start").

8. Set up backups and test one restore (`backup-restore.md`). Connect monitoring
   (`monitoring.md`). Go through the checklist in `../security/security-concept.md`.

The development file `infrastructure/docker/compose.dev.yml` is something else: it starts only
the stores, on fixed host ports with fixed development passwords. Never use it for a public
installation.

## Built-in node

The stack contains a measurement node: the compose service `agent`, image
`NETPULSE_AGENT_IMAGE` (the install script sets the published `netpulse-agent` of the same
version). It measures from the server host from the first start on, so a new installation has
data before the first external node is enrolled.

How it is wired:

- It talks to the server over the compose network `localnode`, which only `server` and `agent`
  join, at `http://server:8081`. That is a second listener of the server
  (`NETPULSE_AGENT_INTERNAL_LISTEN`, set to `:8081` by the compose file). It serves the agent API
  and nothing else, has no host port and does not pass through the reverse proxy.
- It signs its requests for the public agent host (`NETPULSE_CONTROLLER_AUDIENCE` set to
  `NETPULSE_AGENT_URL`), the same audience as every other agent. The server keeps one audience.
- It enrolls with `NETPULSE_LOCAL_NODE_TOKEN`. The server keeps only the hash, as the token
  "Built-in node" (ownership platform, approved at once, not an anchor, tag `built-in`). That
  token is accepted on the internal listener only and admits one active node at a time.
- Its location and network come from the public address of the host. The server asks RIPEstat
  (`whats-my-ip`) and keeps the answer for six hours, or takes `NETPULSE_AGENT_INTERNAL_PUBLIC_IP`.
  The address and exact coordinates are never published, as for every node.
- The container runs read only as user 65532, with all capabilities dropped except `NET_RAW`,
  256 MB of memory and half a CPU. Its identity lives in the volume `agentdata`.

The install script generates the token, starts the service and prints the name the node
enrolled under. Without the script, generate the token yourself:

```bash
echo "NETPULSE_LOCAL_NODE_TOKEN=$(openssl rand -hex 32)" >> .env
```

| Task | What to do |
|---|---|
| Switch it off | `NETPULSE_LOCAL_NODE=0` in `.env`, then `netpulse up -d`. The container is removed; the node goes offline in the operations center. Retire it there if it should not come back. |
| Switch it on again | Remove the line or set `1`, then `netpulse up -d`. |
| Measurement profile | `NETPULSE_LOCAL_NODE_PROFILE` (default `balanced`). |
| Token revoked in the operations center | It stays revoked, also across restarts. For a new one remove `NETPULSE_LOCAL_NODE_TOKEN` from `.env` and run the install script again: the server revokes the old token and stores the new one. |
| Node retired or revoked in the operations center | The agent stays idle with that identity. For a new node: `netpulse rm -sf agent`, `docker volume rm netpulse_agentdata`, `netpulse up -d`. |
| Volume `agentdata` lost | The agent creates a new key and is refused with 409 while the old node is active. Retire the old node in the operations center; the agent enrolls on its next attempt. |

Limits:

- The location is that of the address the host uses to reach RIPEstat. On a host with several
  uplinks, or behind NAT with a different exit for other traffic, set
  `NETPULSE_AGENT_INTERNAL_PUBLIC_IP`. With `NETPULSE_RIPESTAT_MODE=off` and no fixed address
  the node has no location and is named `XX-UNK-UNK-…`.
- On a new installation the node often enrolls before the location databases are downloaded.
  The server looks up its location again every five minutes until it is known. The name
  (`XX-UNK-UNK-…`) follows after the usual rename delay of six hours.
- The compose network has IPv4 only, so the node measures over IPv4.
- The agent logs once after enrolling that the enrollment token is no longer needed. For the
  built-in node ignore it: the token stays in `.env` so the node can enroll again after a lost
  volume.
- It shares the host with the controller. An outage of the host takes both away, so it is not
  an anchor and says nothing about reachability of the host from outside.

## Reverse proxy

Requirements, whatever the proxy:

| Requirement | Why |
|---|---|
| TLS for every public host, HTTP redirected to HTTPS | the session cookie is `Secure`, and agents refuse plain HTTP |
| `/agent/` forwarded unchanged | request signatures |
| Request bodies up to 4 MiB on `/agent/v1/results` | result batches |
| No buffering of responses with `Content-Type: text/event-stream` | `GET /api/v1/stream` and `GET /api/admin/v1/stream` are server-sent events |
| No idle timeout shorter than the heartbeat of the stream | the stream sends a `heartbeat` event regularly. A proxy that cuts connections after a few seconds of silence breaks it |
| `text/event-stream` excluded from compression, or compression that flushes per event | a compressor that waits for a full buffer delays events |
| Compression for everything else done by the proxy | the applications do not compress |
| `X-Forwarded-For` set by the proxy, and the proxy's network named in `NETPULSE_TRUSTED_PROXIES` | rate limits and node addresses need the real client address |

### Client address

The server learns the public address of a node from the connection. Behind a proxy that is the
proxy's address, unless the server believes `X-Forwarded-For`. It believes the header only when
the direct peer is inside `NETPULSE_TRUSTED_PROXIES`.

Requests that pass through the website or the operations center (their `/api` rewrite, used
when the proxy sends a whole host to an application) reach the server from the Docker network
of the stack. Name that network as well, otherwise those requests carry the container's address
(`docker network inspect netpulse_default` shows the subnet; `infrastructure/install-server.sh`
adds it by itself).

| Setting | Effect |
|---|---|
| empty, behind a proxy | every node and every visitor appears to come from the proxy. All nodes share one enrollment limit, and all nodes get the proxy's location |
| the proxy's network, for example `172.18.0.0/16` | correct |
| too wide, for example `0.0.0.0/0` | anyone can claim any address with a header. Rate limits and node locations can be faked |

Find the network of a Docker based proxy with `docker network inspect <network>` and use the
subnet shown there. If another proxy or a load balancer sits in front of yours, your proxy must
in turn be told to trust that one, otherwise it overwrites the header with the load balancer's
address.

### Traefik

Labels for the Compose services, for Traefik v3 with the Docker provider. `websecure` is the
HTTPS entry point and `le` the certificate resolver of your Traefik. Replace both names with
yours.

```yaml
services:
  server:
    labels:
      - traefik.enable=true
      - traefik.http.services.np-server.loadbalancer.server.port=8080
      # agents
      - traefik.http.routers.np-agents.rule=Host(`agents.netpulse.example.org`) && (PathPrefix(`/agent/`) || Path(`/install.sh`) || Path(`/install.ps1`) || PathPrefix(`/install/`))
      - traefik.http.routers.np-agents.entrypoints=websecure
      - traefik.http.routers.np-agents.tls.certresolver=le
      - traefik.http.routers.np-agents.service=np-server
      # public API on its own host
      - traefik.http.routers.np-api.rule=Host(`api.netpulse.example.org`) && (PathPrefix(`/api/v1/`) || PathPrefix(`/install/`))
      - traefik.http.routers.np-api.entrypoints=websecure
      - traefik.http.routers.np-api.tls.certresolver=le
      - traefik.http.routers.np-api.service=np-server
      # API of the website, straight to the server
      - traefik.http.routers.np-web-api.rule=Host(`netpulse.example.org`) && PathPrefix(`/api/v1/`)
      - traefik.http.routers.np-web-api.entrypoints=websecure
      - traefik.http.routers.np-web-api.tls.certresolver=le
      - traefik.http.routers.np-web-api.service=np-server
      # API of the operations center
      - traefik.http.routers.np-admin-api.rule=Host(`admin.netpulse.example.org`) && PathPrefix(`/api/`)
      - traefik.http.routers.np-admin-api.entrypoints=websecure
      - traefik.http.routers.np-admin-api.tls.certresolver=le
      - traefik.http.routers.np-admin-api.service=np-server

  web:
    labels:
      - traefik.enable=true
      - traefik.http.services.np-web.loadbalancer.server.port=3000
      - traefik.http.routers.np-web.rule=Host(`netpulse.example.org`)
      - traefik.http.routers.np-web.entrypoints=websecure
      - traefik.http.routers.np-web.tls.certresolver=le
      - traefik.http.routers.np-web.service=np-web

  admin:
    labels:
      - traefik.enable=true
      - traefik.http.services.np-admin.loadbalancer.server.port=3001
      - traefik.http.routers.np-admin.rule=Host(`admin.netpulse.example.org`)
      - traefik.http.routers.np-admin.entrypoints=websecure
      - traefik.http.routers.np-admin.tls.certresolver=le
      - traefik.http.routers.np-admin.service=np-admin
```

Notes:

- A rule with a path is longer than a rule with a host only, and Traefik gives longer rules
  priority by default. `/api/v1/` on the public host therefore goes to the server and the rest
  to `web`.
- The services must share a Docker network with Traefik. With the server reached through
  Traefik, remove the `ports` entry of the server or leave it on loopback.
- Server-sent events: Traefik forwards streaming responses as they arrive. The default write
  timeout of an entry point is 0, which means none. If you set
  `respondingTimeouts.writeTimeout` on the entry point, it also limits how long a stream can
  live.
- If you add the `compress` middleware, set `excludedContentTypes=text/event-stream` on it.
- If Traefik itself is behind a load balancer, set `forwardedHeaders.trustedIPs` on the entry
  point to the load balancer's addresses.

### HAProxy

```haproxy
defaults
    mode http
    option forwardfor
    timeout connect 5s
    timeout client  120s
    timeout server  120s

frontend web
    bind :80
    bind :443 ssl crt /etc/haproxy/certs/
    http-request redirect scheme https unless { ssl_fc }

    acl host_public hdr(host) -i netpulse.example.org
    acl host_admin  hdr(host) -i admin.netpulse.example.org
    acl host_api    hdr(host) -i api.netpulse.example.org
    acl host_agents hdr(host) -i agents.netpulse.example.org
    acl path_agent  path_beg /agent/
    acl path_api_v1 path_beg /api/v1/
    acl path_api    path_beg /api/
    acl path_install path /install.sh
    acl path_install path /install.ps1
    acl path_install path_beg /install/

    use_backend np_server if host_agents path_agent
    use_backend np_server if host_agents path_install
    use_backend np_server if host_api path_api_v1
    use_backend np_server if host_api path_install
    use_backend np_server if host_public path_api_v1
    use_backend np_server if host_admin path_api
    use_backend np_web    if host_public
    use_backend np_admin  if host_admin
    default_backend np_reject

backend np_server
    server s1 127.0.0.1:8080 check

backend np_web
    server w1 127.0.0.1:3000 check

backend np_admin
    server a1 127.0.0.1:3001 check

backend np_reject
    http-request deny deny_status 404
```

Notes:

- A server-sent event stream is an ordinary HTTP response for HAProxy. `timeout server` is the
  longest silence from the server it accepts, and `timeout client` the longest silence toward
  the client. Both must be longer than the interval of the stream's heartbeat events.
  `timeout tunnel` does not apply: it is for upgraded connections such as WebSocket.
- `option forwardfor` adds `X-Forwarded-For`. Set `NETPULSE_TRUSTED_PROXIES` to the address
  HAProxy connects from: `127.0.0.1` when it runs on the same host as in this example.
- Whether a given HAProxy setup needs a setting against response buffering was not verified
  here. Use the stream check below. If compression is enabled, exclude `text/event-stream` by
  listing only the types you want in `compression type`.
- The health check of the example is a TCP check. For an HTTP check use `option httpchk GET
  /readyz` in the server backend.

### Caddy

```caddyfile
{
    servers {
        # Only when Caddy itself is behind another proxy or load balancer:
        # trusted_proxies static 203.0.113.10/32
    }
}

netpulse.example.org {
    encode zstd gzip
    handle /api/v1/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        reverse_proxy 127.0.0.1:3000
    }
}

admin.netpulse.example.org {
    encode zstd gzip
    handle /api/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        reverse_proxy 127.0.0.1:3001
    }
}

api.netpulse.example.org {
    handle /api/v1/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle /install/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        respond 404
    }
}

agents.netpulse.example.org {
    handle /agent/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle /install.sh {
        reverse_proxy 127.0.0.1:8080
    }
    handle /install.ps1 {
        reverse_proxy 127.0.0.1:8080
    }
    handle /install/* {
        reverse_proxy 127.0.0.1:8080
    }
    handle {
        respond 404
    }
}
```

Notes:

- Caddy obtains certificates by itself and redirects HTTP to HTTPS.
- `reverse_proxy` sets `X-Forwarded-For`. Responses with `Content-Type: text/event-stream` are
  flushed immediately without any setting, and the proxy has no read or write timeout toward
  the backend by default. `flush_interval -1` forces immediate flushing if a setup needs it.
- `handle` does not change the path. Do not use `handle_path` for `/agent/`: it strips the
  prefix.
- `encode` is left off for the agent and API hosts on purpose. On the hosts where it is on,
  check the event stream with the command below.

### Security headers

What the applications and the server send by themselves:

| Header | Website and operations center | Server (every response) |
|---|---|---|
| `Content-Security-Policy` | per page, with a nonce per request, `frame-ancestors 'none'`, `object-src 'none'`, `form-action 'self'` (`packages/api-client/src/security.ts`) | `default-src 'none'; frame-ancestors 'none'` |
| `X-Frame-Options` | `DENY` | `DENY` |
| `X-Content-Type-Options` | `nosniff` | `nosniff` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | `no-referrer` |
| `Permissions-Policy` | camera, microphone, location, sensors, payment, USB, HID, serial, MIDI, screen capture, XR and Topics switched off | none (no HTML) |
| `Cross-Origin-Opener-Policy`, `Cross-Origin-Resource-Policy` | `same-origin` | none |
| `Strict-Transport-Security` | none | `max-age=31536000; includeSubDomains` |
| `X-Robots-Tag`, `Cache-Control` | operations center only: `noindex, nofollow`, `private, no-store` | |

HSTS belongs to the proxy, because only the proxy knows that the host is served over TLS. Set
it for every public host. Use the same value the server sends on API responses, so all
responses of a host agree:

```yaml
# Traefik: one middleware, added to every router of the example above
- traefik.http.middlewares.np-hsts.headers.stsSeconds=31536000
- traefik.http.middlewares.np-hsts.headers.stsIncludeSubdomains=true
- traefik.http.routers.np-web.middlewares=np-hsts
```

```haproxy
# HAProxy: in frontend web
http-response set-header Strict-Transport-Security "max-age=31536000; includeSubDomains" if { ssl_fc }
```

```caddyfile
# Caddy: in every site block
header Strict-Transport-Security "max-age=31536000; includeSubDomains"
```

`includeSubDomains` makes browsers use HTTPS for every host below the public one, among them
`admin.` and `agents.` in the four host layout. Leave it out if another host below your domain
still serves plain HTTP. Add `preload` only if you mean to submit the domain to the browsers'
preload list.

### Verify the proxy

Run these checks from outside after every proxy change.

```bash
# 1. Agents: the path arrives unchanged. Expect a JSON error with a code, not a proxy page,
#    and the headers X-NP-Response-Timestamp and X-NP-Response-Signature.
curl -si https://agents.netpulse.example.org/agent/v1/controller-keys | head -n 20

# 2. Stream: events arrive one by one, not in a block after a long wait.
curl -sN https://netpulse.example.org/api/v1/stream | head -n 10

# 3. Client address: sign in to the operations center and open your own session list.
#    It must show your address, not the proxy's.

# 4. Headers: HSTS from the proxy, the policy from the application.
curl -sI https://netpulse.example.org/ | grep -iE 'strict-transport|content-security|x-frame'

# 5. security.txt: your contact, or 404 when NETPULSE_SECURITY_CONTACT is not set.
curl -si https://netpulse.example.org/.well-known/security.txt
```

## Coolify with Dockerfiles

Coolify builds each service from its Dockerfile and puts its own Traefik in front. The
statements about Coolify below come from its documentation. Names of fields can differ between
Coolify versions. Check them in your interface.

### Resources

Create one project with these resources:

| Resource | Type | Port | Domain | Persistent storage |
|---|---|---|---|---|
| PostgreSQL | database resource, version 18 | 5432 internal | none | provided by the database resource |
| ClickHouse | database resource, version 26.8 | 9000 internal | none | provided by the database resource, plus the backup disk file (`backup-restore.md`) |
| NATS | Docker image `nats:2.15-alpine`, command `-js -sd /data -m 8222` | 4222 internal | none | a volume at `/data` |
| Server | Dockerfile. Base directory `/`, Dockerfile location `/backend/Dockerfile` | 8080 | agents host, API host | none |
| Web | Dockerfile. Base directory `/`, Dockerfile location `/apps/web/Dockerfile` | 3000 | public host | none |
| Admin | Dockerfile. Base directory `/`, Dockerfile location `/apps/admin/Dockerfile` | 3001 | admin host | none |

All six must be on the same Docker network so that the server reaches the stores and the
applications reach the server by container name. No store gets a domain or a public port.

### Domains

Add the domains on the domains page of each resource, one entry per host. An entry has an
optional port. It selects the container port and does not publish anything on the server.
Visitors still use 443.

| Resource | Domain entries |
|---|---|
| Server | `https://agents.netpulse.example.org` with port 8080, `https://api.netpulse.example.org` with port 8080 |
| Web | `https://netpulse.example.org` with port 3000 |
| Admin | `https://admin.netpulse.example.org` with port 3001 |

With this setup the whole agents host and API host go to the server, including `/api/admin/`
and `/metrics`. `/metrics` answers 404 to outsiders unless they hold the token. To keep the
admin API off these hosts, restrict the entries to a path (`/agent` and `/api/v1`), or add
path rules through custom labels as in the Traefik example above. If you use the path of a
domain entry, run check 1 of "Verify the proxy" afterwards: the path must reach the server
unchanged, and a proxy that strips the prefix breaks agent signatures.

The applications forward their own `/api/*` requests to the server through
`NETPULSE_API_INTERNAL_URL`, so they need no extra rule.

### Environment

Set the variables of "Environment variables" on the server resource. Coolify marks each
variable as available at build time, at run time or both.

| Resource | Variables | When |
|---|---|---|
| Server | everything from `.env.example` except the Compose-only ones, plus `NETPULSE_DATABASE_URL`, `NETPULSE_CLICKHOUSE_URL`, `NETPULSE_NATS_URL` with the internal addresses Coolify shows for the stores | run time |
| Web, Admin | `NETPULSE_API_INTERNAL_URL`: `http://<internal name of the server>:8080`. The image default `http://server:8080` does not fit, because Coolify names containers itself | run time |
| Web, Admin | `NETPULSE_PUBLIC_URL`, `NETPULSE_ADMIN_URL`, `NETPULSE_API_URL`, `NETPULSE_BRAND_NAME`, `NETPULSE_DEFAULT_LOCALE` | run time |

Do not give the applications the secrets of the server (`NETPULSE_SECRET_KEY`, database URLs).
They do not read them. `NEXT_PUBLIC_NETPULSE_DEMO` must not be set on a production resource, at
build time or otherwise.

`NETPULSE_TRUSTED_PROXIES`: the subnet of the Docker network that Coolify's proxy shares with
the server container. Find it on the host with `docker network ls` and
`docker network inspect <network>`.

### Health checks

- Server: the image has no shell and no `curl`. It carries its own check in the Dockerfile
  (`netpulse-server healthcheck`, which asks `/healthz`). A health check configured in the
  Coolify interface replaces the one in the Dockerfile and runs `curl` or `wget` inside the
  container, which this image does not have. Leave the interface check off for the server so
  that the Dockerfile check is used.
- Web and Admin: the same as for the server. The images have no shell, `curl` or `wget`, and
  carry their own check in the Dockerfile (Node.js asks `/healthz` on 3000 or 3001). Leave the
  interface check off.
- Stores: the database resources bring their own checks. For NATS the monitoring port answers
  at `/healthz` on 8222.

### Deploys

- The server applies migrations when it starts. A deploy of the server is therefore also a
  schema upgrade. Take a backup first ("Updates").
- Start order on the first deploy: stores, then the server, then the applications. The server
  waits and retries while a store is not reachable yet.
- Coolify can schedule backups of its database resources. Read `backup-restore.md` before
  relying on that: the two databases must be backed up as a pair, and `NETPULSE_SECRET_KEY` is
  in neither.

## First start

1. The server applies the migrations and creates its plan signing key. The key is sealed with
   `NETPULSE_SECRET_KEY` and stored in PostgreSQL.

2. The first administrator. When the users table is empty and `NETPULSE_BOOTSTRAP_EMAIL` is
   set, the server creates a super administrator with that address and a random one-time
   password. The password is written to the server log exactly once:

   ```bash
   docker compose --env-file .env -f infrastructure/docker/compose.yml logs server | grep "first administrator"
   ```

3. Sign in at the admin URL with that address and password. The operations center opens the
   page `/setup` and leads through the two steps the account needs before the admin API opens:
   a new password (the one-time password is the current one), then a second factor. The second
   factor is an authenticator app (key and setup link are shown as text, the first code turns it
   on) or a passkey (needs a browser that supports passkeys and `NETPULSE_ADMIN_URL` set, so the
   server knows its site). Then the recovery codes are shown once: download or copy them and
   store them away from the device with the second factor. After that the console opens. Until
   both steps are done, every page of the console sends back to `/setup`.

4. Create a second super administrator for another person. One lost device must not lock the
   installation.

5. Remove the one-time password from wherever logs are kept, or accept that it is useless
   after step 3.

6. Review the seed targets under Targets, and approve what should be measured.

7. Enroll the first node. With public enrollment off, create an enrollment token in the
   operations center and use the command it shows. Check that the node appears, gets a name
   and a location, and delivers results.

8. Try the emergency stop once with that node (`../security/security-concept.md`).

9. Only then consider `NETPULSE_PUBLIC_ENROLLMENT=true`.

## Updates

Migrations are forward only (ADR 0012). There is no downgrade. The way back from a failed
update is the backup.

### From the operations center

An installation made with `infrastructure/install-server.sh` on a host with systemd has the host
updater. The page Update of the operations center (Operations, Update) shows the installed
version, the newest release with its notes, the progress of an update and the earlier ones. The
overview shows a note when a newer release is out, and a warning when an update failed in the
past day. Reading needs `system.read`; the button "Update now" needs `system.update`, which only
super administrators hold.

What happens after the click:

| Step | What the host updater does |
|---|---|
| `requested` | the server wrote `request/request.json`. The path unit starts the updater within seconds |
| `queued` | the updater took the request (one at a time) |
| `verifying` | the version is a published release, not a pre-release, not older than the installed one; `release-manifest.json` verifies with `NETPULSE_RELEASE_KEY`; the tag in `/opt/netpulse` points at the signed commit |
| `backup` | `scripts/backup.sh` into `/var/backups/netpulse/pre-update`, the newest 3 are kept. A failed backup stops here |
| `pulling` | checkout of the tag, `install-server.sh --update X.Y.Z --no-start` (image lines in `.env`), `docker compose pull` |
| `restarting` | `docker compose up -d`. Website and operations center are unavailable for a short time; the page keeps polling and shows the result when the server is back |
| `health_check` | every service must be healthy within 15 minutes (`NETPULSE_UPDATER_HEALTH_TIMEOUT`) |
| `done` or `failed` | a failed update shows a reason, the backup name and the end of the log |

When the new version does not become healthy and has not migrated the databases, the updater
puts `.env` and the checkout back and starts the previous images. When it has migrated them, it
leaves the stack as it is, because the old server must not run against the new schema: fix the
cause and run `sudo bash /opt/netpulse/infrastructure/install-server.sh --update X.Y.Z`, or
restore the backup the status names and start the old version.

An existing installation gets the host updater by running the installer once more:

```bash
sudo bash /opt/netpulse/infrastructure/install-server.sh
```

It installs `/usr/local/bin/netpulse-updater`, the units `netpulse-updater.path`,
`netpulse-updater.service`, `netpulse-updater-check.timer` and `netpulse-updater-check.service`,
creates `/var/lib/netpulse-updater` and adds `infrastructure/docker/compose.updater.yml` to the
stack, which mounts that directory into the server container. The release check works only with
a server image that knows `netpulse-server update-check`: the first release that contains the
host updater, or a later one.

Useful on the host:

```bash
systemctl list-timers netpulse-updater-check.timer
journalctl -u netpulse-updater -u netpulse-updater-check
sudo netpulse-updater check     # ask GitHub now
sudo netpulse-updater status    # the last update as JSON
```

Settings in `.env`, all optional: `NETPULSE_UPDATER_BACKUP` (`on` or `off`),
`NETPULSE_UPDATER_BACKUP_DIR`, `NETPULSE_UPDATER_BACKUP_KEEP`,
`NETPULSE_UPDATER_HEALTH_TIMEOUT`, `NETPULSE_UPDATER_HOST_DIR`. The page shows that the updater
is not installed when it has not reported for 13 hours. The security design is in
`../security/security-concept.md`, section "Server updates from the operations center".

### By hand

With the install script, unattended:

```bash
sudo bash /opt/netpulse/infrastructure/install-server.sh --update 1.4.0
```

Without it:

1. Read the release notes for manual steps.
2. Take a backup: `scripts/backup.sh` (`backup-restore.md`).
3. Fetch the new version and start it.

   ```bash
   git pull
   docker compose --env-file .env -f infrastructure/docker/compose.yml up -d --build
   ```

4. The new server applies pending migrations before it listens. Watch the log for
   `migrations applied` or an error that names the file.
5. Check `/readyz`, then the operations center: nodes online, ingest lag, scheduler.
6. If the server does not start: do not start the old image against the new schema. Fix the
   cause, or restore the backup and start the old version.

What agents do during an upgrade: nothing special. They keep measuring on their current plan
for up to 6 hours, buffer results and deliver them when the controller is back. A short
restart is invisible in the data.

Order: server first, then agents. Agents from 2026-12-04 on accept only answers signed with a
controller key and do not work against an older server. The signatures use the existing
controller keys (`netpulse-server controller-key`), so there is no new variable and nothing to
configure. Older agents ignore the signatures and keep working.

Upgrades of the stores (a new PostgreSQL or ClickHouse major version) are separate operations
with their own procedures from those projects. Take a backup and test the restore on the new
version first.

## Agent releases

Agents on Linux under systemd install new releases themselves when `NETPULSE_AUTO_UPDATE=1` is
set in their `agent.conf` (the install script sets it for new installs). They accept only
builds signed with the release key. The security design is in
`../security/security-concept.md`, section "Agent updates".

### Release key

The release key is an Ed25519 key pair. The private key signs agent builds in the release
workflow. The public key is built into every agent and set on the server.

1. Generate the pair on a trusted machine, not on a server:

   ```bash
   cd protocol
   go run ./cmd/netpulse-release keygen -out release.key
   # public key: <base64>
   # key id:     <hex>
   ```

   `release.key` holds the private key (base64 of the 32 byte seed), mode 0600. The command
   prints the public key and its key ID. Note both.
2. In the GitHub repository, create the environment `release` (Settings, Environments). Add
   required reviewers: a person has to approve every run that may use the key. Allow only tags
   matching `v*.*.*` to deploy to it, and protect those tags (Settings, Rules).
3. Add the environment secret `NETPULSE_RELEASE_SIGNING_KEY` with the content of `release.key`.
   With the GitHub CLI:

   ```bash
   gh secret set NETPULSE_RELEASE_SIGNING_KEY --env release < release.key
   ```

4. Keep one copy of `release.key` offline (an encrypted volume or a password manager), then
   delete the file. GitHub does not show a secret again.
5. Set `NETPULSE_RELEASE_KEY=<public key>` on the server and restart it.

The release workflow fails with a clear message when the secret is missing. It builds the public
key of the secret, and those in the repository variable `NETPULSE_RELEASE_KEYS_EXTRA`, into the
agent, and the download hosts of GitHub releases (`github.com`,
`release-assets.githubusercontent.com`, `objects.githubusercontent.com`). It publishes
`release-manifest.json`: the signed builds for each platform.

### Publishing a release to agents

1. Push the tag. Approve the run of the environment `release`.
2. Publish the draft release on GitHub once you checked it.
3. Register it in the operations center, or with the API: the body of
   `POST /api/admin/v1/releases` is `release-manifest.json` plus a channel.

   ```bash
   jq '. + {channel: "stable"}' release-manifest.json > body.json
   ```

   The server refuses artifacts whose signature does not verify with `NETPULSE_RELEASE_KEY`.
   The release shows `signature_status: verified`.
4. Create a rollout (`POST /api/admin/v1/rollouts`): optionally a node group, a share in percent
   and `max_failure_pct`. Start it with a small share and raise it in steps
   (`PATCH /api/admin/v1/rollouts/{id}`, `percent`). Which nodes are inside a share depends on
   the node and the rollout ID only, so raising the share keeps the nodes already in it.
5. Watch `stats` of the rollout: nodes that fetched the release, staged, updated, failed, the
   failure share and the reasons. When the share of failed updates passes `max_failure_pct`, the
   controller pauses the rollout by itself (audit entry `rollout.auto_pause`). It decides after
   5 finished updates, or earlier when the share cannot fall below the limit any more.
6. Pause, resume, complete or abort with `PATCH` and `status`. Withdraw a broken release with
   `PATCH /api/admin/v1/releases/{id}` and `status: withdrawn`.

Agents that do not install releases themselves (automatic update off, Windows, macOS,
containers) log that a newer release exists. Their operators update by hand or pull the image.

### Rotating the release key

Planned rotation and the steps after a leak are in `../security/security-concept.md`, section
"Release key". In short: one release is built with both public keys (old key as the secret, new
public key in `NETPULSE_RELEASE_KEYS_EXTRA`) and rolled out completely; only then the secret is
replaced. The server lists both public keys in `NETPULSE_RELEASE_KEY` during the change.

## Health endpoints

| Endpoint | Service | Meaning |
|---|---|---|
| `GET /healthz` | server | the process is up. Used by the container health check |
| `GET /readyz` | server | JSON `{status, checks}`. 200 when PostgreSQL, ClickHouse and NATS are reachable and the migrations are applied. 503 otherwise |
| `GET /metrics` | server | Prometheus format. Answers only to loopback, to the trusted proxy networks themselves, or with the bearer token. 404 for everyone else |
| `GET /healthz` | web, admin | the application server is up. Says nothing about the API |
| `GET /healthz` on port 8222 | nats | NATS monitoring. Internal only, it has no authentication |
| `GET /ping` on port 8123 | clickhouse | ClickHouse HTTP interface |

Details and alerts: `monitoring.md`.
