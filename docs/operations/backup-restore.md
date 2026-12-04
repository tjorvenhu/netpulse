# Backup and restore

What to back up, how, how to restore, how to test a restore, and what happens to the agents in
the field when a restore is not possible.

## How these scripts were tested

`scripts/backup.sh` and `scripts/restore.sh` are provided in `scripts/`. The author of this
document ran them twice, each time against a throwaway Compose project that was removed
afterwards.

**First run,** with a self-made Compose file for PostgreSQL 18.7 and ClickHouse 26.8, the 0001
migrations, 25 nodes with identities, one sealed controller key and 20,000 measurement rows:

- backup, loss of both volumes, restore into empty databases: the state afterwards was
  identical (row counts, hashes of node and identity rows, the sealed key bytes, the migration
  tables, all indexes, a checksum over the raw measurements, and the merged rollup values),
- a second restore over databases that already held data gave the same result,
- after the restore the materialized views still fed the rollups, and nothing was counted
  twice,
- the failure paths were tried: missing confirmation, damaged archive (checksum), missing
  backup disk, wrong database name.

**Second run,** with the Compose file of the repository (`infrastructure/docker/compose.yml`
as merged from the controller core), the server image built from `backend/Dockerfile`, and the
backup disk file and override exactly as printed in this document:

- the stack started and `/readyz` reported ready,
- backup with a running server, then `down -v` (all volumes gone), stores started alone,
  restore, server started: `/readyz` reported ready again, and node rows, identity keys, row
  counts, the measurement checksum and the rollup counts were identical to before,
- a server started with a different `NETPULSE_SECRET_KEY` on the restored data exited with
  `controller key ... cannot be opened with NETPULSE_SECRET_KEY`. The correct key is therefore
  proven by a successful start,
- a restore over the live stack with `RESTORE_STOP_SERVICES="server"` stopped the server,
  restored, started it, and it became ready with identical data.

What was **not** tested: a production installation, data of realistic size (the archives were
under one megabyte), agents connected during backup or restore, the web and admin services, a
restore into a newer server version with additional migrations, and Coolify. Run the restore
test below on your own installation before you rely on the scripts.

## What to back up

| Data | Where | Importance | If lost |
|---|---|---|---|
| `NETPULSE_SECRET_KEY` | your `.env` or the service settings. Not in any database | critical | the sealed columns in PostgreSQL cannot be opened. The server refuses to start, because it cannot read its plan signing key |
| PostgreSQL | volume `pgdata` | critical | node identities, the plan signing key, accounts, the target registry, plans, incidents, the audit log and the community data are gone. See "If PostgreSQL is lost" |
| ClickHouse | volume `chdata` | important | measurement history and rollups are gone. New data arrives as soon as agents upload again. Daily rollups reach back without limit, and that history cannot be measured again |
| NATS | volume `natsdata` | none | results that were accepted but not yet written to ClickHouse are lost. Minutes of data at most |
| Configuration | `.env`, proxy configuration, the ClickHouse backup disk file | important | must be written again by hand |
| GeoIP databases | downloaded files | none | downloaded again |

PostgreSQL is the part that cannot be rebuilt. It is small: megabytes to a few gigabytes. Back
it up often.

ClickHouse is large and partly reproducible: the rollups are derived from raw results, but raw
results expire after 7 days, so after that the rollups are the only copy.

NATS is a buffer. It is not backed up on purpose. A restored stream would replay results that
may already be in ClickHouse.

### The secret key

`NETPULSE_SECRET_KEY` is not in the backup, by design. Whoever has both the dump and the key
can sign plans for every node and read every sealed secret.

- Keep the key in a password manager or a secrets store, separate from the backups.
- A backup can only be used with the key that was in force when it was made. If you rotate the
  key, keep the old one for as long as you keep backups from before the rotation. Such a backup
  can be restored under the current key: start with the current key and the old one in
  `NETPULSE_SECRET_KEY_PREVIOUS`, run `netpulse-server rekey`, then remove the old key
  (`secret-key-rotation.md`).
- The restore test below is also the test that your copy of the key is correct.

### What a backup contains

A backup directory holds personal data and secrets, even without the key:

- addresses and locations of nodes, email addresses of users,
- password hashes (argon2id) and hashes of API keys,
- sealed secrets (useless without the key, valuable with it),
- `postgres-globals.sql` with the database role and the hash of its password.

Treat it like the database itself. Restrict the directory to root. Encrypt it before it leaves
the host, with a backup tool that encrypts on the client. Deleted personal data lives on in
backups until they expire, so the backup retention is part of your answer to a deletion request
(`../privacy.md`).

## Prerequisite: a backup disk in ClickHouse

`BACKUP` and `RESTORE` in ClickHouse write to and read from a destination that the server
configuration allows. Without it the scripts stop with "ClickHouse has no disk named
'backups'". The Compose file of the repository (`infrastructure/docker/compose.yml`) does not
configure it, so it is added with an override file.

1. Create the file `infrastructure/docker/clickhouse/backup_disk.xml`. The directory is not
   part of the repository, create it first (`mkdir -p infrastructure/docker/clickhouse`):

   ```xml
   <clickhouse>
     <storage_configuration>
       <disks>
         <backups>
           <type>local</type>
           <path>/var/lib/clickhouse/backups/</path>
         </backups>
       </disks>
     </storage_configuration>
     <backups>
       <allowed_disk>backups</allowed_disk>
       <allowed_path>/var/lib/clickhouse/backups/</allowed_path>
     </backups>
   </clickhouse>
   ```

2. Mount it into the ClickHouse container. With Compose, in an override file next to the main
   one:

   ```yaml
   # infrastructure/docker/compose.backup.yml
   services:
     clickhouse:
       volumes:
         - ./clickhouse/backup_disk.xml:/etc/clickhouse-server/config.d/backup_disk.xml:ro
   ```

   ```bash
   docker compose --env-file .env \
     -f infrastructure/docker/compose.yml \
     -f infrastructure/docker/compose.backup.yml up -d
   ```

   With Coolify, add the file as a file mount of the ClickHouse resource at
   `/etc/clickhouse-server/config.d/backup_disk.xml`.

3. Check that the disk exists:

   ```bash
   docker compose -p netpulse exec -T clickhouse sh -c \
     'clickhouse-client --user "$CLICKHOUSE_USER" --password "$CLICKHOUSE_PASSWORD" \
      --query "SELECT name, path FROM system.disks"'
   ```

The path above is inside the data volume. This is the configuration that was tested. The
archive exists there only while a backup runs: the script streams it out and deletes it. The
volume needs free space for one compressed copy of the database during that time. To avoid
that, mount a separate volume at another path and name that path in the file.

## Method 1: the provided scripts

### What they do

`scripts/backup.sh`:

1. `pg_dump --format=custom` of the database, streamed out of the PostgreSQL container, plus
   `pg_dumpall --globals-only` for roles.
2. `BACKUP DATABASE` in ClickHouse to the backup disk as one zip archive, streamed out of the
   container and then deleted there.
3. A `MANIFEST.txt` (time, project, parts, versions of both databases, applied migrations) and
   `SHA256SUMS`.
4. Everything is written to `<name>.partial` and renamed at the end. A directory without
   `.partial` is a complete backup.

Result:

```
backups/20270104T030000Z/
  MANIFEST.txt
  SHA256SUMS
  postgres.dump
  postgres-globals.sql
  clickhouse.zip
```

Both dumps are taken while the system runs. `pg_dump` sees one consistent snapshot of
PostgreSQL. The ClickHouse backup is taken afterwards, so the two are seconds to minutes apart.
That is harmless: ClickHouse rows refer to nodes and targets by ID and tolerate a missing row
on the other side.

The scripts hold no secrets. PostgreSQL is reached over the local socket inside its container.
The ClickHouse credentials are read from the environment of the ClickHouse container.

### Run a backup

```bash
COMPOSE_PROJECT=netpulse BACKUP_DIR=/var/backups/netpulse scripts/backup.sh
```

| Variable | Default | Meaning |
|---|---|---|
| `COMPOSE_PROJECT` | `netpulse` | Compose project name |
| `COMPOSE_FILE` | empty | only needed if the project cannot be found by name |
| `BACKUP_DIR` | `./backups` | where backups are written |
| `BACKUP_NAME` | UTC timestamp | directory name of this backup |
| `BACKUP_PARTS` | `postgres clickhouse` | or one of the two |
| `BACKUP_KEEP` | `0` | keep the newest N complete backups, 0 keeps all |
| `PG_SERVICE`, `PG_USER`, `PG_DB` | `postgres`, `netpulse`, `netpulse` | |
| `CH_SERVICE`, `CH_DB`, `CH_BACKUP_DISK` | `clickhouse`, `netpulse`, `backups` | |

### Schedule

A proposal for one server. Adjust to how much data you can afford to lose.

```cron
# PostgreSQL every hour, kept for two days
15 * * * *  root  COMPOSE_PROJECT=netpulse BACKUP_DIR=/var/backups/netpulse/pg BACKUP_PARTS=postgres BACKUP_KEEP=48 /opt/netpulse/scripts/backup.sh >> /var/log/netpulse-backup.log 2>&1
# Both databases every night, kept for 14 days
30 3 * * *  root  COMPOSE_PROJECT=netpulse BACKUP_DIR=/var/backups/netpulse/full BACKUP_KEEP=14 /opt/netpulse/scripts/backup.sh >> /var/log/netpulse-backup.log 2>&1
```

- Copy the backups to another machine or to object storage after each run. A backup on the
  same disk protects against mistakes, not against losing the server.
- Alert when the newest complete backup is older than expected (`monitoring.md`).
- The script exits with a status other than 0 on any failure. Let cron mail that, or check the
  status in a wrapper.

## Method 2: other ways

The scripts are logical backups of whole databases. They are simple and fit a single server.
Two cases need more.

**PostgreSQL with point in time recovery.** With hourly dumps up to an hour of enrollments,
claims and audit entries can be lost. If that is too much, use physical backups: a base backup
plus continuous archiving of the write ahead log, as described in the PostgreSQL documentation
under "Continuous Archiving and Point-in-Time Recovery". That is not provided here. A streaming
replica (`../architecture/scalability.md`, stage 2) reduces the risk of loss as well, but a
replica is not a backup: a mistaken delete is replicated.

**ClickHouse that is too large to stream.** `BACKUP` can write to object storage directly and
can build on an earlier backup:

```sql
BACKUP DATABASE netpulse TO S3('https://<endpoint>/<bucket>/netpulse/2027-01-04', '<key>', '<secret>');

BACKUP DATABASE netpulse TO S3('https://<endpoint>/<bucket>/netpulse/2027-01-05', '<key>', '<secret>')
  SETTINGS base_backup = S3('https://<endpoint>/<bucket>/netpulse/2027-01-04', '<key>', '<secret>');
```

The state of a backup is in `system.backups` (`BACKUP_CREATED`, or an error). An incremental
backup needs its base to restore. These statements follow the ClickHouse documentation. They
were not run by the author, and the scripts do not use them.

**Coolify.** Coolify can schedule backups of its database resources. Check what it covers
before relying on it: it must include both databases, the copies must leave the server, and a
restore must be tested. The secret key is in neither.

## Restore runbook

For a full restore on a new or emptied server. Read it once before you need it.

1. **Stop and think.** Decide which backup to use. A restore replaces everything in both
   databases. Whatever happened after the backup is lost: nodes that enrolled since then,
   claims, settings, incidents.

2. **Prepare the stack.** Install the same NetPulse version that made the backup, or a newer
   one. `MANIFEST.txt` names the applied migrations. A newer server applies its additional
   migrations at start. An older server on a newer schema is not supported.

3. **Put the secret key in place.** `.env` must contain the `NETPULSE_SECRET_KEY` that was in
   force when the backup was made, and the same database passwords or new ones. The role in
   `postgres-globals.sql` is not restored by the script. The role created by the container
   from `.env` is used.

4. **Start only the stores,** with the backup disk configured:

   ```bash
   docker compose --env-file .env -f infrastructure/docker/compose.yml \
     -f infrastructure/docker/compose.backup.yml up -d postgres clickhouse nats
   ```

5. **Restore.** The script checks the checksums first and refuses to run without the
   confirmation variable.

   ```bash
   RESTORE_CONFIRM=netpulse COMPOSE_PROJECT=netpulse \
     scripts/restore.sh /var/backups/netpulse/full/20270104T033000Z
   ```

   It drops and creates the PostgreSQL database and restores the dump in one transaction, then
   drops the ClickHouse database and restores the archive. It prints row counts at the end.

   On a running installation, let the script stop and start the server:
   `RESTORE_STOP_SERVICES="server"`. Nothing may write to the databases during a restore.

6. **Empty the NATS stream** if the NATS volume survived. It may hold results that are older
   than the restored state. The simplest way is to remove the volume `natsdata` while NATS is
   stopped. The server creates the streams again.

7. **Start the server** and check:

   ```bash
   docker compose --env-file .env -f infrastructure/docker/compose.yml up -d
   curl -s http://127.0.0.1:8080/readyz
   ```

   - The server starts. That proves the secret key matches the restored controller key.
   - The log shows `migrations applied`.
   - The operations center lists the nodes. Within a few minutes they change from offline to
     online as their heartbeats arrive.
   - Results arrive again. Agents kept measuring during the outage for up to 6 hours and
     deliver what they buffered.

8. **Look for what the backup did not know.**

   | Case | What happens | What to do |
   |---|---|---|
   | A node enrolled after the backup | the controller does not know its key and answers `unknown_node`. The agent enrolls again with the same key and becomes a new, pending node with a new name | nothing, if enrollment is open. Its owner must claim it again |
   | A node was revoked after the backup | it is valid again | revoke it again. Keep a list of revocations outside the database, or read them from the last audit export |
   | A blocklist entry was added after the backup | it is gone and the target is measured again | add it again at once. Opt-outs must survive a restore. Keep reports and entries in the off-site copy up to date, or restore the newest PostgreSQL backup even if ClickHouse comes from an older one |
   | A user changed a password or second factor | the old one is valid again | inform users after a restore that reaches back more than a few hours |
   | ClickHouse is older than PostgreSQL, or empty | charts have a gap. Incidents may refer to measurements that are not there | nothing. The gap is real |

9. **Write down** what was restored, from which backup, and what was lost. Publish a note if
   the public record has a gap.

Restoring only one side is possible: `RESTORE_PARTS=postgres` or `RESTORE_PARTS=clickhouse`.
The usual case is the newest PostgreSQL backup together with an older ClickHouse backup.

## Restore test

Do this after the first setup and then every month. An untested backup is a hope.

The test restores into a second Compose project on the same host or another one. It never
touches the production project: the confirmation variable must equal the project name.

1. Start an empty copy of the stores under another project name. Never use the production
   name here.

   ```bash
   docker compose -p netpulse-restoretest --env-file .env \
     -f infrastructure/docker/compose.yml -f infrastructure/docker/compose.backup.yml \
     up -d postgres clickhouse
   ```

2. Restore the newest backup into it.

   ```bash
   RESTORE_CONFIRM=netpulse-restoretest COMPOSE_PROJECT=netpulse-restoretest \
     scripts/restore.sh /var/backups/netpulse/full/<newest>
   ```

3. Compare with production. The script prints row counts. Check at least:

   ```sql
   -- PostgreSQL, in both projects
   SELECT count(*) FROM nodes;
   SELECT count(*) FROM node_identities WHERE revoked_at IS NULL;
   SELECT count(*) FROM controller_keys WHERE active;
   SELECT max(version) FROM schema_migrations;
   -- ClickHouse, in both projects
   SELECT count() FROM measurements;
   SELECT max(started_at) FROM measurements;
   ```

   Production will be slightly ahead, by the time since the backup.

4. Prove that the key copy works. Start a server in the test project with the key from your
   password manager, typed in here and not taken from the production `.env`, and with only the
   API role, so that no scheduler, notification or discovery job runs on the copy:

   ```bash
   docker compose -p netpulse-restoretest --env-file .env \
     -f infrastructure/docker/compose.yml -f infrastructure/docker/compose.backup.yml \
     run --rm -e NETPULSE_ROLES=api -e NETPULSE_SECRET_KEY='<key from the password manager>' server
   ```

   `run` publishes no port, so nothing can reach this copy. With the right key the server
   logs `migrations applied` and keeps running. Stop it with Ctrl+C. With a wrong key it exits
   at once with `controller key ... cannot be opened with NETPULSE_SECRET_KEY`.

5. Remove the test project with its volumes.

   ```bash
   docker compose -p netpulse-restoretest -f infrastructure/docker/compose.yml down -v
   ```

   Read that command twice before running it. `-v` deletes volumes. With the production project
   name it would delete production.

6. Record the date, the backup used, the time the restore took, and the result.

The author ran this sequence in the second test run described at the top, in one project
instead of two: restore into empty stores, comparison, a server start with the right key and
one with a wrong key, removal with `down -v`.

## If PostgreSQL is lost for good

This is the case to avoid, and the reason PostgreSQL is backed up more often than anything
else. What happens depends on what exactly is gone.

### Node identities are lost, the controller key survives

This happens with a partial loss, or when a restore reaches back before many enrollments.

- The controller does not know the nodes' keys. It answers their requests with
  `unknown_node`.
- The agent keeps its key and enrolls again by itself. The same key always maps to the same
  node, but the node row is gone, so the controller creates a new one.
- Each node gets a **new node ID and a new name**, and starts again as `pending` with no trust.
  Its owner, its history, its claim and its distinctions are gone. Measurement rows in
  ClickHouse still carry the old node ID and no longer match any node.
- This only works if enrollment is allowed: public enrollment switched on, or an enrollment
  token that is still valid on the agent. Otherwise the nodes stay out until their operators
  act.
- All nodes go through validation again. For days the network has almost no trusted nodes, and
  incident detection is weak.

### The controller key is lost

This happens when PostgreSQL is lost completely, or when `NETPULSE_SECRET_KEY` is lost and the
sealed key cannot be opened.

- A fresh database gets a fresh plan signing key.
- Every installed agent has pinned the old key and refuses plans signed with another one. The
  agent takes a new key only from a key list signed by a key it already pins
  (`GET /agent/v1/controller-keys`), and a later enrollment answer does not change the pin
  (`../../agent/README.md`, section "Controller key"). A fresh key cannot sign such a list.
- The agents keep sending heartbeats, and they stop measuring when their last plan expires,
  6 hours at the latest. They do not recover by themselves.
- Every operator has to act: reinstall the agent with an empty state directory, or set the new
  key in `NETPULSE_CONTROLLER_KEY`. For a community network that means losing most nodes for
  good.

### How to avoid both

1. Back up PostgreSQL every hour, and copy the backup off the server.
2. Keep `NETPULSE_SECRET_KEY` in two places that do not fail together.
3. Test the restore, including the key (step 4 of the test).
4. Consider a streaming replica once the network has more nodes than you could ask to
   reinstall.
5. Keep one export of the controller key's public part and fingerprint with the release notes.
   It cannot sign anything, but it lets operators and you verify which key the network pins.

There is no procedure that brings a network back after the plan signing key is gone. A way
out is proposed here and is not implemented: a second, offline recovery key that every agent
pins at enrollment next to the active key, kept like the release key and used only to sign a
new key list after such a loss.
