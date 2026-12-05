# Rotating `NETPULSE_SECRET_KEY`

`NETPULSE_SECRET_KEY` seals the reversible secrets in PostgreSQL. This page says what depends on
it, how to replace it without downtime and what a rotation cannot fix. The security reasoning is
in `../security/security-concept.md`, section Cryptography.

## What the key protects

| Stored value | Column | How | After a rotation |
|---|---|---|---|
| private keys that sign agent plans | `controller_keys.private_key_enc` | AES-256-GCM, key derived with HKDF-SHA-256, label `netpulse/seal/v1` | re-sealed by `rekey` |
| notification channel settings (webhook URLs and secrets, chat tokens, mail recipients) | `notification_channels.config_enc` | same sealer | re-sealed by `rekey` |
| TOTP secrets of the second factor | `users.totp_secret_enc` | AES-256-GCM, key derived with HMAC-SHA-256, label `netpulse/v1/enc/totp`, bound to the user ID | re-sealed by `rekey` |
| credentials of external sources saved in the operations center (Cloudflare Radar, PeeringDB, Hetzner, RouteViews collectors) | `source_credentials.value_enc` | AES-256-GCM, key derived with HMAC-SHA-256, label `netpulse/v1/enc/source-credential`, bound to `<source>/<key>` | re-sealed by `rekey` |
| recovery codes of the second factor | `users.recovery_codes_hash` | HMAC-SHA-256, key derived with label `netpulse/v1/mac/recovery` | cannot be moved, see below |

Not affected: passwords (argon2id), session tokens, API keys, enrollment tokens, claim codes and
mail tokens (SHA-256 without a key), node identities and request signatures (Ed25519 keys of the
nodes), CSRF protection (header and origin check). A rotation does not end sessions.

The command `netpulse-server rekey` knows the four sealed columns. A test
(`TestSealedColumnsCoverSchema` in `backend/cmd/netpulse-server`) fails when a migration adds a
column ending in `_enc` that the command does not know.

## The key ring

| Variable | Meaning |
|---|---|
| `NETPULSE_SECRET_KEY` | the current key. It seals every new value and opens values it sealed |
| `NETPULSE_SECRET_KEY_PREVIOUS` | optional. Former keys, comma separated, same format. They only open values. They never seal |

A server with both variables reads everything sealed with any of the keys. It starts only when
every key in both variables is 32 bytes of valid base64. Error messages name the position of a
bad key in the list, never the key.

## Planned rotation

The commands below assume the Compose stack of `deployment.md`. With Coolify, change the
variables in the service settings and run the command in the terminal of the server container.

1. **Make a new key** and store it in the password manager next to the old one:

   ```bash
   openssl rand -base64 32
   ```

2. **Give every server process both keys.** In `.env`, or in each process with a subset of
   `NETPULSE_ROLES`:

   ```bash
   NETPULSE_SECRET_KEY=<new key>
   NETPULSE_SECRET_KEY_PREVIOUS=<old key>
   ```

   Restart all server processes (`docker compose -f infrastructure/docker/compose.yml up -d
   server`). From now on new values are sealed with the new key. A process that still runs with
   only the old key cannot read them, so do not leave one behind.

3. **Count first.** The dry run changes nothing:

   ```bash
   docker compose -f infrastructure/docker/compose.yml exec server /netpulse-server rekey -dry-run
   ```

4. **Re-seal.**

   ```bash
   docker compose -f infrastructure/docker/compose.yml exec server /netpulse-server rekey
   ```

   The command walks each column in primary key order, 500 rows per transaction
   (`-batch N` changes that). Each transaction locks its rows, so a server writing the same row
   waits for it. Values the new key already opens stay as they are, so the command can be
   repeated at any time. It prints one line per column and writes one entry
   `secret_key.rekey` with the counts to the audit log (not for a dry run):

   ```
   COLUMN                               TOTAL  RESEALED  CURRENT UNREADABLE
   controller_keys.private_key_enc          2         2        0          0
   notification_channels.config_enc        14        14        0          0
   users.totp_secret_enc                    5         5        0          0
   source_credentials.value_enc             2         2        0          0
   ```

   The numbers are an example. The dry run names the third column `TO RESEAL`.

   `UNREADABLE` counts values that no configured key opens. The command lists their primary
   keys, leaves them unchanged and exits with status 1. They were sealed with a key that is
   neither the current one nor in `NETPULSE_SECRET_KEY_PREVIOUS`, for example from a backup of
   an older rotation. Add that key to `NETPULSE_SECRET_KEY_PREVIOUS` and run the command again.

5. **Decide about recovery codes.** The command ends with the number of accounts whose recovery
   codes still depend on an older key (see below). Either wait until it reaches 0, or accept
   that these codes stop working in step 6. The accounts keep their authenticator app and can
   create new codes on the website (account, security). An account that has lost the app and has only old
   codes needs an administrator: `POST /api/admin/v1/users/{id}/reset-mfa` (Operations Center,
   page `users`).

6. **Remove the old key.** Delete `NETPULSE_SECRET_KEY_PREVIOUS` and restart the server
   processes. A last `rekey -dry-run` must show `TO RESEAL 0` and `UNREADABLE 0` in every
   column.

7. **Keep the old key with the old backups.** Dumps made before step 4 hold values sealed with
   the old key. Store the old key next to them for as long as they are kept. To restore such a
   dump: start the server with the current key and the old key in
   `NETPULSE_SECRET_KEY_PREVIOUS`, run `rekey`, then remove the old key
   (`backup-restore.md`).

## Recovery codes

A recovery code is stored as an HMAC, not sealed. Without the code itself the HMAC cannot be
recomputed under a new key, so `rekey` cannot move it. The strategy:

- Every new hash names its key: `<key id>:<hex>`. The key id is the first 4 bytes of an HMAC
  of a fixed label under the recovery key. It identifies the key and reveals nothing usable
  about it.
- When a code is used, the server checks it against every key of the ring. Hashes made before
  the key id existed (plain hex) are checked against every key as well.
- `rekey` counts the accounts with at least one code that does not carry the id of the current
  key. Hashes without a key id always count, because their key cannot be told.
- New codes (enabling the second factor, renewing the codes) are always bound to the current
  key.

## After a leak

Re-sealing protects values that the old key will open from now on. It does not help when the
values themselves are known. If the key leaked together with a database dump, or the key alone
with access to the database:

1. Rotate the key as above, without waiting in step 5.
2. Replace the controller key at once (`../security/security-concept.md`, "Controller signing
   key, after a compromise").
3. Treat TOTP secrets as known: reset the second factor of every account
   (`reset-mfa`), so that each person sets it up again.
4. Treat channel settings as known: replace webhook secrets, chat tokens and webhook URLs at
   the receiving services, then in the channels.
5. Follow "Suspected leak of `NETPULSE_SECRET_KEY` or of a database dump" in
   `../security/security-concept.md`.

## Tests

- `backend/internal/platform`: `TestSealerKeyRing`, `TestParseSecretKeyList` and `TestRekey`
  (batches, dry run, repeated run, unreadable values, against a throwaway database).
- `backend/internal/auth`: `TestBoxKeyRing` and `TestSecretKeyRotation` (TOTP and recovery codes
  across a rotation, codes without key id, counting).
- `backend/cmd/netpulse-server`: `TestRekeyCommand` (all four columns, the new key alone opens
  everything afterwards, audit entry, exit on unreadable values) and
  `TestSealedColumnsCoverSchema`.

The procedure has not been run on a production installation.
