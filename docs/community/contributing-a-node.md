# Contributing a node

This guide is for people who want to run a NetPulse measurement agent on their own machine and
connection. It covers what the agent does, what it costs, how to install it, how to limit it,
and how to remove it.

## State of this guide

This guide is written from the agent's code (`agent/`, details in `agent/README.md`), the
protocol contract (`protocol/`), the install script the controller serves
(`backend/internal/installer/install.sh.tmpl`) and the shipped unit and Compose file
(`agent/packaging/`).

- **The Join page of the website you contribute to generates the exact command for its
  domain, its image and the options you choose.** Use that command when it differs from the
  examples here.
- `<site>` stands for the public website of the installation, `<agent-url>` for the address
  its agents connect to, `<agent image>` for its container image. The website publishes all
  three (`GET /api/v1/meta`: `urls.public`, `urls.agent`, `agent.image`, and `agent.install_script_url` for the script).

## What the agent does

- It makes outbound measurements to destinations that the controller assigns: DNS queries,
  ICMP ping, TCP connects, TLS handshakes, HTTP requests, traceroute, NTP queries and QUIC
  handshakes.
- It asks the controller for work over HTTPS (heartbeat every 30 seconds by default), receives
  a signed plan, runs it, and uploads the results. The connection is always opened by the
  agent.
- It verifies the signature of every plan against the controller keys it pinned when it
  enrolled. A plan with a wrong signature, the wrong node ID, or an expired validity is refused.
- It checks every destination address against its own address policy at the moment of the
  connection, also after a DNS lookup and after every redirect. Private, loopback, link-local
  and cloud metadata addresses are refused, whatever the controller says.
- It respects the limits you set. The controller can lower a limit. It can never raise one.
- It identifies itself. HTTP measurements carry the User-Agent
  `NetPulse-Agent/<version> (+<link>)`. The link leads to a page that explains the traffic and
  offers an opt-out (`../security/abuse-and-opt-out.md`).

## What the agent does not do

- **It carries no traffic for anyone.** It is not a proxy, not a VPN exit, not a relay. Every
  packet it sends is a measurement defined by one of the built-in modules.
- It opens no listening port. Nothing connects to your machine.
- It runs no shell and no commands from the controller. The controller can send six commands:
  pause, resume, emergency stop, refresh the plan, report capabilities, and revoked. An unknown
  command is ignored.
- It loads no code. Measurement types are compiled in. A new type needs a new agent release.
- It does not scan. Ports come from fixed lists in the protocol (`protocol.AllowedPorts`), and
  the hard limits for every parameter are compiled into the agent.
- It does not read your files, your browser data, or the traffic of other devices in your
  network. It does not look at your local network at all.
- It updates itself only if you allow it, only on Linux under systemd or on Windows as a
  service, and only to a release signed with the project's release key (see
  [Updating](#updating)).

What the controller learns about your machine and what is published is listed in
`../privacy.md`. In short: the controller sees your public IP address, because you connect to
it. It publishes neither the address nor the host name nor the exact location of a node. On the
public map a community node appears as part of a grid cell.

## Before you start

| Requirement | Detail |
|---|---|
| Operating system | Linux is the primary platform. The release workflow publishes binaries for `linux/amd64`, `linux/arm64` and `linux/arm`, and the container image for `linux/amd64` and `linux/arm64`. Windows 10, Windows 11 and Windows Server on `amd64` and `arm64` have builds as well, installed as a Windows service (see [Windows](#windows)), with fewer measurement methods: traceroute only over ICMP, no raw sockets. Packages for other systems are not provided |
| Network | outbound access over IPv4 or IPv6, ideally both. Outbound HTTPS to `<agent-url>`. No inbound port, no port forwarding, no public address of your own. A node behind NAT works |
| Clock | synchronized by NTP or chrony. Requests are signed with a timestamp and the controller accepts a skew of 90 seconds |
| Disk | one writable directory. The result buffer is limited to 16 to 512 MB depending on the profile |
| Permission | run the agent only on a connection you are allowed to use for this. At work, at a university or in a data centre, ask the network owner first |
| Metered connections | choose the `minimal` profile or set your own traffic budget. See [Local limits](#local-limits) |

Measured with 100 tasks every 30 seconds on Linux: about 15 MB resident memory and under 2 % of
one CPU core on average (`agent/README.md`, section "Footprint"). The limits in the examples
below (256 MB, half a CPU core) are ceilings set from outside with wide room above that.

## Resource profiles

A profile is a set of upper bounds shipped with the agent. Choose it with `NETPULSE_PROFILE`.
The default is `balanced`.

| Profile | Measurements at once | Starts per second | Traffic per hour | per day | per month | Buffered results | Buffer size |
|---|---|---|---|---|---|---|---|
| `minimal` | 4 | 2 | 50 MB | 500 MB | 10 GB | 5,000 | 16 MB |
| `balanced` | 16 | 10 | 200 MB | 2 GB | 40 GB | 20,000 | 64 MB |
| `high_performance` | 64 | 50 | 1 GB | 10 GB | 200 GB | 100,000 | 256 MB |
| `anchor` | 128 | 100 | 4 GB | 40 GB | 1 TB | 200,000 | 512 MB |
| `custom` | starts from `balanced`, takes your values | | | | | | |

How to read the table:

- The numbers are ceilings, not targets. What a node really sends depends on the plan it gets.
  A plan is itself limited by the protocol to 500 tasks with a shortest interval of 30 seconds.
- With a named profile your own values can only lower the profile's values. To go above
  `balanced` choose a larger profile or `custom`.
- `custom` accepts your values up to the hard ceilings of the agent: 256 measurements at once,
  500 starts per second, 1,000,000 buffered results.
- The effective limit is always the smallest of three: profile, your setting, and the plan
  from the controller.

Which profile fits:

| Situation | Profile |
|---|---|
| Raspberry Pi, home connection with a data cap, mobile uplink | `minimal` |
| Home or office connection without a cap, small virtual server | `balanced` |
| Server in a data centre with unmetered traffic | `high_performance` |
| Machine operated as a measurement anchor in agreement with the installation's operators | `anchor` |

## Installation

All methods end in the same state: an agent with a state directory, a configuration, and an
enrollment at the controller. Pick one method.

### One-line script

The installation serves a script that is generated for its domain (`GET /install.sh`, with
the data it uses at `GET /install/manifest.json`). It needs Linux with systemd. The Join page
shows the command with the address of the installation, usually `<agent-url>/install.sh`. For
Windows there is `GET /install.ps1`, see [Windows](#windows).

Inspect first, then run. This is the recommended way:

```bash
curl -fsSL https://<agent-url>/install.sh -o netpulse-install.sh
less netpulse-install.sh
sudo sh netpulse-install.sh
```

The short form, for people who have read the script before or trust the installation:

```bash
curl -fsSL https://<agent-url>/install.sh | sudo sh
```

`sudo sh netpulse-install.sh --help` lists all options. Besides those for updates below:
`--token-file FILE` (enrollment token from a file, or `-` for standard input), `--profile`,
`--channel`, `--paused`, `--dry-run` (show what would be done, change nothing), `--uninstall`
and `--purge`.

What to look for when you read the script:

- It downloads the agent only from the installation's own domain or from the release location
  named in the manifest. It checks the SHA-256 and, when OpenSSL 3 is installed, the Ed25519
  signature of the release key before it runs or installs anything.
- It creates the system user `netpulse` and installs the unit `agent/packaging/netpulse-agent.service`,
  which runs the agent as that user with at most the capability `CAP_NET_RAW`.
- It does not open a port, does not add a firewall rule, does not install anything besides the
  agent, its configuration file and its unit.

If the script does something else, do not run it and tell the operators of the installation.

What the signature check proves, and what not: the script names the release keys of the
installation, and it comes from the same server. The check catches a binary that was swapped
at the download location. It does not protect you from a server that hands out a wrong script
with a wrong key. For that, take the release key from the project's release page and pass it:

```bash
sudo sh netpulse-install.sh --release-key <base64 public key>
```

Then only a binary signed with that key is installed, and the key is written to the
configuration, so that automatic updates use it as well.

Options of the script that concern updates:

| Option | Effect |
|---|---|
| `--release-key KEY` | install only a binary signed with this key. Needs OpenSSL 3 |
| `--require-signature` | refuse to install when the signature cannot be checked (no OpenSSL 3, no key) |
| `--no-auto-update` | write `NETPULSE_AUTO_UPDATE=0`: the agent tells you about new releases but does not install them |

A new configuration gets `NETPULSE_AUTO_UPDATE=1` unless you pass `--no-auto-update`. An existing
`/etc/netpulse/agent.conf` is kept as it is.

### Docker

```bash
docker run -d --name netpulse-agent \
  --restart unless-stopped \
  --read-only \
  --cap-drop ALL --cap-add NET_RAW \
  --security-opt no-new-privileges \
  --memory 256m --cpus 0.5 --pids-limit 256 \
  -v netpulse-agent:/var/lib/netpulse \
  -e NETPULSE_CONTROLLER=https://<agent-url> \
  -e NETPULSE_PROFILE=balanced \
  <agent image>
```

- The volume holds the identity of the node. **Without it every new container is a new node.**
- `--cap-drop ALL --cap-add NET_RAW` leaves the container with one capability. See
  [Permissions](#permissions-and-why).
- No `-p`. The agent listens on nothing.
- **Never add `--privileged`.** The agent does not need it. If any instruction tells you to run
  a NetPulse agent privileged, it is wrong.
- `--network host` is not needed. It helps on hosts where the Docker network has no IPv6: the
  agent can then measure over the host's IPv6 address. The address policy of the agent still
  refuses loopback and private destinations.

### Docker Compose

```yaml
services:
  netpulse-agent:
    image: <agent image>
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    cap_add: [NET_RAW]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 256m
    cpus: 0.5
    pids_limit: 256
    environment:
      NETPULSE_CONTROLLER: "https://<agent-url>"
      NETPULSE_PROFILE: "balanced"
    volumes:
      - netpulse-agent:/var/lib/netpulse

volumes:
  netpulse-agent:
```

Start it with `docker compose up -d`. Further settings go into `environment`, one key per
line, with the names from [Configuration](#configuration).

The repository ships a stricter variant, `agent/packaging/docker-compose.yml`: it runs as user
`65532`, grants no capability by default and lets ping use unprivileged ICMP sockets. Its
comments explain how to add `NET_RAW` and host networking.

### Native with systemd

This is what the install script does, step by step, for people who want to do it by hand. The
release of the installation lists the binaries (`netpulse-agent-linux-amd64`, `-arm64`, `-arm`),
`netpulse-agent.service` and `SHA256SUMS`. The steps follow the header of
`agent/packaging/netpulse-agent.service`. The directives are explained in
`../security/security-concept.md`.

1. Create the service user and put the binary for your architecture at
   `/usr/local/bin/netpulse-agent`, owned by root, mode `0755`. Verify its checksum against
   `SHA256SUMS` of the release first.

   ```bash
   sudo useradd --system --user-group --home-dir /var/lib/netpulse --shell /usr/sbin/nologin netpulse
   sudo install -m 0755 netpulse-agent-linux-amd64 /usr/local/bin/netpulse-agent
   ```

2. Write the configuration file `/etc/netpulse/agent.conf`, readable by root and the group
   `netpulse` only:

   ```bash
   sudo install -d -m 0750 -o root -g netpulse /etc/netpulse
   printf '%s\n' 'NETPULSE_CONTROLLER=https://<agent-url>' 'NETPULSE_PROFILE=balanced' | sudo tee /etc/netpulse/agent.conf >/dev/null
   sudo chown root:netpulse /etc/netpulse/agent.conf && sudo chmod 0640 /etc/netpulse/agent.conf
   ```

   The agent reads this file by default and stops with an error if the file exists and cannot
   be read.

   An enrollment token is a secret. Put it into a file in the state directory that only the
   agent can read, and name that file in the configuration with
   `NETPULSE_ENROLLMENT_TOKEN_FILE=/var/lib/netpulse/enrollment-token`. The agent deletes the
   file after the first enrollment. This is what the install script does with `--token-file`.

3. Install the unit `netpulse-agent.service` from the release (the same file as
   `agent/packaging/netpulse-agent.service`) to `/etc/systemd/system/`, mode `0644`. It runs
   `netpulse-agent run` as the user `netpulse` with `CAP_NET_RAW` as the only capability,
   `StateDirectory=netpulse` (mode 0700), a read-only file system otherwise, and the limits
   `MemoryMax=256M`, `CPUQuota=50%`, `TasksMax=256`. Keep `SuccessExitStatus=3` and
   `RestartForceExitStatus=3` if you change it: exit status 3 is the restart after an update
   was staged.

4. Check, then start it:

   ```bash
   sudo -u netpulse /usr/local/bin/netpulse-agent selftest
   sudo systemctl daemon-reload
   sudo systemctl enable --now netpulse-agent
   journalctl -u netpulse-agent -f
   ```

`StateDirectory=netpulse` creates `/var/lib/netpulse`, which is the default state directory of
the agent. Do not add `PrivateUsers=yes`: raw ICMP sockets stop working in a private user
namespace.

The unit has been checked with `systemd-analyze verify`, and the update handover was tested
with a real `execve` in a Linux container. It has not been run on a host under systemd as part
of the tests. If the agent fails to start under it, the usual way to find the directive is
`systemd-analyze security netpulse-agent` and the journal.

### Windows

The installation also serves a PowerShell script, `<agent-url>/install.ps1`. It downloads the
program for `amd64` or `arm64`, checks its SHA-256 and the Ed25519 signature of the release (in
PowerShell itself, nothing else is installed), sets up the Windows service and starts it. Open
PowerShell with "Run as administrator", inspect the script, then run it:

```powershell
Invoke-WebRequest -UseBasicParsing https://<agent-url>/install.ps1 -OutFile netpulse-install.ps1
notepad netpulse-install.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File .\netpulse-install.ps1
```

`-ExecutionPolicy Bypass` applies to this one call; Windows runs no downloaded scripts by
default. The options are those of the Linux script in PowerShell form: `-TokenFile`, `-Profile`,
`-Channel`, `-Paused`, `-ReleaseKey`, `-RequireSignature`, `-NoAutoUpdate`, `-DryRun`,
`-Uninstall`, `-Purge`, `-Help`.

What you get:

| | |
|---|---|
| Program | `C:\Program Files\NetPulse\netpulse-agent.exe` |
| Configuration | `C:\ProgramData\NetPulse\agent.conf` |
| Node key and state | `C:\ProgramData\NetPulse\state\` |
| Log | `C:\ProgramData\NetPulse\logs\agent.log`, start and stop also in the Application event log |
| Service | `netpulse-agent`, account `NT SERVICE\netpulse-agent` |

The service runs under its own virtual account without administrator rights and with a single
privilege. Configuration, node key and log are readable only for that account, SYSTEM and
Administrators. After a failure the service manager starts the agent again. Check it with
`Get-Service netpulse-agent` and `Get-Content -Wait C:\ProgramData\NetPulse\logs\agent.log`.
The claim code is in the log after the first enrollment.

By hand, from the release archive `netpulse-agent-windows-amd64.zip` (or `-arm64`), in an
administrator PowerShell: check the archive against `SHA256SUMS` of the release
(`Get-FileHash`), unpack it, then

```powershell
.\netpulse-agent.exe service install
notepad C:\ProgramData\NetPulse\agent.conf     # NETPULSE_CONTROLLER=https://<agent-url>
& "C:\Program Files\NetPulse\netpulse-agent.exe" service start
```

What a Windows node cannot do: UDP and TCP traceroute and raw ICMP sockets, which Windows gives to
administrators only. Ping and ICMP traceroute use the IP helper API of Windows, which needs no
privileges. The controller currently assigns traceroute tasks only to nodes with raw ICMP sockets,
so a Windows node measures no traceroute for now. Setting up the service needs administrator
rights and is not part of the automated tests yet.

### Raspberry Pi

The agent is a static binary without C library dependencies, so it runs on any current
Raspberry Pi OS. What matters is the architecture of the operating system, not only the board:

| Board | Operating system | Binary or image architecture |
|---|---|---|
| Pi 3, Pi 4, Pi 5, Zero 2 W | 64-bit Raspberry Pi OS | `arm64` |
| Pi 3, Pi 4, Zero 2 W | 32-bit Raspberry Pi OS | `arm` version 7 |
| Pi 2 (early revisions) | 32-bit | `arm` version 7 |
| Pi 1, Zero, Zero W | 32-bit | `arm` version 6 |

Check with `uname -m`: `aarch64` means `arm64`, `armv7l` means version 7, `armv6l` means
version 6. Which of these architectures an installation publishes is decided by its release
process. The Join page lists them.

Notes for a Pi:

- Use the `minimal` profile on a Pi 1 or Zero, `balanced` on the others if the connection
  allows it.
- The result buffer writes to the state directory when the controller is unreachable. On the
  `minimal` profile that is at most 16 MB. On an SD card this is harmless.
- Use a wired connection if you can. A node on weak Wi-Fi measures its own Wi-Fi, and its
  quality score reflects that.
- A Pi without a battery-backed clock starts with a wrong time. The agent's requests are
  refused until the clock is synchronized. Raspberry Pi OS does this by itself once the network
  is up. The agent adopts the clock offset the controller reports for its signatures. That
  does not help while the date is far off, because the TLS connection itself then fails.
- Docker on a Pi works with the same flags as above.

## Permissions and why

The agent needs outbound network access, one writable directory, and optionally one capability.

| Measurement | Without any capability | With `CAP_NET_RAW` |
|---|---|---|
| DNS, TCP, TLS, HTTP, NTP, QUIC | works | works |
| Traceroute over UDP and TCP (Linux) | works. Probes go out on ordinary sockets with a limited hop count, and the answers of the routers are read from the error queue of the socket | works |
| Ping, traceroute over ICMP | works if the kernel setting `net.ipv4.ping_group_range` includes the group of the agent. The agent then uses unprivileged ICMP sockets | works through raw sockets |

`CAP_NET_RAW` allows a process to open raw sockets. The agent uses it for one thing: sending
ICMP echo requests and reading the replies when the kernel does not allow unprivileged ICMP
sockets. The kernel default for `net.ipv4.ping_group_range` is `1 0`, which allows nobody, so
on a plain Linux host ICMP needs either the capability or a changed setting. The same setting
covers ICMPv6.

Three ways to give the agent ICMP, in order of preference:

1. **The capability, for this service only.** This is what the systemd unit and the Docker
   flags above do. The process is unprivileged and holds exactly one capability.
2. **The kernel setting.** `sysctl -w net.ipv4.ping_group_range="0 2147483647"` allows every
   group on the host to open ICMP sockets. Some distributions ship it this way. Then the
   capability lines can be removed from the unit.
3. **Neither.** The agent runs without ICMP and says so.

In Docker the picture is simpler: since version 20.10 Docker sets this kernel setting inside
containers, so ping works there even with `--cap-drop ALL` and no `NET_RAW` (not when Docker
runs with user namespaces enabled). Keeping `--cap-add NET_RAW` covers the hosts where that
does not apply.

The agent tests what works when it starts and reports it to the controller, with the reason for
everything that is missing (log line `capabilities`, and the field `missing_capabilities` in
your dashboard). The scheduler assigns only what a node can run. A node without ICMP is still
a useful node.

What the agent never needs: root, `CAP_NET_ADMIN`, `CAP_SYS_ADMIN`, `--privileged`, access to
devices, access to your home directory, a listening port.

## Configuration

The agent reads its settings from three places. Later ones win:

1. the file `/etc/netpulse/agent.conf` (lines of `KEY=value`, `#` starts a comment, quotes
   around the value are allowed),
2. environment variables,
3. command line flags. The flag of a key is its name without `NETPULSE_`, in lower case with
   dashes: `NETPULSE_STATE_DIR` is `--state-dir`.

A key the agent does not know in the file stops it with an error that names the line. This is
on purpose: a typing error in a limit must not silently leave the limit off.

| Key | Meaning | Default |
|---|---|---|
| `NETPULSE_CONTROLLER` | address of the controller, `https://` required | none, must be set |
| `NETPULSE_ENROLLMENT_TOKEN` | binds the node to an organization or to private infrastructure at enrollment. Not needed where public enrollment is open. Secret | empty |
| `NETPULSE_ENROLLMENT_TOKEN_FILE` | a file holding the token instead. The agent deletes it after the first enrollment. The install script writes it (`--token-file`) | empty |
| `NETPULSE_STATE_DIR` | directory for the node key, state, plan cache and result buffer | `/var/lib/netpulse` (Windows: `%ProgramData%\NetPulse\state`) |
| `NETPULSE_PROFILE` | `minimal`, `balanced`, `high_performance`, `anchor`, `custom` | `balanced` |
| `NETPULSE_CHANNEL` | release channel: `stable`, `beta`, `canary`. You get releases of this channel and of the more stable ones | `stable` |
| `NETPULSE_AUTO_UPDATE` | install signed releases the controller offers. Linux under systemd and Windows as a service only, see [Updating](#updating) | off (the install script writes `1`) |
| `NETPULSE_RELEASE_KEY` | release public key or keys, base64, comma separated, in addition to those built into the agent | empty |
| `NETPULSE_UPDATE_HOSTS` | hosts a release may be downloaded from, comma separated | the controller host and the hosts built in |
| `NETPULSE_ALLOW_DOWNGRADE` | let automatic update install an older version | off |
| `NETPULSE_CONTROLLER_KEY` | public key or keys of the controller to pin, base64, comma separated. Without it the agent pins the keys it receives at its first enrollment | empty |
| `NETPULSE_PAUSED` | start paused: heartbeat only, no measurements | off |
| `NETPULSE_INFO_URL` | link named in the User-Agent of HTTP measurements | `<controller address>/about/measurements` |
| `NETPULSE_LOG_LEVEL` | `debug`, `info`, `warn`, `error` | `info` |
| `NETPULSE_LOG_FORMAT` | `json` or `text` | `json` |
| `NETPULSE_ALLOW_INSECURE_CONTROLLER` | accepts an `http://` controller. For local tests only | off |
| `NETPULSE_ALLOW_PRIVATE_CIDRS` | networks exempt from the address policy. For private measurement networks and tests, never for a public node. The agent logs a warning at every start and reports the exemption to the controller | empty |

The limit keys are in the next section. On and off values are `1` and `0`.

### Local limits

Your limits are enforced inside the agent. The controller receives them, respects them when it
plans, and cannot override them.

| Key | Limits |
|---|---|
| `NETPULSE_MAX_CONCURRENT` | measurements running at the same time |
| `NETPULSE_MAX_RPS` | measurement starts per second |
| `NETPULSE_MAX_TRAFFIC_MB_HOUR` | traffic per hour, in MB |
| `NETPULSE_MAX_TRAFFIC_MB_DAY` | traffic per day, in MB |
| `NETPULSE_MAX_TRAFFIC_MB_MONTH` | traffic per month, in MB |
| `NETPULSE_MAX_QUEUE` | results kept while the controller is unreachable |
| `NETPULSE_ALLOWED_TYPES` | measurement types this node runs, comma separated: `dns`, `ping`, `tcp`, `tls`, `http`, `traceroute`, `ntp`, `quic`. Default: all |
| `NETPULSE_ALLOWED_CATEGORIES` | target categories this node measures, comma separated. Default: all |
| `NETPULSE_DENIED_CATEGORIES` | target categories this node never measures |
| `NETPULSE_ALLOW_NODE_TO_NODE` | take part in measurements between nodes. Default: off |
| `NETPULSE_ALLOW_THROUGHPUT` | allow bandwidth measurements against anchors. Default: off |
| `NETPULSE_PUBLIC_VISIBILITY` | `aggregate` (default) or `hidden` |

Examples.

A home connection with a monthly cap, 5 GB for NetPulse at most, no traceroute:

```bash
NETPULSE_PROFILE=minimal
NETPULSE_MAX_TRAFFIC_MB_MONTH=5120
NETPULSE_MAX_TRAFFIC_MB_DAY=200
NETPULSE_ALLOWED_TYPES=dns,ping,tcp,tls,http
```

A server that should stay quiet:

```bash
NETPULSE_PROFILE=balanced
NETPULSE_MAX_CONCURRENT=4
NETPULSE_MAX_RPS=2
```

What happens at a limit:

- When a traffic budget is used up, measurements that no longer fit are not run. They are
  reported with the error class `local_limit`, so that a missing value is never mistaken for an
  outage.
- When the result buffer is full, the oldest results are dropped and counted.
- A change takes effect after a restart of the agent. The new limits reach the controller with
  the next heartbeat.

The target categories that exist in an installation are listed in `../targets.md`. `hidden`
visibility keeps the node out of public node counts on the map. Its measurements still count in
the aggregated results (`../privacy.md`).

## Enrollment

At its first start the agent creates an Ed25519 key pair in its state directory and enrolls at
the controller. The private key never leaves the machine. It is the identity of the node:

- The same key always maps to the same node. Keep the state directory and the node keeps its
  ID, its name and its history, also across updates and moves to another machine.
- A lost state directory is a lost identity. The next start creates a new node.
- The key file has mode `0600`, the directory `0700`. The agent tightens the permissions when
  it finds them wider and logs that.

Whether you need an enrollment token depends on the installation:

| Installation setting | What you need |
|---|---|
| Public enrollment open | nothing. The node enrolls and you claim it afterwards with the claim code |
| Public enrollment closed | an enrollment token from the operators. The controller answers `public enrollment is disabled on this controller, an enrollment token is required` without one |

A node that enrolled without a token starts with status `pending` and the trust level
`pending`. How trust develops and what a new node is assigned is described in `../trust.md`.

At enrollment the agent also pins the keys the controller signs plans with. Later it accepts
only plans signed by these keys. If you received the controller's public key from the operators
through another channel, set `NETPULSE_CONTROLLER_KEY` before the first start. The agent then
trusts that key and nothing the first connection claims.

## Claiming the node

Claiming links the node to your account. Without it the node measures and counts for the
network, and belongs to nobody: no dashboard, no contribution score, no badges.

1. The agent logs one line when it enrolls. It contains the node's name, a claim code and a
   claim link:

   ```bash
   journalctl -u netpulse-agent | grep '"msg":"enrolled"'
   docker logs netpulse-agent 2>&1 | grep '"msg":"enrolled"'
   ```

   The fields are `name`, `claim_code` and `claim_url`. Both values are also stored in
   `state.json` in the state directory.
2. Sign in on the website and open the claim link (`https://<site>/claim?code=...`), or enter
   the code under "Claim a node" in your contributor area
   (`POST /api/v1/me/contributor/nodes/claim`).
3. The node appears in your dashboard under the name the controller gave it. You can give it a
   display name there.

Rules of the code:

- It is valid for 24 hours and works once.
- Treat it like a password until you have used it. Whoever enters it first owns the node in the
  dashboard. The agent prints it only in this one log line.
- The website gives the same answer for a wrong, a used and an expired code, on purpose.
- Nodes enrolled with a token that belongs to an account or organization get no claim code.
  They are assigned at enrollment.

`netpulse-agent status` shows the code again as long as it is stored in the state directory.

If the code expired before you used it, ask for a fresh one. The agent enrolls again with
its key, and the controller answers with a new code while the node belongs to no account:

```bash
sudo systemctl stop netpulse-agent
sudo -u netpulse netpulse-agent claim-code
sudo systemctl start netpulse-agent
```

The node keeps its name and ID. Nodes enrolled with a token of an account get no code; they
belong to that account already.

## Pausing

| Way | How | Effect |
|---|---|---|
| In the dashboard | switch "Paused" on the node's page (`PATCH /api/v1/me/contributor/nodes/{id}` with `paused`) | the controller serves the node a paused plan without tasks. Takes effect when the agent fetches it, normally within one heartbeat interval. The node stays online |
| Locally, keeping contact | set `NETPULSE_PAUSED=1` and restart the agent | heartbeat only, no measurements. The node stays online and keeps its place |
| Locally, completely | `sudo systemctl stop netpulse-agent` or `docker stop netpulse-agent` | no traffic at all. The controller marks the node offline after about 105 seconds without a heartbeat (with the default interval) |

The operators can also pause a single node with a command. Such a pause survives a restart of
the agent and ends when the controller sends a resume. A local `NETPULSE_PAUSED=1` stays in
force even then: a resume never overrides your own setting.

Pausing does not delete anything, and it does not end the node's identity. Time offline counts
in the uptime figures of the node (`contribution-score.md`).

The operators of an installation can also stop all measurements at once (emergency stop). The
agent then cancels running measurements, drops its plan, keeps sending heartbeats, and waits
for a resume. The log line is `command applied` with the type `emergency_stop`.

## Updating

**Automatic, on Linux under systemd.** With `NETPULSE_AUTO_UPDATE=1` the agent installs new
releases itself when the operators of the installation roll them out. The install script sets it
for new installs. What happens:

- The agent downloads the new version only over HTTPS, from the release location, and only after
  it checked the signature with the release key built into it. It never uses a key of the
  controller for this. It then checks size and SHA-256 of the file.
- The new binary is kept in `/var/lib/netpulse/update/`. The agent exits and systemd starts it
  again. The installed `/usr/local/bin/netpulse-agent` checks the new binary once more and hands
  over to it. The installed file itself is never changed.
- The new version has 10 minutes to reach the controller. If it does not, it is started at most
  once more, then the previous version runs again and the new one is not tried again on your
  machine.
- It never installs an older version than it runs, unless you set
  `NETPULSE_ALLOW_DOWNGRADE=1`.

Log lines: `release downloaded, checked and staged: the agent exits and the service manager
starts it`, then `starting the staged release` and `release confirmed: it reached the
controller`. A refused release logs `release refused, the running version stays` with the
reason.

To turn it off, set `NETPULSE_AUTO_UPDATE=0` in `/etc/netpulse/agent.conf` and restart the
service. To go back to the installed version: stop the service, delete
`/var/lib/netpulse/update`, start it.

**Automatic, on Windows as a service.** The same, with two differences. The new version is kept
in `C:\ProgramData\NetPulse\state\update\`, and the installed program does not hand over by
replacing itself but starts the new version as a child process of the service, which ends with
the service. To turn it off, set `NETPULSE_AUTO_UPDATE=0` in `C:\ProgramData\NetPulse\agent.conf`
and run `Restart-Service netpulse-agent`. To go back to the installed version: stop the service,
delete `C:\ProgramData\NetPulse\state\update`, start it.

**By hand everywhere else.** On macOS, on Windows outside the service, in Docker, and with automatic update off, the
agent logs `a newer agent release is available; this node does not install it itself` with the
reason, and the dashboard shows the available version. **The state directory or volume stays.**

| Installed with | Update |
|---|---|
| Docker | `docker pull <agent image>`, then `docker rm -f netpulse-agent` and the same `docker run` command as before. The named volume keeps the identity |
| Docker Compose | `docker compose pull && docker compose up -d` |
| systemd | run the install script again, or replace `/usr/local/bin/netpulse-agent` with the new binary after checking its checksum, then `sudo systemctl restart netpulse-agent` |
| Install script | run it again. It keeps your configuration |
| Windows by hand | `.\netpulse-agent.exe service install` from the new program, then `netpulse-agent service start`. It keeps configuration and node key |

After the restart the node reports its new version with the first heartbeat. Results that were
buffered on disk are uploaded.

## Uninstalling

Two steps, and the order does not matter: remove the software, and retire the node.

Remove the software:

```bash
# Docker
docker rm -f netpulse-agent
docker volume rm netpulse-agent

# Docker Compose
docker compose down -v

# systemd
sudo systemctl disable --now netpulse-agent
sudo rm /etc/systemd/system/netpulse-agent.service /usr/local/bin/netpulse-agent
sudo rm -r /etc/netpulse /var/lib/netpulse
sudo systemctl daemon-reload
```

```powershell
# Windows, PowerShell as administrator
powershell -NoProfile -ExecutionPolicy Bypass -File .\netpulse-install.ps1 -Uninstall -Purge
# or by hand
& "C:\Program Files\NetPulse\netpulse-agent.exe" service uninstall
Remove-Item -Recurse -Force "C:\Program Files\NetPulse", C:\ProgramData\NetPulse
```

Removing the volume, `/var/lib/netpulse` or `C:\ProgramData\NetPulse` destroys the node's private key. Nobody can
impersonate the node afterwards, including you.

Retire the node: delete it in your dashboard (`DELETE /api/v1/me/contributor/nodes/{id}`). This
retires the node and revokes its identity. An agent that is still running with that key is told
`revoked` and stops for good. A node you never claimed cannot be deleted from a dashboard. It
simply goes offline when the agent is gone. To have it removed anyway, write to the operators
and name the node.

What happens to the data the node produced is described in `../privacy.md` under node deletion.
In short: the registration data goes, measurements already merged into aggregates stay,
because they no longer point to a person.

The install script removes an installation it made: `sudo sh netpulse-install.sh --uninstall`
keeps the node key in `/var/lib/netpulse`, `--uninstall --purge` deletes it as well. The agent
itself has no uninstall command, and it does not call the protocol's deregistration route.

## Moving a node to another machine

Stop the agent, copy the state directory to the new machine with its permissions, install the
agent there, start it. The node keeps its ID and name. The controller sees a new address and,
if the network changed, a new location and network, and updates the node's record.

Never run two agents with one identity. On one machine the agent prevents it: it locks the
state directory, and a second process stops with
`state: directory is in use by another agent process`. Two copies of the directory on two
machines are not prevented. They would upload under one identity from two places, and the
controller can treat that as a sign of manipulation (`../trust.md`).

## Troubleshooting

Start with the log: `journalctl -u netpulse-agent -e` or `docker logs netpulse-agent`. Set
`NETPULSE_LOG_LEVEL=debug` for more.

| Symptom or log line | Cause | What to do |
|---|---|---|
| `NETPULSE_CONTROLLER is not set` | no controller address | set it in the file, the environment or with `--controller` |
| `https is required` | the controller address starts with `http://` | use the `https://` address from the Join page |
| `config file: ...: unknown key ...` | typing error in `/etc/netpulse/agent.conf` | fix the line that is named |
| Enrollment refused: `public enrollment is disabled on this controller, an enrollment token is required` | the installation does not accept anonymous nodes | get a token from the operators and set `NETPULSE_ENROLLMENT_TOKEN` |
| `enrollment failed` or `heartbeat failed` with a `retry_in` value | the controller cannot be reached or refused the request. The `error` field says which | the agent retries by itself, with pauses that grow up to 5 minutes. Check the connection if it does not recover |
| Enrollment refused with `rate_limited` | too many enrollments from your address or network in a short time | wait. The agent retries by itself |
| `controller rejected the request timestamp, local clock offset adopted` | the local clock is off. The agent corrects for it | fix time synchronization (`timedatectl status`). No further action if the line appears once |
| Requests refused with `clock_skew` again and again | the clock jumps, or is off by a large amount | repair NTP on the host |
| Requests refused with `bad_signature` | a proxy between the agent and the controller changes the request, or the state directory is damaged | connect without a rewriting proxy. If it persists, tell the operators |
| `the controller assigned a new node id to this key` | the controller lost its record of the node and created a new one for your key | nothing. The node has a new ID and a new claim code. Claim it again |
| `the controller changed: the node enrolls again with the same key ...` | you changed `NETPULSE_CONTROLLER` | intended if you moved to another installation. Otherwise restore the old address |
| `the controller announces other plan signing keys than the pinned ones: the pinned keys stay in force` | the controller answered an enrollment with other keys than the pinned ones | do not delete anything yet. The agent takes new keys only from a key list signed by a pinned key. See below |
| `new controller plan signing keys pinned in addition to the existing ones` | the operators rotated the plan signing key, and the agent took the new key from the signed key list | nothing |
| `the controller key list is not signed by a pinned key: no key pinned` | the key list could not be verified with any pinned key | see below |
| `plan refused` | signature, node ID, validity or limits of a plan did not pass the agent's checks | once: nothing, the next plan is fetched. Constantly together with the line above: the controller key changed |
| `plan expired without a refresh, measurements stopped` | the validity of the plan ended (a plan is valid for 6 hours at most) and no new plan could be fetched | check the connection to the controller. Measurements resume with the next plan |
| `result upload failed, results stay buffered` | the controller is unreachable or overloaded | nothing. Results are kept up to the buffer limit and uploaded later |
| `the controller keeps refusing a batch: dropped` | a batch of results was rejected repeatedly | report it to the operators with the agent version. It points to a version mismatch |
| `blocklist entries not understood: these destinations are NOT blocked` | the plan carries blocklist entries this agent version cannot interpret | update the agent |
| `this identity was revoked by the controller ...` | the node was deleted or revoked by you or by the operators | to take part again, remove the state directory and enroll a new node. Ask the operators if you do not know the reason |
| Ping or ICMP traceroute listed under missing capabilities with `CAP_NET_RAW not granted` or `not permitted by net.ipv4.ping_group_range` | no ICMP permission | see [Permissions](#permissions-and-why) |
| IPv6 listed as missing with `no route` | the host or the container network has no IPv6 | enable IPv6 on the host, or for Docker use an IPv6-enabled network or `--network host` |
| The node shows `offline` in the dashboard while the agent runs | heartbeats do not arrive | test `curl -sI https://<agent-url>/` from the same machine. Check outbound firewall rules and proxy settings |
| The node shows `pending` for a long time | new community nodes start that way | nothing to do on the node. See `../trust.md` |
| The node shows `quarantined` | the controller found results or behaviour it does not trust | read the reason in the dashboard (`status_reason`). The rules are in `../trust.md`. Things worth checking on your side: a transparent proxy or DNS filter on the connection, two agents with one key, a wrong clock |

### When the controller's keys changed

The agent pins the controller's plan signing keys at its first enrollment. A planned key
rotation needs nothing from you: every 12 hours, and when a plan names an unknown key, the agent
fetches the controller's key list (`GET /agent/v1/controller-keys`). It takes a new key only if
that list is signed for this node by a key it already pins, and it lets the list end a key,
never extend one (`agent/README.md`, section "Controller key").

An action from you is needed in two cases:

- You set `NETPULSE_CONTROLLER_KEY`. Then the agent never takes keys from the network. Add the
  new key, published by the operators, to that variable and restart the agent.
- The operators lost their old key or replaced it after a compromise. Then no pinned key can
  sign the new list. Confirm through another channel that the change is real (the
  installation's website, its status page, its announcement channel), then set
  `NETPULSE_CONTROLLER_KEY` to the new public key, or install the agent again with an empty
  state directory.

The procedures of the operators are in `../security/security-concept.md`, section "Rotation
procedures".

### Getting help

Tell the operators the node name, the agent version, the installation method and the log lines
around the problem. **Never send the content of the state directory.** It contains the private
key of the node. The claim code in old log lines is harmless once it is used or expired.

## Where to read more

| Question | Document |
|---|---|
| What is stored about my node and me, and what is public | `../privacy.md` |
| How the trust level of a node is determined | `../trust.md` |
| How the contribution score is calculated | `contribution-score.md` |
| Which places and networks need nodes most | `coverage-needs.md` |
| How the agent is hardened and how its address policy works | `../security/security-concept.md` |
| What the owner of a measured system can do | `../security/abuse-and-opt-out.md` |
| What an attacker could do with a node, and what prevents it | `../security/threat-model.md` |
