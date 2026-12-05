# Authentication, roles and the first administrator

Implementation: `backend/internal/auth`. Routes: `docs/api/contract.md`, machine readable in
`backend/api/openapi.yaml`.

## First administrator

There is no default account and no default password.

1. Set `NETPULSE_BOOTSTRAP_EMAIL` to the address of the first administrator and start the server.
   The server reads it into `auth.Options.BootstrapEmail` (`backend/cmd/netpulse-server/api.go`)
   and calls `auth.Service.EnsureBootstrapAdmin` once after the migrations.
2. When the `users` table is empty, the server creates one account with the role
   `super_administrator` and a random one-time password (24 characters, 120 bits). The password is
   written to the server log exactly once, at level WARN, in the attribute `one_time_password` of the
   message "first administrator created". It is stored only as a hash. If the line is lost, delete
   the row from `users` and restart: the account is created again with a new password.
3. Sign in to the operations center with the address and the one-time password
   (`POST /api/admin/v1/auth/login`). The session answers every route except the session endpoints
   with `403 password_change_required` until the password is changed
   (`POST /api/admin/v1/auth/password/change`).
4. Set up the second factor: `POST /auth/mfa/setup` returns the TOTP secret and a provisioning URI
   for an authenticator app, `POST /auth/mfa/enable` with a current code enables it and returns ten
   recovery codes. They are shown once. Until then the admin API answers `401 mfa_required`.
5. Invite everyone else with `POST /api/admin/v1/users`. An invited account has no password: the
   user sets one through the mailed link.

When users exist already, the option has no effect. Two servers that start at the same moment
create one account (advisory lock). The creation is recorded in the audit log (`user.bootstrap`).

## Passwords

- Hash: argon2id, 19 MiB memory, 2 passes, 1 thread, 16 byte salt, 32 byte key (the OWASP minimum
  configuration). The parameters are part of the stored hash. A hash made with weaker parameters
  than the configured ones is replaced at the next successful login.
- Rules: 10 to 128 characters, not the email address. No composition rules. There is no check
  against lists of known passwords.
- A login for an address that does not exist runs a verification against a dummy hash, so the
  response time does not say whether the address is registered. The answer is the same
  `401 unauthenticated` in both cases.
- Eight wrong passwords in a row lock the account for 15 minutes. Login attempts are also limited to
  10 per minute per client address (IPv6: per /64).

## Sessions

- Session cookies `np_session` and `np_admin_session`: 256 random bits, `HttpOnly`, `Secure`, `SameSite=Lax`. The database stores
  only the SHA-256 of the token.
- Two scopes with separate cookies, both on path `/`: `web` (`np_session`, 14 days idle, 30 days
  absolute) and `admin` (`np_admin_session`, 1 hour idle, 12 hours absolute). The path is `/`
  because the apps check the session while they render a page, with the cookies the browser sends
  for that page. Two names keep both sessions apart on one host (development). A cookie of the
  former paths (`/api/v1`, `/api/admin/v1`) is expired at the next sign-in. A contributor account
  cannot open an admin session.
- The token is replaced when the privileges of the session change (after the second factor, after a
  password change). Enabling a second factor, changing or resetting the password, a role change and
  disabling an account end the other sessions of the account.
- `GET /auth/sessions` lists the own sessions, `DELETE /auth/sessions/{id}` ends one,
  `POST /auth/logout` ends the current one.

## CSRF

Every request with a method other than GET, HEAD or OPTIONS must carry the header `X-NP-CSRF: 1` and
an `Origin` (or, without one, a `Referer`) that matches a configured site URL: the public and the
admin URL for the public API, the admin URL only for the admin API. Otherwise `403 forbidden`.
Cross-origin readers of the public API get `Access-Control-Allow-Origin: *` without credentials for
GET; credentials are only allowed for the configured origins.

## Second factor

- TOTP (RFC 6238, SHA-1, 6 digits, 30 s), one step of clock drift accepted. A code that was accepted
  cannot be used again (the last accepted time step is stored).
- The secret is stored encrypted: AES-256-GCM with a key derived from `NETPULSE_SECRET_KEY`, bound to
  the user ID.
- Ten recovery codes, stored as keyed hashes, each usable once.
- Six attempts per five minutes per account.
- Required for `administrator` and `super_administrator`: without an enabled and presented factor
  the admin API answers `401 mfa_required` on everything but the session endpoints. Other roles may
  enable it; once enabled it is required at every login.
- An administrator who lost the device is reset by someone allowed to manage the account
  (`POST /api/admin/v1/users/{id}/reset-mfa`).
- `POST /auth/mfa/disable` (password and code) switches the own TOTP off. A role that requires a
  second factor may do so only while it has a passkey left. `POST /auth/mfa/recovery-codes`
  replaces the recovery codes after a TOTP code or a passkey check (`challenge_id` and
  `credential` from `POST /auth/mfa/passkey/begin`).
- `GET /auth/mfa` lists the factors of the own account: TOTP on or off, number of passkeys, how
  many of them work on this site, recovery codes left, the passkey site, and whether the role
  requires a factor. It answers before the second factor was presented, so the sign-in form can
  offer the right ones.
- `POST /api/admin/v1/users/{id}/reset-mfa` removes TOTP, recovery codes and passkeys.

## Passkeys (WebAuthn)

Implementation: `backend/internal/auth/passkeys.go` with `github.com/go-webauthn/webauthn`
(BSD-3-Clause, pure Go). Tables `webauthn_credentials` and `webauthn_challenges` (migration 0018).

- Relying party: the host of `NETPULSE_PUBLIC_URL` for the website. The operations center uses the
  same id when the host of `NETPULSE_ADMIN_URL` is that host or a subdomain of it, its own host
  otherwise. `localhost` is the exception: it is no registrable domain, browsers refuse it as id on
  `admin.localhost`, so a subdomain of `localhost` keeps its own host. Then a passkey made on the website does not work in the operations center: each site
  lists all passkeys of the account and marks those of the other site (`usable_here: false`). The
  URL must be `https` with a domain name, or `http://localhost`. Without a usable URL the passkey
  routes answer `503`.
- Passkeys are discoverable credentials (resident key required), without attestation. Signing in
  with a passkey (`POST /auth/passkeys/login/begin`, then `/finish`) needs user verification on the
  authenticator and counts as both factors. As second factor after the password
  (`POST /auth/mfa/passkey/begin`, then `/verify`) presence is enough.
- Each ceremony stores its challenge in `webauthn_challenges`: valid five minutes, used once,
  bound to purpose, site, account and session. It is marked used before the answer is checked, so
  a wrong answer uses it up. Expired rows are deleted when new ones are written.
- The signature counter must grow. A passkey whose counter did not grow is marked
  (`clone_warning_at`, audit `auth.passkey_clone_warning`) and refused from then on. The owner sees
  the mark and deletes the passkey.
- Creating a passkey (`POST /auth/passkeys/register/begin` with the password, then `/finish` with a
  name) and deleting one (`DELETE /auth/passkeys/{id}` with the password) need a session that has
  presented its second factor, or an account without one. At most 20 passkeys per account, 10
  creations per 10 minutes. The first second factor of an account also creates ten recovery codes,
  shown once, and ends the other sessions.
- Deleting the last factor of an account clears its recovery codes and ends the other sessions.
  For `administrator` and `super_administrator` the last factor cannot be deleted (`409`).
- A passkey satisfies the second factor that these roles require in the admin scope.
- Rate limits: 30 begins per minute per client address; the finish of a sign-in counts against the
  login limit. A passkey sign-in of a disabled or unverified account is refused. The lock after
  wrong passwords does not apply to passkeys.
- Audit: `auth.passkey_registered`, `auth.passkey_renamed`, `auth.passkey_deleted`,
  `auth.passkey_clone_warning`, `auth.login` and `auth.mfa_verified` with `method: passkey`.
- The account export lists the passkeys (name, site, synced, created, last used), the account
  deletion removes them with the account.
- In demo mode no ceremony runs: the routes answer `503` with a note, the apps show it.

## Registration, verification, password reset

- `POST /api/v1/auth/register` (only with public registration enabled) answers `202` whether or not
  the address is already registered. A new account is `pending_verification` and cannot sign in until
  the mailed link was used (`POST /auth/verify-email`, valid 48 hours). There is no bypass.
- `POST /auth/password/forgot` answers `202` for every address. The link (`POST /auth/password/reset`)
  is valid one hour and works once. A reset ends all sessions, confirms the address and lifts a lock.
- Tokens are 256 random bits; the database stores their SHA-256.
- Mail goes through the `auth.Mailer` interface: `auth.NewSMTPMailer` (STARTTLS, implicit TLS or
  none) or `auth.LogMailer` for development, which writes the mail to the log instead of sending it.
  Mails are sent after the response, so a slow relay does not reveal which addresses exist.

## API keys

- Form `np_<prefix>_<secret>`, sent as `Authorization: Bearer ...`. The 8 character prefix is public
  and identifies the key in lists; the database stores the SHA-256 of the whole key.
- A key never grants more than reading public data. Scopes: `read` (public API with the key's own
  rate limit) and `explore` (`GET /api/v1/measurements`). A key is not an identity for `/me` or the
  admin API.
- Each key has its own rate limit per minute (default 120), an optional expiry and `last_used_at`.
  An account holds at most ten active keys. Rotation creates a new key with the same settings and
  revokes the old one in one transaction. A key that has expired is not rotated (`409 conflict`).

## Roles and permissions

Roles are ordered: `contributor < analyst < operator < administrator < super_administrator`. Each
permission has a lowest role that holds it; higher roles inherit. The map is code
(`backend/internal/auth/rbac.go`) and is returned by `GET /api/admin/v1/roles`.

| From role | Permissions |
|---|---|
| contributor | `me.read`, `me.write` |
| analyst | `nodes.read`, `targets.read`, `plans.read`, `measurements.read`, `incidents.read`, `routing.read`, `coverage.read`, `system.read`, `community.read`, `users.read`, `audit.read`, `settings.read`, `releases.read`, `notifications.read`, `apikeys.read`, `enrollment.read`, `views.write` |
| operator | `nodes.write`, `groups.write`, `targets.write`, `targets.review`, `blocklist.write`, `plans.write`, `scheduler.run`, `scheduler.emergency_stop`, `jobs.write`, `campaigns.write`, `incidents.write`, `routing.write`, `discovery.sync`, `reports.write`, `community.write` |
| administrator | `users.write`, `settings.write`, `policies.write`, `releases.write`, `enrollment.write`, `apikeys.write`, `notifications.write`, `storage.write` |
| super_administrator | `roles.write`, `scheduler.emergency_reset`, `keys.rotate`, `system.update` |

- An analyst reads everything in the admin API and changes nothing, with one exception:
  `views.write` covers the analyst's own saved views, which are working state of the user and not a
  change to the system.
- An administrator manages accounts below administrator and assigns roles below administrator. Only
  a super administrator manages administrators. Nobody changes the own role or status. The last
  active super administrator cannot be demoted, disabled or deleted.
- Each route of the admin API names its permission in the OpenAPI document (`x-permission`).

## Audit log

Every mutation of the admin API and every security event (login, failed login, lock, logout, second
factor changes, password changes and resets, key creation, rotation and revocation, role changes,
the bootstrap) writes a row to `audit_logs` in the transaction of the change: actor, action, entity,
client address, and a details object with the changed fields as `{from, to}`. Values of keys that
name secrets (password, secret, token, key hash, recovery, TOTP, credentials, channel configuration)
are replaced by `[redacted]` before the row is written.

## Notification channel configuration

`notification_channels.config_enc` holds the JSON configuration (address, webhook URL, tokens)
encrypted with AES-256-GCM. The key is derived from `NETPULSE_SECRET_KEY` for the purpose
`notification-channel-config` (`auth.NewChannelBox`), the additional data is the channel ID in
canonical text form (`auth.SealChannelConfig`, `auth.OpenChannelConfig`). No API response returns a
configuration: responses carry `config_summary` (the address, or the host of a URL). The API accepts
only `https` URLs to hosts that are not obviously internal. The component that delivers
notifications must check the resolved address again when it connects.
