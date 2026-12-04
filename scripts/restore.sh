#!/bin/sh
# Restore of a NetPulse Docker Compose deployment from a backup made by
# scripts/backup.sh.
#
# This replaces data. The PostgreSQL database is dropped and created again, the
# ClickHouse database is dropped and restored. Stop the NetPulse server first,
# or name its services in RESTORE_STOP_SERVICES.
#
# Usage:
#   RESTORE_CONFIRM=netpulse COMPOSE_PROJECT=netpulse scripts/restore.sh /var/backups/netpulse/20260101T030000Z
#
# Environment:
#   RESTORE_CONFIRM        must equal COMPOSE_PROJECT, otherwise nothing happens
#   COMPOSE_PROJECT        Compose project name                    (netpulse)
#   COMPOSE_FILE           Compose file, only needed if the project
#                          cannot be found by name                 (empty)
#   RESTORE_PARTS          "postgres clickhouse", or one of them   (what the backup contains)
#   RESTORE_STOP_SERVICES  services to stop before and start after (empty)
#   PG_SERVICE, PG_USER, PG_DB, CH_SERVICE, CH_DB, CH_BACKUP_DISK  as in backup.sh
#
# The server must run with the NETPULSE_SECRET_KEY that was in use when the
# backup was made. The key is not part of the backup.
#
# Runbook: docs/operations/backup-restore.md
set -eu

# Container paths are passed as arguments. Git Bash on Windows would rewrite them.
export MSYS_NO_PATHCONV=1

COMPOSE_PROJECT="${COMPOSE_PROJECT:-netpulse}"
COMPOSE_FILE="${COMPOSE_FILE:-}"
RESTORE_CONFIRM="${RESTORE_CONFIRM:-}"
RESTORE_PARTS="${RESTORE_PARTS:-}"
RESTORE_STOP_SERVICES="${RESTORE_STOP_SERVICES:-}"
PG_SERVICE="${PG_SERVICE:-postgres}"
PG_USER="${PG_USER:-netpulse}"
PG_DB="${PG_DB:-netpulse}"
CH_SERVICE="${CH_SERVICE:-clickhouse}"
CH_DB="${CH_DB:-netpulse}"
CH_BACKUP_DISK="${CH_BACKUP_DISK:-backups}"

log() { printf '%s  %s\n' "$(date -u +%H:%M:%S)" "$*"; }
die() { printf 'restore: %s\n' "$*" >&2; exit 1; }

dc() {
  if [ -n "$COMPOSE_FILE" ]; then
    docker compose -p "$COMPOSE_PROJECT" -f "$COMPOSE_FILE" "$@"
  else
    docker compose -p "$COMPOSE_PROJECT" "$@"
  fi
}

has_part() {
  case " $RESTORE_PARTS " in *" $1 "*) return 0 ;; *) return 1 ;; esac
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

manifest_value() {
  sed -n "s/^$1=//p" "$src/MANIFEST.txt" | head -n 1
}

[ $# -eq 1 ] || die "usage: RESTORE_CONFIRM=<project> $0 <backup directory>"
src="${1%/}"
[ -d "$src" ] || die "$src is not a directory"
[ -f "$src/MANIFEST.txt" ] || die "$src has no MANIFEST.txt, it was not written by scripts/backup.sh or is incomplete"
command -v docker >/dev/null 2>&1 || die "docker not found"
check_name PG_DB "$PG_DB"
check_name PG_USER "$PG_USER"
check_name CH_DB "$CH_DB"
check_name CH_BACKUP_DISK "$CH_BACKUP_DISK"

if [ -z "$RESTORE_PARTS" ]; then
  [ -f "$src/postgres.dump" ] && RESTORE_PARTS="postgres"
  [ -f "$src/clickhouse.zip" ] && RESTORE_PARTS="$RESTORE_PARTS clickhouse"
fi
has_part postgres || has_part clickhouse || die "nothing to restore in $src"
if has_part postgres && [ ! -s "$src/postgres.dump" ]; then die "$src/postgres.dump is missing or empty"; fi
if has_part clickhouse && [ ! -s "$src/clickhouse.zip" ]; then die "$src/clickhouse.zip is missing or empty"; fi

echo "Backup:   $src"
sed 's/^/          /' "$src/MANIFEST.txt"
echo "Target:   Compose project '$COMPOSE_PROJECT'"
echo "Restores: $RESTORE_PARTS"
echo

if [ "$RESTORE_CONFIRM" != "$COMPOSE_PROJECT" ]; then
  die "this replaces the data of project '$COMPOSE_PROJECT'. Set RESTORE_CONFIRM=$COMPOSE_PROJECT to proceed"
fi

if [ -f "$src/SHA256SUMS" ]; then
  if command -v sha256sum >/dev/null 2>&1; then
    log "verifying checksums"
    (cd "$src" && sha256sum -c SHA256SUMS) || die "checksum mismatch, the backup is damaged"
  elif command -v shasum >/dev/null 2>&1; then
    log "verifying checksums"
    (cd "$src" && shasum -a 256 -c SHA256SUMS) || die "checksum mismatch, the backup is damaged"
  else
    log "no sha256 tool found, checksums not verified"
  fi
else
  log "backup has no SHA256SUMS, checksums not verified"
fi

if has_part clickhouse; then
  src_ch_db=$(manifest_value clickhouse_db)
  if [ -n "$src_ch_db" ] && [ "$src_ch_db" != "$CH_DB" ]; then
    die "the backup holds ClickHouse database '$src_ch_db', but CH_DB is '$CH_DB'. Restoring under another name is not supported"
  fi
fi

stopped=""
restart_services() {
  if [ -n "$stopped" ]; then
    log "starting $stopped"
    # shellcheck disable=SC2086
    dc start $stopped </dev/null || printf 'restore: could not start %s, start them by hand\n' "$stopped" >&2
    stopped=""
  fi
}
ch_remote=""
cleanup() {
  status=$?
  if [ -n "$ch_remote" ]; then
    dc exec -T "$CH_SERVICE" rm -f "$ch_remote" </dev/null >/dev/null 2>&1 || true
  fi
  if [ "$status" -ne 0 ]; then
    printf 'restore: FAILED. The databases may be empty or partly restored. Services stopped by this script were not started again: %s\n' "${stopped:-none}" >&2
  fi
}
trap cleanup EXIT

if [ -n "$RESTORE_STOP_SERVICES" ]; then
  log "stopping $RESTORE_STOP_SERVICES"
  # shellcheck disable=SC2086
  dc stop $RESTORE_STOP_SERVICES </dev/null
  stopped="$RESTORE_STOP_SERVICES"
else
  log "RESTORE_STOP_SERVICES is empty: make sure no NetPulse server is connected to the databases"
fi

if has_part postgres; then
  log "postgres: dropping and creating database $PG_DB"
  dc exec -T "$PG_SERVICE" dropdb -U "$PG_USER" --if-exists --force "$PG_DB" </dev/null
  dc exec -T "$PG_SERVICE" createdb -U "$PG_USER" "$PG_DB" </dev/null
  log "postgres: restoring"
  dc exec -T "$PG_SERVICE" pg_restore -U "$PG_USER" -d "$PG_DB" \
    --no-owner --exit-on-error --single-transaction < "$src/postgres.dump"
  log "postgres: done"
fi

if has_part clickhouse; then
  ch_disk_path=$(ch_query "SELECT path FROM system.disks WHERE name = '$CH_BACKUP_DISK'" | tr -d '\r')
  [ -n "$ch_disk_path" ] || die "ClickHouse has no disk named '$CH_BACKUP_DISK'. Configure it first, see docs/operations/backup-restore.md"

  ch_file="netpulse-restore-$(date -u +%Y%m%dT%H%M%SZ).zip"
  ch_remote="$ch_disk_path$ch_file"
  log "clickhouse: copying the archive into the container"
  dc exec -T "$CH_SERVICE" sh -c 'cat > "$1"' sh "$ch_remote" < "$src/clickhouse.zip"

  log "clickhouse: dropping database $CH_DB"
  ch_query "DROP DATABASE IF EXISTS \`$CH_DB\` SYNC"
  log "clickhouse: restoring"
  ch_result=$(ch_query "RESTORE DATABASE \`$CH_DB\` FROM Disk('$CH_BACKUP_DISK', '$ch_file') FORMAT TSV" | tr -d '\r')
  case "$ch_result" in
    *RESTORED*) ;;
    *) die "ClickHouse did not report RESTORED: $ch_result" ;;
  esac
  dc exec -T "$CH_SERVICE" rm -f "$ch_remote" </dev/null
  ch_remote=""
  log "clickhouse: done"
fi

echo
echo "Restored state:"
if has_part postgres; then
  for t in schema_migrations nodes node_identities controller_keys users; do
    n=$(dc exec -T "$PG_SERVICE" psql -U "$PG_USER" -d "$PG_DB" -At -c "SELECT count(*) FROM $t" </dev/null 2>/dev/null | tr -d '\r') || n="not present"
    printf '  postgres    %-20s %s\n' "$t" "$n"
  done
fi
if has_part clickhouse; then
  ch_query "SELECT concat('  clickhouse  ', rpad(table, 20), ' ', toString(sum(rows))) FROM system.parts WHERE database = '$CH_DB' AND active GROUP BY table ORDER BY table" || true
fi

restart_services

echo
echo "Next steps:"
echo "  1. Start the server with the NETPULSE_SECRET_KEY that belongs to this backup."
echo "  2. The server applies newer migrations on start if the backup is older than the release."
echo "  3. Check /readyz, then the node list: agents keep their identity and reconnect on their own."
