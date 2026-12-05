# Security concept

How NetPulse is built to be safe to run and safe to host. `threat-model.md` lists what can go
wrong. This document lists what the design does, how to operate it, and what to do in an
emergency.

Words used here: "contract" means it is fixed in `protocol/`, the schemas or the API contract.
"Code" means the value or rule is in the server or agent code, which is authoritative.
"Planned" names a phase of `../roadmap.md` and means it is not in the code.

## Principles

1. **The agent defends itself.** Every limit that protects third parties and the operator's
   network is enforced in the agent, independent of the controller. A compromised controller
   must not turn the network into a weapon.
2. **No remote execution.** Fixed measurement modules, typed parameters, a closed command
   vocabulary. Nothing the controller sends is code, a shell line or a free-form argument.
3. **No shared secrets with agents.** A node proves its identity with its own key. The server
   stores public keys only. A database leak does not let anyone impersonate a node.
4. **Outbound only.** The agent opens no listening port. All traffic between agent and
   controller is started by the agent.
5. **Signed where it matters, bounded everywhere.** Plans and releases are signed. Plans expire.
   Requests are signed, timestamped and single use.
6. **Least privilege.** One capability for the agent (`CAP_NET_RAW`), roles for people, scopes
   for keys, separate keys for separate purposes.
7. **Private by default.** Nothing about a community node is public except as part of an
   aggregate. Profiles are private until their owner publishes them.
8. **Honest failure.** A blocked, skipped or expired measurement is reported as a failure with
   its reason, never dropped and never counted as success.
9. **Everything a person changes is logged.** Every mutation in the operations center writes an
   audit entry in the same transaction.

## Authentication and authorization

### Agents

| Step | Mechanism | Where |
|---|---|---|
| Identity | Ed25519 key pair generated on the node at first start. The private key stays in the agent's state directory | agent |
| Enrollment | `EnrollRequest` with the public key and a proof: signature over `NP1-ENROLL`, the controller host as audience, the public key, a timestamp and a nonce | `protocol.EnrollProofMessage` |
| Binding to private infrastructure | optional enrollment token, stored as SHA-256 with use limit and expiry | `enrollment_tokens` |
| Every later request | headers `X-NP-Node`, `X-NP-Timestamp`, `X-NP-Nonce`, `X-NP-Signature`, `X-NP-Protocol`. Signature over `NP1-REQUEST`, method, path and query, node ID, timestamp, nonce and the SHA-256 of the body as sent | `protocol.RequestSigningMessage`, verified in `backend/internal/agentapi` |
| Freshness | timestamp within 90 seconds of server time, nonce remembered for that window. Error responses carry the server time so that an agent with a wrong clock can adjust. The agent adjusts by at most 10 minutes (operator setting `NETPULSE_MAX_CLOCK_OFFSET`, at most 24 hours), and its traffic budgets and the expiry of plans and keys do not follow the controller's time (`threat-model.md`, B3-4) | `protocol.MaxClockSkew`, `agent/internal/client/clock.go` |
| Authorization | a node may read its own plan, upload results for its own tasks, and deregister itself. Nothing else | `agentapi` |
| Revocation | `node_identities.revoked_at`. Every request of a revoked identity is answered with the code `revoked` | `agentapi` |

The agent in turn authenticates the controller in two ways: TLS for the connection, and the
plan signature for the content. The controller's plan signing keys are pinned at enrollment, or
set in the agent configuration before enrollment.

### Built-in node

The compose stack runs one agent next to the server (`../operations/deployment.md`, "Built-in
node"). It uses the same protocol, keys and checks as every other agent. What differs:

| Aspect | Rule | Where |
|---|---|---|
| Path | a second listener of the server (`NETPULSE_AGENT_INTERNAL_LISTEN`, `:8081` in compose). It serves the agent routes and nothing else: no health, metrics, public or admin API. It has no host port and is reached only over the compose network `localnode`, which only `server` and `agent` join | `agentapi.API.InternalHandler`, `infrastructure/docker/compose.yml` |
| Transport | plain HTTP on that network (`NETPULSE_ALLOW_INSECURE_CONTROLLER=1` in the agent service). Requests, answers and plans are signed as everywhere, so a party on the network can read but not forge. Nothing else is on the network | `agent/internal/client` |
| Audience | the agent signs its enrollment and key rotation proofs for the public agent host (`NETPULSE_CONTROLLER_AUDIENCE`), not for `server:8081`. The server keeps its single audience. A proof made for the internal address is refused with `bad_signature`, so external agents are not weakened | `agent/internal/config`, `TestBuiltInNodeServer` |
| Token | `NETPULSE_LOCAL_NODE_TOKEN` from `.env`. The server stores only its SHA-256 as an enrollment token with the purpose `local_node`: ownership platform, approved at once, not an anchor. It is refused on the public listener like an unknown token, and admits one active node at a time (409 while one is active). A token revoked in the operations center stays revoked across restarts; only a new value replaces it, and the server revokes the old one then. Every creation and replacement is in the audit log as a system action | `backend/internal/localnode`, `enrollment_tokens.purpose` |
| Client address | on the internal listener `X-Forwarded-For` is ignored and the peer is the compose network. For location and network the server uses the public address of the host (RIPEstat `whats-my-ip`, or `NETPULSE_AGENT_INTERNAL_PUBLIC_IP`), accepted only when it is a public address. It is stored like the address of any node and never published | `localnode.Egress`, `agentapi` |
| Container | as in "Containers" below: read only, user 65532, all capabilities dropped except `NET_RAW`, `no-new-privileges`, resource limits, one volume | `infrastructure/docker/compose.yml` |

Not an anchor: the node shares the host and its outages with the controller, and nothing
reaches it from outside.

### People

| Topic | Design | Status |
|---|---|---|
| Password storage | argon2id. Parameters of `auth.DefaultArgon2` (`backend/internal/auth/password.go`): 19 MiB memory, 2 iterations, 1 lane, 16 byte salt, 32 byte tag, which is the OWASP minimum. There is no setting to raise them. Stronger parameters for servers with memory to spare (64 MiB, 3 iterations, 4 lanes, the second recommended option of RFC 9106) would need a code change. A stored hash with weaker parameters than the current ones is rehashed at the next login. Password length 10 to 128 characters, no composition rules | contract names argon2id, parameters from code |
| Second factor | TOTP (secret sealed in `users.totp_secret_enc`) and 10 recovery codes, stored as keyed hashes (HMAC-SHA-256). Endpoints: `POST /auth/mfa/setup`, `/auth/mfa/enable`, `/auth/mfa/verify`. A user switches the own TOTP off with password and code (`POST /auth/mfa/disable`) and renews recovery codes with a TOTP code or a passkey; roles that require a factor keep at least one. Passkeys (WebAuthn, `backend/internal/auth/passkeys.go`): discoverable credentials without attestation, relying party from `NETPULSE_PUBLIC_URL` and `NETPULSE_ADMIN_URL`, challenges single use for five minutes (`webauthn_challenges`), user verification required for a sign-in, a counter that does not grow blocks the passkey. Creating and deleting need the password. An administrator removes all factors of another account with `POST /api/admin/v1/users/{id}/reset-mfa`. Details: `api/authentication.md` | code (`backend/internal/auth/mfa.go`) |
| Who must use one | `administrator` and `super_administrator`, enforced on every admin route. Offered to everyone | contract |
| Sessions | random token in the cookie `np_session` (operations center: `np_admin_session`, `HttpOnly`, `Secure`, `SameSite=Lax`). Only its SHA-256 is stored. Scopes `web` and `admin` are separate logins. `mfa_verified` is per session | contract |
| Session lifetime | `web`: 14 days idle, 30 days absolute. `admin`: 1 hour idle, 12 hours absolute | code (`auth.Options`), no setting |
| Lockout | 8 failed logins in a row lock the account for 15 minutes (`failed_logins`, `locked_until`). The answer for a wrong password and an unknown address is the same | columns in contract, numbers from code |
| CSRF | every mutating request needs the header `X-NP-CSRF: 1` and an `Origin` that matches a configured site URL | contract |
| Email tokens | verification and reset tokens are random, single use, stored as SHA-256 in `user_tokens`. Verification links expire after 48 hours, reset links after 1 hour. A new token retires the open ones of the same purpose. A password reset ends all sessions and does not remove a second factor | code (`backend/internal/auth/users.go`) |
| Bootstrap | when the users table is empty and `NETPULSE_BOOTSTRAP_EMAIL` is set, the server creates the first super administrator with a random one-time password that is written to the log once. The account must set a new password and a second factor before the admin API opens. See `../operations/deployment.md` | code (`backend/internal/auth/bootstrap.go`) |

### API keys

Format `Authorization: Bearer np_<prefix>_<secret>`. The prefix is shown in the user interface,
the full key once at creation. Stored as SHA-256 (`api_keys.key_hash`). Each key has scopes
(default `read`), its own rate limit (default 120 requests per minute), an optional expiry and a
revocation time. A key never grants more than the role of its owner.

### Operator access tokens (MCP)

Format `Authorization: Bearer npo_<prefix>_<secret>`, separate from the API keys. A signed-in
staff account (analyst and above, with its second factor presented) creates them for itself in
the Operations Center (`/security`). The full token is shown once and stored as SHA-256
(`operator_tokens.token_hash`). Every token expires, 1 to 90 days after creation (default 30), and
can be revoked; at most 10 are active per account. A token is accepted only by
`POST /api/admin/v1/mcp`: the rest of the admin API reads sessions from the cookie and ignores the
header. It is refused for a disabled, deleted or leaving account, a role below analyst, a pending
password change, and an account whose role requires a second factor that it does not have.
Creating and revoking are audited (`operator_token.create`, `operator_token.revoke`, with the
scope). What the endpoint returns leaves the installation to an AI service: it withholds
addresses, host names, exact locations, names and owners of nodes and personal data at the source
and masks addresses, emails, URLs and `host:port` in every answer (`../api/mcp.md`).

Every token has a scope (`operator_tokens.scope`, migration 0026), chosen at creation:

- `read` (default, and every token from before scopes): the read permissions (`*.read`) of the
  owner's role only (`auth.Identity.ReadOnly`). The tools that change something are not listed
  and a call to one is answered like a call to a tool that does not exist.
- `write`: the read permissions plus those of `auth.OperatorTokenWritePermissions`
  (`discovery.sync`, `nodes.write`, `settings.write`, `targets.review`) that the owner's role
  holds at the time of the request. Creating one needs a role that holds at least one of them and
  an account with a second factor; a write token whose account loses its second factor is refused
  (`mfa_required`), its read tokens go on working. The token reaches nothing but five fixed MCP
  tools: switch a discovery source on or off, sync a source, approve or reject targets, approve
  pending nodes, change one editable setting. Each tool sends the request of the matching button
  to the same admin route in process, so the route's permission check, validation and audit apply
  unchanged. `nodes.write` and `settings.write` are therefore held, but only the approval of
  pending nodes and the editable settings are reachable: no revoke, quarantine, emergency stop,
  retention, blocklist, accounts, roles, tokens, enrollment tokens, releases, updates or deletion.
  Every change is audited with the user as actor; the label says `<email> via access token
  <name> (npo_<prefix>)` and the details carry the token under `via_mcp_access` (ID, name,
  prefix). Calls of these tools are limited to 30 per minute per token on top of the request
  limit.

The write scope is bounded on purpose: the decisions it covers are routine review work that an
operator repeats many times (review queue, registrations, a source that fails, a scheduler
interval), each is reversible in the Operations Center, and none of them removes data, grants
access or stops the measurement network as a whole (the emergency stop is left out; switching
the scheduler off with `scheduler.enabled` is an editable setting and is reversible).

### Roles and permissions

Roles are fixed (`users.role`). A session carries the permissions derived from its role
(`SessionInfo.permissions`). The matrix is `permissionMinRole` in `backend/internal/auth/rbac.go`:
each permission has a lowest role, and every higher role inherits it.

| Permission | contributor | analyst | operator | administrator | super administrator |
|---|---|---|---|---|---|
| `me.read`, `me.write` (own nodes, keys, channels, profile) | yes | yes | yes | yes | yes |
| `nodes.read`, `targets.read`, `plans.read`, `measurements.read`, `incidents.read`, `routing.read`, `coverage.read`, `system.read`, `community.read`, `users.read`, `audit.read`, `settings.read`, `releases.read`, `notifications.read`, `apikeys.read`, `enrollment.read` | no | yes | yes | yes | yes |
| `views.write` (saved views) | no | yes | yes | yes | yes |
| `nodes.write` (node actions), `groups.write` | no | no | yes | yes | yes |
| `targets.review`, `targets.write`, `blocklist.write` | no | no | yes | yes | yes |
| `plans.write`, `campaigns.write`, `jobs.write`, `scheduler.run` | no | no | yes | yes | yes |
| `incidents.write`, `routing.write`, `discovery.sync`, `reports.write` | no | no | yes | yes | yes |
| `community.write` (moderation, awards, recompute) | no | no | yes | yes | yes |
| `scheduler.emergency_stop` (trigger the emergency stop) | no | no | yes | yes | yes |
| `users.write` (users below the own role) | no | no | no | yes | yes |
| `settings.write`, `policies.write`, `storage.write` (retention) | no | no | no | yes | yes |
| `releases.write` (releases and rollouts) | no | no | no | yes | yes |
| `enrollment.write` (enrollment tokens), `apikeys.write`, `notifications.write` | no | no | no | yes | yes |
| `roles.write` (change any role) | no | no | no | no | yes |
| `scheduler.emergency_reset` (lift the emergency stop) | no | no | no | no | yes |
| `keys.rotate` (defined, no route uses it: controller keys are rotated with the command `netpulse-server controller-key`) | no | no | no | no | yes |
| `system.update` (ask the host updater to update the server stack, `POST /system/update`) | no | no | no | no | yes |
| Second factor required | no | no | no | yes | yes |

Rules:

- The check is made on the server for every route. The user interface hiding a button is not a
  control.
- Stopping is cheap, resuming is not. Any operator can pull the emergency stop. Only a super
  administrator can lift it.
- An administrator cannot create or change an administrator or a super administrator.
- There is always at least one super administrator. The last one cannot be demoted or disabled.

## Cryptography

| Purpose | Algorithm | Key | Stored | Rotated |
|---|---|---|---|---|
| Node identity and request signatures | Ed25519 | one pair per node | private: agent state directory, mode 0600. Public: `node_identities` | by re-enrollment |
| Plan signatures | Ed25519 | controller keys | `controller_keys`, private key sealed | runbook below |
| Release signatures | Ed25519 | release key | private: the GitHub Actions secret `NETPULSE_RELEASE_SIGNING_KEY` of the environment `release`, on no NetPulse server. Public: built into the agent, and `NETPULSE_RELEASE_KEY` on server and agent | runbook below |
| Sealing of stored secrets | AES-256-GCM, random nonce per value, one version byte | derived from `NETPULSE_SECRET_KEY` with HKDF-SHA-256 and a purpose label | columns ending in `_enc` | `netpulse-server rekey`, runbook below |
| Bearer secrets (sessions, API keys, operator access tokens, enrollment tokens, claim codes, email tokens) | SHA-256 of a random value | none | columns ending in `_hash` | by reissuing |
| Passwords | argon2id | none | `users.password_hash` | on password change |
| Transport | TLS, terminated at the reverse proxy | certificate of the deployment | reverse proxy | by the proxy (ACME) |
| Body integrity of agent requests | SHA-256 inside the signed message | none | not stored | not applicable |

Notes:

- Signatures are domain separated. `NP1-REQUEST`, `NP1-ENROLL`, `NP1-PLAN` and `NP1-KEYS` are
  different prefixes, so a signature made for one purpose never verifies for another.
- SHA-256 without a salt is right for the bearer secrets above because they are long random
  values, not passwords.
- `NETPULSE_SECRET_KEY` is 32 random bytes in base64 (`openssl rand -base64 32`). Each use
  derives its own key, so sealing and session handling never share key material.
- Credentials of external sources (Cloudflare Radar, PeeringDB, Hetzner) come from the
  environment or from the operations center (`settings.write`). A saved value is sealed under
  the purpose `source-credential`, with `<source>/<key>` as additional data, so a value copied
  to another row does not open. The admin API takes it write-only
  (`PUT /api/admin/v1/discovery/sources/{id}/credentials/{key}`) and returns at most its last
  four characters, and only when it has at least 16. Set and clear are audited
  (`discovery.credential.set`, `discovery.credential.clear`) without the value. A saved value
  wins over the variable; removing it brings the variable back.
- The server has no key that can sign a release. It distributes manifests it cannot forge.
  Release manifests are signed under their own prefix, `NP1-RELEASE`.
- The release key is not kept offline. It is a secret of the release workflow, so that a tag
  builds and signs a release without a manual step. Whoever can run that workflow with the
  secret can sign: repository administrators, and anyone who takes over their accounts or an
  action used in that job. Required reviewers on the environment `release` and protected tags
  narrow this down (`../operations/deployment.md`). It is the main residual risk of the update
  design (`threat-model.md`, B7-1).

### Rotation procedures

#### Controller signing key, planned rotation

An agent pins a new controller key only from the key list of `GET /agent/v1/controller-keys`,
and only if that list is signed for its node ID by a key it already pins. The server signs the
list with every valid key, so agents that pinned the old key and agents that already know the
new one both accept it. Agents fetch the list every 12 hours and once when a plan arrives with
an unknown `key_id`. Agents with `NETPULSE_CONTROLLER_KEY` never extend their keys from the
network: their operators add the new key to that variable.

The commands below run on any host with the server's environment (`NETPULSE_DATABASE_URL`,
`NETPULSE_SECRET_KEY` and the other required variables), for example with `docker exec` in the
server container. Servers pick up changes within a minute. Every command writes an entry to
`audit_logs`.

1. `netpulse-server controller-key create` makes a new key pair, seals the private key and
   stores it as active. It prints the key ID and fingerprint. Being the newest key, it signs
   plans from the next key reload. The old key stays active and keeps signing the key list.
2. Agents that receive a plan with the new `key_id` fetch the key list, verify it with the old
   key and pin the new one. Nodes that are offline catch up when they return, as long as the
   old key is still valid.
3. `netpulse-server controller-key retire <old key_id>` sets the end of validity of the old key
   to 30 days ahead (a second argument sets another number of days). Until then it signs the
   key list for late nodes. The key list names the old key with that end, and agents take it
   for their pinned copy (only ever earlier, never later).
4. After that date, or at once with `netpulse-server controller-key deactivate <old key_id>`,
   the old key stops signing. The signed key list keeps naming it as ended (the 16 newest
   retired keys), and agents drop it at their next key list fetch, at most 12 hours later. A key
   missing from the list is not dropped by agents. The command refuses to retire or deactivate
   the last valid key.
5. `netpulse-server controller-key list` shows all keys with fingerprints and dates. Publish the
   new fingerprint where operators who pin keys by hand will see it.

Check: the share of nodes whose `plan_version_reported` equals `plan_version` must not drop
after step 4. If it does, switch back to the old key and investigate.

#### Controller signing key, after a compromise

A key list signed by a stolen key proves nothing. The clean path does not use the old key.

1. Pull the emergency stop.
2. Rotate `NETPULSE_SECRET_KEY` (the stolen private key was sealed with it) and all database
   credentials.
3. Create a new controller key and deactivate the old one at once
   (`netpulse-server controller-key create`, then `controller-key deactivate <old key_id>`).
   The stolen key could still sign a key list for the attacker, so agents must not learn the
   new key from the network: continue with the steps below. Agents that already pinned the new
   key drop the old one when the key list names it as deactivated. Before that, a party holding
   the stolen key can sign a list that ends the new key on the nodes it reaches. Such nodes
   need the out of band steps below.
4. Publish the new fingerprint out of band: release notes, the website, the repository.
5. Ship an agent release that pins the new key. Nodes that update automatically recover by
   themselves, because releases are verified with the release key, not the controller key.
6. Nodes without automatic update must be re-enrolled by their operators, with the new key
   fingerprint in the install command.
7. Lift the emergency stop.
8. Review `audit_logs`, `node_events` and plan history for the time the key was exposed.

#### Node key

A node key is rotated in place: `netpulse-agent rotate-key` with the agent stopped, or
automatically with `NETPULSE_KEY_ROTATE_AFTER` (for example `90d`). The request is signed with the
old key and carries a proof by the new one. The controller swaps the keys in one transaction,
refuses keys it has seen before and more than one rotation per hour, and records the rotation in
`node_key_rotations`, `node_events` and `audit_logs` (`node.key_rotated`). The node keeps ID,
name and owner. Details: `../../agent/README.md`, "Node key rotation".

After a suspected theft, rotation is not enough: the thief can rotate too, and whoever rotates
first locks the other out (`key_replaced`). Revoke the node and enroll the host again as a new
node.

#### `NETPULSE_SECRET_KEY`

The server holds a key ring: `NETPULSE_SECRET_KEY` seals, the keys in
`NETPULSE_SECRET_KEY_PREVIOUS` only open. The rotation needs no downtime. The runbook is
`../operations/secret-key-rotation.md`. In short:

1. Generate a new key. Start every server process with the new key as `NETPULSE_SECRET_KEY`
   and the old one in `NETPULSE_SECRET_KEY_PREVIOUS`.
2. `netpulse-server rekey` re-seals `controller_keys.private_key_enc`,
   `notification_channels.config_enc`, `users.totp_secret_enc` and
   `source_credentials.value_enc` with the new key, in
   batches inside transactions. It is idempotent, reports counts per column and writes an
   audit entry. Values that no configured key opens are listed by primary key and left alone.
3. Recovery codes are HMACs and cannot be re-keyed. Each hash names its key, every key of the
   ring is tried, and `rekey` reports how many accounts still have codes of an older key.
   Removing the old key invalidates those codes, not the TOTP secret.
4. Remove `NETPULSE_SECRET_KEY_PREVIOUS`. Sessions are not affected. Keep the old key only
   with the backups made before the rotation.

After a leak, re-sealing is not enough: the runbook lists what has to be replaced as well.
   A backup can only be read with the key of its time.

Until the tooling exists, a leaked secret key is handled like a controller key compromise, and
second factors and notification channels are set up again.

#### Release key

Agents trust the release keys built into them and those in `NETPULSE_RELEASE_KEY` of their
`agent.conf`. The installed binary checks every staged release before it starts it, with its own
keys. A planned rotation therefore goes through one release that knows both keys:

1. Generate the new key (`netpulse-release keygen`, `../operations/deployment.md`).
2. Add its public key to the repository variable `NETPULSE_RELEASE_KEYS_EXTRA` and add it to
   `NETPULSE_RELEASE_KEY` of the server, next to the old one. Publish a release: it is signed
   with the old key and contains both public keys.
3. Roll it out completely and wait until the nodes confirmed it (rollout statistics).
4. Replace the secret `NETPULSE_RELEASE_SIGNING_KEY` with the new key. Move the old public key
   into `NETPULSE_RELEASE_KEYS_EXTRA`. From now on releases are signed with the new key.
5. A node whose installed binary only knows the old key still updates: it starts the confirmed
   bridge release from step 2, which checks the new release with the new key and hands over to
   it (`agent/internal/update`, `Prepare`). This needs that release to stay the node's previous
   confirmed slot. A node that skipped it, or that was installed again from an old binary, does
   not take releases signed with the new key: it reports `verify` and keeps running. Its
   operator installs the current binary again, or adds the new key to `NETPULSE_RELEASE_KEY` in
   `/etc/netpulse/agent.conf`.
6. Remove the old public key from `NETPULSE_RELEASE_KEYS_EXTRA` and from the server a few
   releases later.

If the old key is compromised, a release signed with it cannot be trusted by the nodes either.
Then:

1. Remove the old public key from `NETPULSE_RELEASE_KEY` of the server at once. The controller
   no longer offers anything signed with it, and the admin API refuses such releases.
2. Pause or abort every running rollout and withdraw the releases signed after the suspected
   time of the leak.
3. Generate a new key, set it as the secret, and publish a release signed with it alone.
4. Agents still accept the old key, because it is built into them. Every operator has to install
   the new release by hand from a source they verify independently, or put only the new key
   into `NETPULSE_RELEASE_KEY` and reinstall. This is the worst case of the whole design
   (`threat-model.md`, residual risk 1).

## Agent hardening

The settings below are the baseline for any way of running the agent. They were checked against
the systemd and Docker documentation. The unit that ships with the agent
(`agent/packaging/netpulse-agent.service`) and the Compose file (`agent/packaging/docker-compose.yml`)
follow it, with the differences named after each example. The unit was tested in a Linux
container, not yet on a host under systemd (`../../agent/README.md`).

### What the agent needs from the host

| Need | Why |
|---|---|
| Outbound network access, IPv4 and IPv6 | measurements and the controller connection |
| One writable directory | key pair, pinned controller keys, plan cache, result buffer |
| `CAP_NET_RAW`, optional | raw ICMP sockets for ping and traceroute |
| Nothing else | no listening port, no other capability, no access to the home directories, no device access |

### Capabilities and measurements

| Measurement | Without any capability | With `CAP_NET_RAW` |
|---|---|---|
| DNS, HTTP, TCP, TLS, NTP, QUIC | works | works |
| Ping | works through unprivileged ICMP sockets if the sysctl `net.ipv4.ping_group_range` includes the agent's group. The kernel default is `1 0`, which allows nobody. The same sysctl covers ICMPv6. Reported as `icmp_datagram` | works through raw sockets, reported as `icmp_raw` |
| Traceroute over UDP and TCP (Linux) | works. Probes go out on ordinary sockets with a limited hop limit, and the ICMP errors of the routers are read from the socket error queue (`IP_RECVERR`). No packet is crafted | works |
| Traceroute over ICMP | works under the same condition as ping (`net.ipv4.ping_group_range`) | works through raw sockets |

On Windows ping and ICMP traceroute go through the IP helper API (`IcmpSendEcho2`,
`Icmp6SendEcho2`), which needs no privilege and builds no packet in the agent; the method is
reported as `icmp_iphlpapi`. Raw sockets and UDP or TCP traceroute need administrator rights
there and are reported missing (see "Windows" below).

The agent finds out what works and reports it (`protocol.Capabilities`, with the reason for each
missing capability in `missing`). The scheduler only assigns what a node can run. A node without
`CAP_NET_RAW` is still a useful node.

No other capability is ever needed. In particular not `CAP_NET_ADMIN` and not `CAP_SYS_ADMIN`.

### systemd

```ini
[Unit]
Description=NetPulse measurement agent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/netpulse-agent
Restart=on-failure
RestartSec=10

DynamicUser=yes
StateDirectory=netpulse
StateDirectoryMode=0700
UMask=0077

AmbientCapabilities=CAP_NET_RAW
CapabilityBoundingSet=CAP_NET_RAW
NoNewPrivileges=yes

ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
ProtectProc=invisible
RestrictAddressFamilies=AF_INET AF_INET6 AF_NETLINK AF_UNIX
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RemoveIPC=yes
SystemCallArchitectures=native
SystemCallFilter=@system-service

MemoryMax=256M
CPUQuota=50%
TasksMax=256

[Install]
WantedBy=multi-user.target
```

Why these and not others:

| Directive | Reason |
|---|---|
| `DynamicUser=yes`, `StateDirectory=netpulse` | a user that exists only while the service runs, and the directory `/var/lib/netpulse`, which is the agent's default state directory and which only that user can read. The key file is not reachable by other users |
| `AmbientCapabilities=CAP_NET_RAW` with the same bounding set | the process is unprivileged and holds exactly one capability. It can never gain another |
| `ProtectSystem=strict` | the whole file system is read only for the agent, except its state directory |
| `RestrictAddressFamilies=` | `AF_INET` and `AF_INET6` carry everything, including raw ICMP. `AF_NETLINK` is needed because the Go runtime lists network interfaces over netlink. `AF_UNIX` is kept as the systemd manual advises. `AF_PACKET` is not needed and stays blocked |
| `SystemCallFilter=@system-service` | the allow list systemd recommends as a starting point for services |
| `MemoryMax=`, `CPUQuota=`, `TasksMax=` | hard ceilings from outside the process, above the agent's own limits. The values shown fit the balanced profile. The measured footprint with 100 tasks is about 15 MB resident memory and under 2 % of one core on Linux (`../../agent/README.md`, section "Footprint"), so they leave wide room |

Do not add `PrivateUsers=yes`. A raw socket needs `CAP_NET_RAW` in the user namespace that owns
the network namespace. In a private user namespace the capability does not count for the host's
network, and raw ICMP stops working.

Do not add `PrivateNetwork=yes` or `IPAddressDeny=any`. The agent's job is network access.
`IPAddressDeny=` with the private ranges is possible as a second layer below the agent's own
address policy. It needs an `IPAddressAllow=` for the host's DNS resolver when that resolver has
a private address, and whether it filters raw ICMP sockets was not verified.

If the operator leaves out the capability lines, the agent runs without raw sockets and reports
that.

The unit that ships with the agent (`agent/packaging/netpulse-agent.service`, also written by the
install script, which embeds a copy in `backend/internal/installer`) differs from the example:

- a fixed user `netpulse` instead of `DynamicUser=yes`, and `ExecStart=/usr/local/bin/netpulse-agent run`
- `SuccessExitStatus=3` and `RestartForceExitStatus=3` for updates. Exit status 3 means a new
  release was staged and the agent wants to be started again (next section)
- `RestartPreventExitStatus=2`: a configuration error is not restarted
- `RestrictAddressFamilies=AF_INET AF_INET6` only. The agent does not list network interfaces
- `SystemCallFilter=@system-service` and `SystemCallFilter=~@privileged` with
  `SystemCallErrorNumber=EPERM`: a refused call is an error in the log, not a killed process.
  `systemd-analyze verify` accepts the unit and `systemd-analyze security --offline=yes` rates it
  1.5 (Debian trixie, 2026-12-04). Not yet run on a host under systemd
- `MemoryHigh=192M` and `LimitNOFILE=8192` in addition to the limits above

### Agent updates

The only way new code reaches a node. The agent installs a release itself only when all of this
holds: `NETPULSE_AUTO_UPDATE=1`, Linux started by systemd or Windows started as the service,
not in a container, a release version (not a development build), and at least one release key.
Otherwise it logs once per version that a newer release exists and why it does not install it.
macOS only announces. Container nodes pull the new image.

1. The heartbeat response names the release (`HeartbeatResponse.Update`, no URLs). The controller
   offers only releases whose artifacts verify with its release keys, to nodes in the share of a
   running rollout (deterministic by node and rollout ID), on a fitting channel and platform,
   and only versions newer than the node runs.
2. The agent fetches `GET /agent/v1/release`: the artifact for its platform with the signed
   manifest. Before any download it checks: signature with its own release keys (never a
   controller key), version, platform, size limit (256 MiB), no downgrade unless
   `NETPULSE_ALLOW_DOWNGRADE=1`, HTTPS, host on the list (`NETPULSE_UPDATE_HOSTS`).
3. The download goes to the state directory, is limited to the signed size, and checked against
   the signed SHA-256. Then `fsync`, rename to `update/netpulse-agent-<version>`, `fsync` of the
   directory, and `update/status.json` records it. The installed binary in `/usr/local/bin` is
   never replaced: the service cannot write there, and it stays the fallback.
4. The agent exits with status 3. systemd starts the installed binary. It checks the staged
   file again (signature with its own keys, SHA-256, size), counts the start and replaces itself
   with it (`execve`, same process, same unit, same sandbox). No shell, no other program.
5. The new version confirms itself with the first heartbeat the controller accepts and reports
   `updated`. Without confirmation it exits after 10 minutes. After two unconfirmed starts the
   installed binary drops it, goes back to the previous confirmed release or to itself, and
   reports `rolled_back`. That version is not tried again on this node.
6. The controller counts the reports per rollout. When the share of failed updates passes
   `max_failure_pct`, it pauses the rollout, writes the audit entry `rollout.auto_pause` and
   publishes `np.events.rollout.paused`.

Because the installed binary checks the staged file before every start, a process with the
rights of the service user can delete or change it, but cannot make the node run a binary that
the release key did not sign.

On Windows step 4 differs, because Windows has no `execve` and cannot replace a running program.
The service process, which runs the installed program from `C:\Program Files\NetPulse`, checks the
staged file in the same way and starts it as a child process with the same arguments, in a job
object that ends the child when the service process ends. It stops the child by closing its
standard input (`NETPULSE_SUPERVISED=1` tells the child to watch it) and ends it after 25 seconds.
The installed program is never replaced; the service account cannot write to `Program Files`.
Rollback works through the service manager: a release that fails ends the service with an error
status, the recovery action starts it again, and the start count leads to the rollback of step 5.
Between the check and the start of the child the file could be changed by a process with the
rights of the service account; on Linux the same window lies between the check and `execve`.

### Containers

```bash
docker run -d --name netpulse-agent \
  --restart unless-stopped \
  --read-only \
  --cap-drop ALL --cap-add NET_RAW \
  --security-opt no-new-privileges \
  --memory 256m --cpus 0.5 --pids-limit 256 \
  -v netpulse-agent:/var/lib/netpulse \
  <agent image>
```

| Setting | Reason |
|---|---|
| `--cap-drop ALL --cap-add NET_RAW` | Docker grants a default set of capabilities. The agent needs one of them. `NET_RAW` is part of the default set, so the line removes the rest |
| `--read-only` and one volume | the image cannot be changed at runtime. Only the state directory is writable |
| `--security-opt no-new-privileges` | no gain of privileges through setuid binaries |
| Resource limits | same purpose as the systemd limits |
| A named volume for the state | the identity survives an image update. Without it every update creates a new node |
| No published port | the agent listens on nothing |

Never use `--privileged`. It enables all kernel capabilities, switches off the default seccomp
and AppArmor profiles, gives access to all host devices and makes `/sys` and the cgroup mounts
writable. None of that is needed for a ping. A measurement agent that asks for it should not be
trusted, and this one must never ask.

`--network host` is not required. It is useful on hosts where the Docker bridge has no IPv6,
because the agent can then measure over the host's IPv6 address. The price is that the container
shares the host's network namespace. The agent's address policy still refuses loopback and
private destinations.

Without `NET_RAW`, ping can still work in a container: since version 20.10 Docker sets the ping
socket sysctl inside containers so that unprivileged ICMP sockets are allowed (not when user
namespaces are enabled).

The Compose file that ships with the agent (`agent/packaging/docker-compose.yml`) differs from
the example: it runs as user `65532:65532`, grants no capability by default (`cap_add: NET_RAW`
is commented out) and sets `net.ipv4.ping_group_range` itself, so ping uses unprivileged ICMP
sockets. Its comment notes that with Docker Engine 29.9 the capability can need the
`no-new-privileges` line removed to take effect.

### Windows

The Windows service follows the same baseline with the means Windows has. `netpulse-agent service
install` (run once by an administrator, also through `install.ps1`) sets it up:

| Measure | Setting |
|---|---|
| Account | the virtual service account `NT SERVICE\netpulse-agent`. No password, not a member of Administrators, its SID `S-1-5-80-<SHA-1 of the service name>` can be named in access lists. Service SID type `unrestricted` |
| Privileges | the service configuration lists `SeChangeNotifyPrivilege` as the only required privilege, so the service manager removes all others from the token. At start the agent removes every other privilege it still finds (`agent/internal/privs`), and warns when it runs elevated |
| Program | `C:\Program Files\NetPulse\netpulse-agent.exe`, access list of `Program Files`: the service reads and runs it, cannot change it |
| Data | `C:\ProgramData\NetPulse`, protected access list (no inheritance from `ProgramData`, where every user may create files), owner Administrators. SYSTEM and Administrators full control, the service read and run. `state\` and `logs\`: the service full control as well. Nobody else. An OWNER RIGHTS entry with `READ_CONTROL` only takes from any owner the implicit right to change the list |
| Foreign files | `service install` refuses to continue when files below these directories belong to an account other than SYSTEM, Administrators, the service or the administrator who installs. Somebody could have put a node key or a configuration there before |
| State directory elsewhere | created with a protected access list for SYSTEM, Administrators and the creating account (`agent/internal/winacl`). `selftest` and `run` warn when Everyone, Users, Authenticated Users, Interactive, Network, Guests or Anonymous have any access to it, or when it has no access list |
| Configuration and state apart | `service install` refuses a state or log directory that holds the configuration: the service may write there and could otherwise change its own configuration |
| Restart | recovery actions: restart after 10, 30 and 60 seconds, reset after a day, also after an exit with an error status. Exit status 2 (invalid configuration) stops without restart |
| Shutdown | stop and pre-shutdown with a 30 second hint; the agent writes its result queue and ends |
| Logs | the log file in `logs\` (rotated at 10 MiB, one older file) and start, stop and failures in the Application event log |
| Network | outbound only, like on Linux. No firewall rule is added and no port is opened |

What Windows does not give the agent, and what follows from it:

- There is no counterpart of `ProtectSystem=strict`, `MemoryMax` or `SystemCallFilter` for a
  service. The service account can read what the Users group can read on the machine. The
  access lists protect the agent's own files; they do not sandbox the process.
- Raw sockets need administrator rights. The service has none, so raw ICMP and UDP or TCP
  traceroute are reported missing. The IP helper API covers ping and ICMP traceroute without
  privileges.
- The Windows programs are not Authenticode-signed. Their integrity rests on the SHA-256 and the
  Ed25519 release signature, which `install.ps1` and the self-update check, and on the Sigstore
  signature of `SHA256SUMS`.
- The service setup needs administrator rights and is not part of the automated tests. The unit
  tests cover the argument handling, the paths, the access lists and the hand-over to a staged
  release as a child process.

## Network policy of the agent

Code: `agent/internal/netguard`. The blocked address classes are listed in `threat-model.md`.
This section is about the order of the checks and who can change what.

### Order of checks for one measurement

1. **Type.** The module is compiled in and the type is not excluded by the operator
   (`LocalLimits.AllowedTypes`, category lists).
2. **Parameters.** `Module.Validate` checks target and parameters against the hard limits in
   `protocol/params.go`. Unknown fields that would change behaviour and values above a maximum
   are rejected with `invalid_params`. This runs when a plan is accepted and again before every
   run.
3. **Port.** `Guard.CheckPort` compares the port with `protocol.AllowedPorts` for the type.
4. **Hostname.** `Guard.CheckHost` refuses local names and names on the plan blocklist. A DNS
   measurement also passes its query name through `Guard.CheckName`: a resolver is never asked
   for a blocked name or a name below a blocked suffix.
5. **Resolution.** `Guard.Resolve` looks the name up and keeps only addresses that pass
   `Guard.CheckAddr`. If every address is refused, the measurement ends with
   `blocked_by_policy`.
6. **Address.** `Guard.CheckAddr` applies, in this order: the plan blocklist, the static policy,
   the operator's exemptions.
7. **Connect.** The module connects to the checked address through `Guard.Dialer`. Its `Control`
   hook checks the destination of the socket once more, after any resolution the standard
   library may have done.
8. **Redirects.** Each redirect starts again at step 3.
9. **Budgets.** The runtime charges the estimated cost (`Module.Cost`) against rate and traffic
   limits before the run and corrects it afterwards. A run without budget ends with
   `local_limit`.

A refusal at any step produces a result with `success = false` and the matching error class. It
is uploaded like every other result.

### Port lists

| Type | Allowed destination ports |
|---|---|
| dns | 53, 853, 443 |
| http | 80, 443, 8080, 8443 |
| tcp | 53, 80, 443, 853, 8080, 8443 |
| tls | 443, 853, 8443 |
| traceroute | 33434, 80, 443, 53 |
| ntp | 123 |
| quic | 443, 853 |

Source: `protocol.AllowedPorts`. Anchors, which are endpoints the platform operates itself, may
in addition use the ports of `netguard.AnchorPorts`, a list fixed in the agent. It holds one
entry: `throughput` may use 443 on an anchor. Throughput has no ports on any other target, so the
anchor mark from the plan opens no port beyond that one. `threat-model.md` (B3-2) explains what
the anchor mark still decides.

### Who can change the policy

| Actor | Can | Cannot |
|---|---|---|
| Controller | add blocklist entries through the plan: CIDR, single address, exact hostname, domain suffix written as `.example.org`. Opt-outs of an AS arrive as the prefixes the controller knows for it | allow anything the static policy refuses, change port lists, raise limits |
| Operator | exempt prefixes in the local configuration (`AllowPrivate`), for private measurement networks and tests. Lower every limit | be overridden by the controller |
| Nobody at runtime | | change the static policy. It is compiled in |

The blocklist wins over an operator exemption.

### Limits

Effective limits are the minimum of what the operator set (`protocol.LocalLimits`) and what the
plan grants (`protocol.PlanLimits`): concurrency, requests per second, traffic per hour and day.
The operator can also set a monthly traffic limit, restrict types and categories, and switch off
node-to-node and throughput measurements. Both are off unless the operator switches them on.

### Throughput measurements

Design: `../architecture/throughput.md`. Bandwidth tests move megabytes, so they get rules of
their own on top of the order of checks above:

| Rule | Enforced by |
|---|---|
| Off unless the node operator sets `NETPULSE_ALLOW_THROUGHPUT=1` | agent (`plan.Checker`), scheduler |
| Only against hosts in the signed list of the plan (`Plan.Throughput.Hosts`), only anchors, only port 443, only a hostname with a certificate from a public CA. `NETPULSE_THROUGHPUT_HOSTS` narrows the list locally | agent (`plan.Checker`, `netguard.AnchorPorts`, the module's TLS check) |
| The far end must answer the handshake (`GET /throughput/v1/hello`, marker header and nonce echo) before any volume moves. A third-party server gets a few hundred bytes | agent (`agent/internal/modules/throughput`) |
| Daily byte budget (default 100 MiB, at most 20 GiB), byte cap per test (default 25 MiB, at most 200 MiB), time cap per test (at most 15 s), at most 24 tests a day, 15 minutes between starts, one test at a time, backoff after failures up to 12 hours. Persisted in `state.json` | agent (`limits.ThroughputGate`), independent of the controller |
| Never on a link the agent sees as mobile or tethered, never when the plan says `MOB`, never where the agent cannot tell (Windows, macOS, containers) unless the operator sets `NETPULSE_METERED=0` | agent (`agent/internal/netclass`, `limits.ThroughputGate`) |
| Every connection through `netguard`, every address checked at connect time | agent |
| The endpoint answers only to a token minted for one node, valid as long as the plan | server (`backend/internal/throughput`) |
| Endpoint limits: 200 MiB and 20 s per request, 16 transfers per process, 4 per token, 4 and 30 requests a minute per source address, 1 GiB per node and day | server |
| Source addresses are kept in memory for the rate limit only, never logged or stored | server |

## Input validation

| Input | Rules |
|---|---|
| Agent request bodies | size limit on the wire, 4 MiB after decompression, decompression stops at the limit. Strict JSON decoding of known shapes. At most 2,000 results per batch |
| Results | result ID is a UUID. Task belongs to the node. Timestamps within 24 hours back and 2 minutes ahead. Strings are length limited (`error_detail` 200 characters, at most 16 DNS answers). Numbers are range checked. Exactly one typed detail field, matching the type |
| Agent facts (`AgentInfo`, `Capabilities`) | values from fixed sets where the protocol names them (OS, arch, runtime, profile, channel). Free strings are length limited and stripped of control characters before storage |
| Plans (server side, before signing) | parameters validated with the same code as the agent. Only approved, enabled targets. Budgets of targets and nodes respected |
| Public query parameters | ranges from the fixed list. `limit` at most 200. Filter names and `group_by` values from a fixed map. Country codes, ASNs, UUIDs parsed to their types before use |
| Admin request bodies | typed structures with explicit fields. Unknown fields are rejected. Slugs and handles match their patterns |
| User text (display names, bio, notes, report texts) | length limits, control characters removed, stored as plain text, rendered as text |
| URLs entered by users (website, webhooks, status pages) | HTTPS only, parsed, host must be a public name, fetched only through the address guard |
| Hostnames of targets | IDNA normalized to ASCII, length limited, refused if `Guard.CheckHost` would refuse them |
| CSV and RSS output | cells and text escaped for the format (`threat-model.md`, B1-8) |

Rule for all of them: validate at the boundary where the data enters, and treat it as untrusted
again where it is displayed.

## Rate limits

Values marked "config" are defaults that can be set with `NETPULSE_*` variables. Values marked
"code" are fixed in the server, and the code is authoritative. Values marked "schema" are column
defaults.

| What | Limit | Key | Source |
|---|---|---|---|
| Enrollment requests | 10 per minute | source address | config (`NETPULSE_ENROLL_REQUESTS_PER_IP_MINUTE`) |
| New nodes by public enrollment | 5 per hour | source address | config (`NETPULSE_ENROLL_NEW_PER_IP_HOUR`) |
| New nodes by public enrollment | 20 per hour | /24 or /48 | config (`NETPULSE_ENROLL_NEW_PER_PREFIX_HOUR`) |
| New nodes by public enrollment | 500 per hour | whole platform | config (`NETPULSE_ENROLL_NEW_GLOBAL_HOUR`) |
| Agent requests | token bucket sized to the heartbeat and upload intervals | node | code |
| Results per upload | 2,000, and 4 MiB | request | contract |
| Public API, anonymous | 600 requests per minute. Pages the website and the operations center render on the server count for the visitor: they pass on `X-Forwarded-For`, believed from `NETPULSE_TRUSTED_PROXIES` only | source address | config (`NETPULSE_PUBLIC_RATE_PER_MIN`) |
| Explore (`GET /measurements`), anonymous | a sixth of the anonymous limit (100 per minute) on top of the general limit | source address | code |
| Public API with key | 120 requests per minute | key | schema |
| MCP endpoint (`POST /api/admin/v1/mcp`) | 120 requests per minute | operator access token | code (`mcp.RatePerTokenPerMin`) |
| MCP endpoint, before the token is checked | 300 requests per minute | source address | code (`mcp.RatePerAddrPerMin`) |
| MCP tools that change something (token of scope write) | 30 calls per minute, on top of the request limit | operator access token | code (`mcp.RateWritesPerTokenPerMin`) |
| Public queries | 500 points per series, 20 series, 10 seconds, 1 GB | query | contract |
| Server-sent event streams | 6 at the same time | source address | code (`sse.Options.MaxPerIP`) |
| Login | 10 per minute per address, lockout after 8 failures in a row per account | address, account | code |
| Second factor codes | 6 per 5 minutes | account | code |
| Password change | 5 per 10 minutes | account | code |
| Registration, password reset mail | 5 per minute each | address | code |
| Email verification, password reset with token | 10 per minute each | address | code |
| Node claim | 5 attempts per minute | account | code (`community.Options.ClaimsPerMinute`) |
| Reports (`POST /reports`) | 5 per hour | address | code |
| Account export (`GET /me/export`) | 6 per hour | account | code |
| Handle changes | one per 30 days | account | community settings |
| Notifications | 900 seconds between two deliveries of one rule | rule | schema |
| Requests to one target | 60 per minute across all nodes, at most 50 nodes | target | schema |
| Throughput endpoint (`/throughput/v1/*`) | 30 requests per minute and 4 transfers at once | source address | code (`backend/internal/throughput`) |
| Throughput endpoint | 4 transfers at once, 1 GiB per UTC day | node (token) | code, config (`NETPULSE_THROUGHPUT_NODE_MB_DAY`) |
| Throughput endpoint | 16 transfers at once | process | config (`NETPULSE_THROUGHPUT_MAX_STREAMS`) |

Limited requests get status 429 with `Retry-After` and the `RateLimit-*` headers. Counters are
per process unless `NETPULSE_SHARED_STATE=nats` puts them into NATS
(`../architecture/scalability.md`, bottleneck 12).

The limit by source address depends on the real client address. Behind a reverse proxy that
means `NETPULSE_TRUSTED_PROXIES` must be set correctly, otherwise every client appears to come
from the proxy and shares one bucket, or clients can fake the header.

## Audit logging

| Topic | Rule |
|---|---|
| What is logged | every mutation through the admin API, every node action, sign-ins and failed sign-ins of admin sessions, changes of role, second factor, API keys and operator access tokens, enrollment token use, emergency stop and resume, key rotation, retention changes, moderation actions, manual awards |
| How | one row in `audit_logs`, written in the same transaction as the change. If the entry cannot be written, the change does not happen |
| Fields | time, actor type (`user`, `api_key`, `system`, `node`), actor ID and label, action as `entity.verb` (for example `node.quarantine`, `target.approve`), entity type and ID, source address, details |
| Details | old and new value of what changed, and the reason the actor gave. Never secrets, tokens, passwords or full keys. Key material appears as a fingerprint |
| Who reads it | `analyst` and above, at `GET /api/admin/v1/audit-logs` |
| Retention | 400 days by default, settable between 90 and 3,650 days (`retention.audit_log_days`, `PATCH /api/admin/v1/storage/retention`). The cleanup job of the `scheduler` role deletes older rows (`backend/internal/cleanup`, `../architecture/data-retention.md`) |
| Limits | the log is a table. Whoever has database access can change it. Forwarding the server log to an external store is the operator's decision |

Node lifecycle events that no person caused (status changes, renames, address changes) go to
`node_events`, not to the audit log.

## Build and supply chain

| Topic | Rule | Where |
|---|---|---|
| Go and npm dependencies | `go.sum` and `pnpm-lock.yaml` pin versions and hashes. CI installs with `--frozen-lockfile` | module roots, repository root |
| Base images | every `FROM` and every `image:` of a third party is pinned as `tag@sha256:<digest>` of the multi-arch index, also the Dockerfile frontend in `# syntax=` | `backend/Dockerfile`, `agent/Dockerfile`, `apps/*/Dockerfile`, `tests/e2e/target/Dockerfile`, `tests/load/Dockerfile`, `infrastructure/docker/compose*.yml`, `tests/e2e/compose.yml`, `tests/load/compose.yml` |
| GitHub Actions | pinned by commit SHA, the version as a comment | `.github/workflows/*.yml` |
| Updates | Dependabot opens grouped pull requests once a week for Go modules, the pnpm workspace, base images in Dockerfiles and Compose files, and actions. It changes tag and digest, or version and commit, together | `.github/dependabot.yml` |
| Known vulnerabilities | `govulncheck` for `protocol`, `agent` and `backend` (only code that is called counts), `pnpm audit --prod --audit-level high`. On every pull request, on `main` and every Monday | `.github/workflows/supply-chain.yml`, govulncheck pinned in `.github/tools/go.mod` |
| Reproducible agent | the agent is built twice from copies at different paths with empty build caches and the flags of the release (`CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, `-ldflags`) for `linux/amd64`, `linux/arm64`, `linux/arm`, `windows/amd64` and `windows/arm64`. The SHA-256 must match | `.github/scripts/reproducible-agent.sh`, same workflow |
| Release artifacts | SPDX bills of materials, build provenance of the images, Sigstore signatures of images and the checksum file, Ed25519 signatures of the agent builds for Linux and Windows. The Windows zip archives hold the signed programs byte for byte, are built with fixed time stamps, and are listed in the checksum file | `.github/workflows/release.yml`, "Agent updates" above |

Limits:

- Dependabot does not update the digest in `# syntax=` lines. Update it by hand with
  `docker buildx imagetools inspect docker/dockerfile:1`.
- The images used only by tests in Go code (`buildpack-deps:bookworm-curl` in
  `backend/internal/installer/container_test.go`, `buildpack-deps:bookworm-scm` in
  `backend/internal/updater/container_test.go`) are pinned by digest in the code. Dependabot
  does not see them; update them by hand like the `# syntax=` lines.
- The images of agent and server are built twice per check and compared byte for byte
  (`.github/scripts/reproducible-images.sh`, time stamps from `SOURCE_DATE_EPOCH` with
  `rewrite-timestamp`, without attestations). The release workflow uses the same time stamps; its
  attestations (SBOM, provenance) describe the build and are not reproducible. The images of
  website and operations center are not reproducible: Next.js writes a random build ID and a
  random key for Server Actions into each build, and a key derived from public source would
  protect nothing.
- A release built with another Go patch version than a rebuild gives different bytes.
  `go version -m netpulse-agent-linux-amd64` shows the version used.
- Security updates of Dependabot are a repository setting, not part of this file.

To rebuild a published agent and compare it: check out the tag, use the Go version that
`go version -m` shows, and run the build line of `release.yml` with the same version, commit,
release keys and update hosts.

## Server updates from the operations center

A super administrator can update a Compose installation from the page Update of the operations
center. The work is done by the host updater (`infrastructure/updater/netpulse-updater.sh`), a
root program on the Docker host that `infrastructure/install-server.sh` installs with systemd:
a path unit that starts it when an update request appears, and a timer that asks GitHub for the
newest release every 6 hours. Operation: `../operations/deployment.md`, section "Updates".
Threats: `threat-model.md`, B9.

The design keeps the server as unprivileged as before:

- The server container gets no Docker socket, no host PID namespace, no capability and no
  writable root file system. It stays `read_only` with `cap_drop: ALL`.
- Server and host updater share one directory and nothing else
  (`NETPULSE_UPDATER_HOST_DIR`, default `/var/lib/netpulse-updater`). `state/` belongs to root
  and is mounted read-only into the container: heartbeat, newest release, status and history.
  `request/` belongs to the server user (uid 65532, mode 0700): the server writes
  `request.json` there. `work/` is root only (lock, a copy of `.env` during an update, the log
  of the running update).
- The request is untrusted. The updater moves it into `work/` before it reads it, refuses a
  symbolic link, a directory, a file with more than one link and anything over 4 KiB, and takes
  exactly two values from it: an ID that must be a UUID and a version that must match
  `X.Y.Z` (digits only). Nothing from the request reaches a shell unquoted, and nothing else
  in it changes what runs.
- The version must be a published GitHub release of the repository in
  `NETPULSE_REPOSITORY_URL`: not a draft, not a pre-release, not older than the version of the
  server image in `.env` (the same version repairs). Its `release-manifest.json` must verify with
  `NETPULSE_RELEASE_KEY`, and every build in it must name the same source commit. The git tag
  `vX.Y.Z` in the checkout must point at that commit, before and after
  `install-server.sh --update` ran. A request that fails a check changes nothing.
- These checks run in a throwaway container of the installed server image
  (`netpulse-server update-check`): read-only, without capabilities, as uid 65532, without the
  data volume and without the databases. The code that checks is the code already trusted on
  this host, not code from the new release.
- Before the update the updater runs `scripts/backup.sh` (on by default,
  `NETPULSE_UPDATER_BACKUP`). A failed backup stops the update. The newest 3 of these backups are
  kept (`NETPULSE_UPDATER_BACKUP_KEEP`), so repeated requests cannot fill the disk with backups.
- When the new version does not become healthy and has not changed the database schema, the
  updater restores `.env` and the checkout and starts the old images again. When the schema
  changed, it does not: an old server must not run against a newer schema (ADR 0012). The status
  then names the backup to restore.
- One update at a time (`flock`). The admin API refuses a request while one is requested or
  running, and writes an audit row (`system.update_request`) in the transaction of the request.
- The status the updater writes carries the last 60 log lines only of a failed update, after
  passwords, tokens, keys and credentials in URLs were removed by pattern.

Limits:

- The release key signs the agent builds and, through the commit they name, the source of the
  release. The container images are pulled by tag from the registry and are not bound to that
  signature. The images carry keyless Sigstore signatures, which the updater does not check.
- Whoever holds the release key can now also make servers that use the updater install a
  release (B7-1).
- Draft and pre-release flags come from GitHub. The signature does not cover them.
- A compromised server process can request an update or a repair of a signed release at any time.
  That restarts the stack: it costs availability, not integrity.

## Emergency procedures

Each runbook names who may act, what to do, how to verify it and how to get back.

### Global emergency stop

Use when: the platform is sending traffic it should not send, a plan is wrong at scale, the
controller is suspected to be compromised, or a third party reports harm and the cause is
unclear.

1. Any operator: in the operations center open Measurements, Scheduler and choose "Emergency
   stop", or call `POST /api/admin/v1/scheduler/emergency-stop`. Give a reason.
2. Effect on the server: the scheduler stops making assignments. Every node gets the command
   `emergency_stop` in its pending commands.
3. Effect on the agents: with the next heartbeat (30 to 60 seconds) the agent stops at once,
   drops its plan and reports the state `stopped`. It keeps sending heartbeats.
4. Verify: `GET /api/admin/v1/scheduler` shows `emergency_stop: true`. The node list filtered by
   agent state shows how many nodes confirmed. Measurements per second on the overview fall to
   zero.
5. Nodes that cannot reach the controller keep running their plan until it expires, at most 6
   hours after it was issued. There is no faster way to reach them.
6. Find and fix the cause. Write it into the audit entry.
7. A super administrator lifts the stop with `POST /api/admin/v1/scheduler/resume`. Agents get
   `resume`, fetch a new plan and continue.

The stop does not need the scheduler, ClickHouse or NATS. It needs PostgreSQL and one `api`
process. If the API itself is the problem: stop the server. Without a controller every agent
goes quiet when its plan expires.

### Revoking a node

Use when: a node's key is believed stolen, a node is used for abuse, or an operator asks for it.

1. An operator opens the node and chooses "Revoke", or calls
   `POST /api/admin/v1/nodes/{id}/actions` with `{"action": "revoke", "reason": "..."}`.
2. In one transaction: `node_identities.revoked_at` is set, `nodes.status` and `trust_level`
   become `revoked`, active assignments are deactivated, the command `revoked` is queued, an
   audit entry and a node event are written.
3. From that moment every signed request of that identity is answered with `revoked`. The agent
   stops permanently.
4. Verify: the node shows `revoked`, and no new rows arrive in `measurements` for its ID.
5. Decide about the data. For fabricated data, see the rebuild option in `../trust.md`. For a
   stolen key, results since the suspected theft are suspect.

Revocation is final. A returning operator installs the agent again and gets a new node. For a
reversible measure use `quarantine`, which keeps the identity.

### Rotating the controller signing key

See "Rotation procedures". In an emergency, start with the emergency stop.

### Responding to an abuse report

The full process is in `abuse-and-opt-out.md`. In short:

1. A report arrives at `POST /api/v1/reports` or by mail and is recorded in `abuse_reports`.
2. Within one working day an operator reads it. If it names an address, prefix or domain that
   the platform measures: add a blocklist entry first (`POST /api/admin/v1/blocklist`), then
   investigate. Stopping is cheap.
3. Find what was measured: target, plans, nodes, request rate (`GET /api/admin/v1/assignments`,
   Explore). Compare with the target's budget.
4. If a node misbehaved outside its plan: quarantine it and inspect its results. If a plan was
   wrong: pause the plan. If the cause is unknown and traffic continues: emergency stop.
5. Answer the reporter with what was measured, since when, why, and what was changed.
6. Set the report to `resolved` with a resolution text.

### Withdrawing a release

Use when: a release breaks nodes, misreports, or has a security bug.

1. An administrator sets the release to `withdrawn` (`PATCH /api/admin/v1/releases/{id}` with
   `status: withdrawn`). This aborts its running and paused rollouts in the same step. A rollout
   that fails too often has already been paused by the controller.
2. The controller stops offering it within 15 seconds (the offer cache). Nodes that have not
   updated stay where they are. A node that has downloaded it but not started it yet still
   starts it.
3. Nodes that already run it: they are not downgraded. Publish a fixed release with a higher
   version and roll it out, starting with the affected nodes.
4. If the release is harmful, pause the affected nodes meanwhile (bulk action `pause` filtered
   by version).
5. Verify with the version distribution on the overview (`AdminOverview.agent_versions`).
6. If the release was not built by the project: treat it as a release key compromise.

### Suspected leak of `NETPULSE_SECRET_KEY` or of a database dump

1. A dump without the key: password hashes, addresses of nodes and users' email addresses are
   exposed. Sealed secrets are not. Node identities cannot be forged. Inform affected people
   (`../privacy.md`), force password resets, revoke all sessions and API keys.
2. A dump with the key, or the key alone with database access: additionally treat controller
   keys, TOTP secrets, notification credentials and the source credentials saved in the
   operations center (Cloudflare Radar, PeeringDB, Hetzner) as known. Revoke those tokens at
   the provider. Follow "Controller signing key, after a compromise".

## Secure defaults checklist for a deployment

Before the first node enrolls:

- [ ] `NETPULSE_SECRET_KEY` is 32 random bytes, generated for this installation, and stored
      outside the server as well.
- [ ] PostgreSQL, ClickHouse and NATS have no published ports. They are reachable only from the
      server's network.
- [ ] The default passwords of the development Compose file are not in use anywhere.
- [ ] NATS has credentials if it is reachable from more than one host.
- [ ] All public hosts are HTTPS only. HTTP redirects to HTTPS.
- [ ] `NETPULSE_TRUSTED_PROXIES` lists exactly the addresses of the reverse proxy. Not empty
      behind a proxy, not `0.0.0.0/0`.
- [ ] `/metrics` is not reachable from the Internet. The proxy does not route it, or
      `NETPULSE_METRICS_TOKEN` is set.
- [ ] `NETPULSE_PUBLIC_ENROLLMENT` is `false` until the operators are ready to review nodes.
- [ ] `NETPULSE_DEMO_MODE` is `false`.
- [ ] The first super administrator has a second factor and recovery codes stored safely.
- [ ] A second super administrator exists, so that one lost device does not lock everyone out.
- [ ] Backups run and one restore was tested (`../operations/backup-restore.md`).
- [ ] The emergency stop was tried once with a test node.
- [ ] Alerts for ingest lag, scheduler and mass offline are connected to a channel somebody
      reads (`../operations/monitoring.md`).
- [ ] The opt-out address on the measurement information page reaches a person.
- [ ] If throughput measurements are offered: the role `throughput` runs behind a proxy with a
      public certificate on port 443, `NETPULSE_THROUGHPUT_TOKEN_KEY` is set on a separate
      throughput host instead of the secret key, and the proxy does not compress or cache
      `/throughput/v1/*` (`../architecture/throughput.md`).
- [ ] The server's clock is synchronized. Agent requests are rejected outside 90 seconds, and
      agents follow the server's time by at most 10 minutes.

## Responsible disclosure

The policy is `SECURITY.md` in the repository root: how to report (GitHub private
vulnerability reporting for the code, the contact in `security.txt` for a running
installation), response times, supported versions, scope and rules for testing. It names no
person and no address of the project. Private vulnerability reporting is a setting of the
GitHub repository and must be switched on by its owner.

### security.txt

`apps/web` serves `/.well-known/security.txt` (RFC 9116) from configuration
(`apps/web/src/app/.well-known/security.txt/route.ts`, built in `apps/web/src/lib/securityTxt.ts`,
with tests):

| Field | Source |
|---|---|
| `Contact` | `NETPULSE_SECURITY_CONTACT`: e-mail addresses (sent as `mailto:`) or `mailto:`, `https:` or `tel:` URIs, comma separated. Anything else is dropped |
| `Expires` | computed per request: the start of the current UTC day plus 90 days |
| `Policy` | `NETPULSE_SECURITY_POLICY_URL`, only an `https` URL |
| `Canonical` | `NETPULSE_PUBLIC_URL` plus `/.well-known/security.txt`, only when it is `https` |

Without a valid contact the route answers 404. The project has no address to put there, and an
invented one would send reports nowhere. The file is not signed.
