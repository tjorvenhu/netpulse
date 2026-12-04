#!/bin/sh
# Backup of a NetPulse Docker Compose deployment.
#
#   PostgreSQL  control plane: node identities, controller keys, accounts, registry
#   ClickHouse  measurements and rollups
#
# Not included, store them separately:
#   NETPULSE_SECRET_KEY  without it the *_enc columns of the dump cannot be opened
#   NATS                 transient buffer, not backed up by design
#
# Usage:
#   COMPOSE_PROJECT=netpulse BACKUP_DIR=/var/backups/netpulse scripts/backup.sh
#
# Environment (all optional):
#   COMPOSE_PROJECT   Compose project name                         (netpulse)
#   COMPOSE_FILE      Compose file, only needed if the project
#                     cannot be found by name                      (empty)
#   BACKUP_DIR        where backups are written                    (./backups)
#   BACKUP_NAME       directory name of this backup                (UTC timestamp)
#   BACKUP_PARTS      "postgres clickhouse", or one of them        (both)
#   BACKUP_KEEP       keep the newest N backups, 0 keeps all       (0)
#   PG_SERVICE        Compose service of PostgreSQL                (postgres)
#   PG_USER           PostgreSQL user                              (netpulse)
#   PG_DB             PostgreSQL database                          (netpulse)
#   CH_SERVICE        Compose service of ClickHouse                (clickhouse)
#   CH_DB             ClickHouse database                          (netpulse)
#   CH_BACKUP_DISK    ClickHouse disk allowed for backups          (backups)
#
# ClickHouse credentials are taken from CLICKHOUSE_USER and CLICKHOUSE_PASSWORD
# inside the ClickHouse container. PostgreSQL is reached over the local socket
# inside its container. This script holds no secrets.
#
# Details and the required ClickHouse configuration:
# docs/operations/backup-restore.md
set -eu

# Container paths are passed as arguments. Git Bash on Windows would rewrite them.
export MSYS_NO_PATHCONV=1

COMPOSE_PROJECT="${COMPOSE_PROJECT:-netpulse}"
COMPOSE_FILE="${COMPOSE_FILE:-}"
BACKUP_DIR="${BACKUP_DIR:-./backups}"
BACKUP_NAME="${BACKUP_NAME:-$(date -u +%Y%m%dT%H%M%SZ)}"
BACKUP_PARTS="${BACKUP_PARTS:-postgres clickhouse}"
BACKUP_KEEP="${BACKUP_KEEP:-0}"
PG_SERVICE="${PG_SERVICE:-postgres}"
PG_USER="${PG_USER:-netpulse}"
PG_DB="${PG_DB:-netpulse}"
CH_SERVICE="${CH_SERVICE:-clickhouse}"
CH_DB="${CH_DB:-netpulse}"
CH_BACKUP_DISK="${CH_BACKUP_DISK:-backups}"

log() { printf '%s  %s\n' "$(date -u +%H:%M:%S)" "$*"; }
die() { printf 'backup: %s\n' "$*" >&2; exit 1; }

dc() {
  if [ -n "$COMPOSE_FILE" ]; then
    docker compose -p "$COMPOSE_PROJECT" -f "$COMPOSE_FILE" "$@"
  else
    docker compose -p "$COMPOSE_PROJECT" "$@"
  fi
}

has_part() {
  case " $BACKUP_PARTS " in *" $1 "*) return 0 ;; *) return 1 ;; esac
}

ch_query() {
  dc exec -T "$CH_SERVICE" sh -c \
    'exec clickhouse-client --user "${CLICKHOUSE_USER:-default}" --password "${CLICKHOUSE_PASSWORD:-}" --query "$1"' \
    sh "$1" </dev/null
}

check_name() {
  case "$2" in
    ''|*[!A-Za-z0-9_.-]*) die "$1 must consist of letters, digits, dot, dash and underscore, got '$2'" ;;
  esac
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | cut -d' ' -f1
  else
    echo ""
  fi
}

command -v docker >/dev/null 2>&1 || die "docker not found"
check_name BACKUP_NAME "$BACKUP_NAME"
check_name PG_DB "$PG_DB"
check_name PG_USER "$PG_USER"
check_name CH_DB "$CH_DB"
check_name CH_BACKUP_DISK "$CH_BACKUP_DISK"
case "$BACKUP_KEEP" in ''|*[!0-9]*) die "BACKUP_KEEP must be a number" ;; esac
has_part postgres || has_part clickhouse || die "BACKUP_PARTS selects nothing (use: postgres clickhouse)"

final="$BACKUP_DIR/$BACKUP_NAME"
work="$final.partial"
[ ! -e "$final" ] || die "$final already exists"
rm -rf "$work"
mkdir -p "$work"

ch_remote=""
cleanup() {
  status=$?
  if [ -n "$ch_remote" ]; then
    dc exec -T "$CH_SERVICE" rm -f "$ch_remote" </dev/null >/dev/null 2>&1 || true
  fi
  if [ "$status" -ne 0 ]; then
    rm -rf "$work"
    printf 'backup: failed, nothing was kept in %s\n' "$BACKUP_DIR" >&2
  fi
}
trap cleanup EXIT

log "project $COMPOSE_PROJECT, target $final"
{
  echo "format=1"
  echo "created_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "compose_project=$COMPOSE_PROJECT"
  echo "parts=$BACKUP_PARTS"
} > "$work/MANIFEST.txt"

if has_part postgres; then
  log "postgres: dumping database $PG_DB"
  dc exec -T "$PG_SERVICE" pg_dump -U "$PG_USER" -d "$PG_DB" --format=custom \
    > "$work/postgres.dump" </dev/null
  [ -s "$work/postgres.dump" ] || die "postgres dump is empty"

  dc exec -T "$PG_SERVICE" pg_dumpall -U "$PG_USER" --globals-only \
    > "$work/postgres-globals.sql" </dev/null

  pg_version=$(dc exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At \
    -c "SHOW server_version" </dev/null | tr -d '\r')
  pg_schema=$(dc exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At \
    -c "SELECT coalesce(max(version), 'none') FROM schema_migrations" </dev/null 2>/dev/null | tr -d '\r') \
    || pg_schema=""
  [ -n "$pg_schema" ] || pg_schema="unknown"
  {
    echo "postgres_db=$PG_DB"
    echo "postgres_version=$pg_version"
    echo "postgres_schema=$pg_schema"
  } >> "$work/MANIFEST.txt"
  log "postgres: done, schema $pg_schema"
fi

if has_part clickhouse; then
  ch_disk_path=$(ch_query "SELECT path FROM system.disks WHERE name = '$CH_BACKUP_DISK'" | tr -d '\r')
  [ -n "$ch_disk_path" ] || die "ClickHouse has no disk named '$CH_BACKUP_DISK'. Configure it first, see docs/operations/backup-restore.md"

  ch_file="netpulse-$BACKUP_NAME.zip"
  ch_remote="$ch_disk_path$ch_file"
  log "clickhouse: backing up database $CH_DB to disk $CH_BACKUP_DISK"
  ch_result=$(ch_query "BACKUP DATABASE \`$CH_DB\` TO Disk('$CH_BACKUP_DISK', '$ch_file') FORMAT TSV" | tr -d '\r')
  case "$ch_result" in
    *BACKUP_CREATED*) ;;
    *) die "ClickHouse did not report BACKUP_CREATED: $ch_result" ;;
  esac

  log "clickhouse: copying the archive out of the container"
  dc exec -T "$CH_SERVICE" cat "$ch_remote" > "$work/clickhouse.zip" </dev/null
  [ -s "$work/clickhouse.zip" ] || die "clickhouse archive is empty"
  dc exec -T "$CH_SERVICE" rm -f "$ch_remote" </dev/null
  ch_remote=""

  ch_version=$(ch_query "SELECT version()" | tr -d '\r')
  ch_schema=$(ch_query "SELECT max(version) FROM \`$CH_DB\`.schema_migrations" 2>/dev/null | tr -d '\r') \
    || ch_schema=""
  [ -n "$ch_schema" ] || ch_schema="unknown"
  {
    echo "clickhouse_db=$CH_DB"
    echo "clickhouse_version=$ch_version"
    echo "clickhouse_schema=$ch_schema"
  } >> "$work/MANIFEST.txt"
  log "clickhouse: done, schema $ch_schema"
fi

: > "$work/SHA256SUMS"
for f in postgres.dump postgres-globals.sql clickhouse.zip; do
  [ -f "$work/$f" ] || continue
  sum=$(sha256_of "$work/$f")
  if [ -n "$sum" ]; then
    printf '%s  %s\n' "$sum" "$f" >> "$work/SHA256SUMS"
  fi
done
[ -s "$work/SHA256SUMS" ] || { rm -f "$work/SHA256SUMS"; log "no sha256 tool found, checksums skipped"; }

mv "$work" "$final"
log "backup complete: $final"
ls -l "$final"

if [ "$BACKUP_KEEP" -gt 0 ]; then
  count=0
  for d in "$BACKUP_DIR"/*/; do
    [ -f "${d}MANIFEST.txt" ] && count=$((count + 1))
  done
  remove=$((count - BACKUP_KEEP))
  if [ "$remove" -gt 0 ]; then
    # Shell globs sort by name, and the default names are UTC timestamps:
    # the first entries are the oldest.
    for d in "$BACKUP_DIR"/*/; do
      [ "$remove" -gt 0 ] || break
      [ -f "${d}MANIFEST.txt" ] || continue
      log "removing old backup $d"
      rm -rf "$d"
      remove=$((remove - 1))
    done
  fi
fi

echo
echo "Reminder: NETPULSE_SECRET_KEY is not in this backup. Keep it in a separate, safe place."
echo "A PostgreSQL dump without the key cannot sign plans and cannot open stored secrets."
