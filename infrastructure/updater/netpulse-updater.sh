#!/usr/bin/env bash
# NetPulse host updater. Runs as root on the Docker host, started by systemd:
#
#   netpulse-updater run      handle an update request of the operations center
#                             (netpulse-updater.path starts it when the server
#                             writes request/request.json)
#   netpulse-updater check    ask GitHub for the newest release and write
#                             state/available.json (netpulse-updater-check.timer)
#   netpulse-updater status   print state/status.json
#
# Installed by infrastructure/install-server.sh to /usr/local/bin. The server
# and this program share one directory (NETPULSE_UPDATER_HOST_DIR, default
# /var/lib/netpulse-updater):
#
#   state/    written here, mounted read-only into the server container
#   request/  written by the server (uid 65532), read here
#   work/     this program only (lock, request copy, .env copy, job log)
#
# The request is untrusted input. Of its content only the ID and the version
# are used, both checked against strict patterns. The version must be a
# published GitHub release that is not older than the installed one and whose
# release-manifest.json verifies with the release key in .env; the tag of the
# repository must point at the commit the release key signed. Everything else
# (which images, which repository, the backup) comes from .env and from the
# checkout in NETPULSE_DIR. docs/security/threat-model.md, boundary B12.
#
# Settings in .env (all optional): NETPULSE_UPDATER_BACKUP (on|off, default
# on), NETPULSE_UPDATER_BACKUP_DIR (/var/backups/netpulse/pre-update),
# NETPULSE_UPDATER_BACKUP_KEEP (3), NETPULSE_UPDATER_HEALTH_TIMEOUT (seconds,
# 900).

set -euo pipefail
umask 022

UPDATER_VERSION=1
SERVER_UID=65532

DIR="${NETPULSE_DIR:-/opt/netpulse}"
HOST_DIR="${NETPULSE_UPDATER_HOST_DIR:-/var/lib/netpulse-updater}"
BIN_DIR="${NETPULSE_BIN_DIR:-/usr/local/bin}"
STATE="$HOST_DIR/state"
REQ_DIR="$HOST_DIR/request"
WORK="$HOST_DIR/work"
ENV_FILE="$DIR/.env"
JOB_LOG="$WORK/job.log"

VERSION_RE='^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$'
UUID_RE='^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
TIME_RE='^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'

log() { printf 'netpulse-updater: %s\n' "$*" >&2; }
now() { date -u +%Y-%m-%dT%H:%M:%SZ; }
matches() { grep -Eqx -- "$1" <<<"$2"; }

# ---------------------------------------------------------------------------
# .env, read the way install-server.sh writes it.

get_env() {
  [ -f "$ENV_FILE" ] || return 0
  local v
  v="$(sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1)"
  v="${v%%[[:space:]]#*}"
  case "$v" in \'*\') v="${v#\'}"; v="${v%\'}" ;; \"*\") v="${v#\"}"; v="${v%\"}" ;; esac
  printf '%s' "$v"
}

# host_version: the tag of the server image in .env when it is a release.
host_version() {
  local img v
  img="$(get_env NETPULSE_SERVER_IMAGE)"
  v="${img##*:}"
  if matches "$VERSION_RE" "$v"; then printf '%s' "$v"; fi
}

dc() {
  local files=(-f infrastructure/docker/compose.yml)
  local extra
  for extra in compose.backup.yml compose.updater.yml; do
    if [ -f "$DIR/infrastructure/docker/$extra" ]; then files+=(-f "infrastructure/docker/$extra"); fi
  done
  (cd "$DIR" && docker compose --env-file .env "${files[@]}" "$@")
}

# server_cmd ARGS: runs the installed server image without database, data
# volume or privileges. It reaches GitHub, nothing else of this host.
server_cmd() {
  local img proxy=()
  img="$(get_env NETPULSE_SERVER_IMAGE)"
  [ -n "$img" ] || { echo "update: installed_unknown: NETPULSE_SERVER_IMAGE is not set in .env" >&2; return 1; }
  if [ -n "${HTTPS_PROXY:-}" ]; then proxy=(-e HTTPS_PROXY); fi
  docker run --rm --pull never --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --user "$SERVER_UID:$SERVER_UID" --memory 256m --pids-limit 64 "${proxy[@]}" \
    --entrypoint /netpulse-server "$img" "$@" </dev/null
}

# repo: owner/name of NETPULSE_REPOSITORY_URL (a github.com URL).
repo() {
  local url r
  url="$(get_env NETPULSE_REPOSITORY_URL)"
  url="${url%/}"; url="${url%.git}"
  r="$(printf '%s' "$url" | sed -nE 's#^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+)$#\1#p')"
  case "$r" in *..*) r= ;; esac
  printf '%s' "$r"
}

release_keys() {
  local k
  k="$(get_env NETPULSE_RELEASE_KEY)"
  if matches '[A-Za-z0-9+/=, ]*' "$k"; then printf '%s' "$k"; fi
}

# ---------------------------------------------------------------------------
# JSON output. Values are escaped here; nothing is taken over unescaped.

json_str() {
  local s
  s="$(printf '%s' "$1" | LC_ALL=C tr -d '\000-\010\013-\037' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' |
    awk 'BEGIN { ORS = "" } NR > 1 { print "\\n" } { print }')"
  printf '"%s"' "$s"
}

# write_state NAME CONTENT: atomic, readable by the server.
write_state() {
  local tmp
  tmp="$(mktemp "$STATE/.$1.XXXXXX")"
  printf '%s\n' "$2" >"$tmp"
  chmod 644 "$tmp"
  mv -f "$tmp" "$STATE/$1"
}

heartbeat() {
  local checked="" err=""
  [ -f "$WORK/checked_at" ] && checked="$(head -c 64 "$WORK/checked_at")"
  [ -f "$WORK/check_error" ] && err="$(head -c 400 "$WORK/check_error")"
  write_state updater.json "{\"updater_version\":$UPDATER_VERSION,\"heartbeat_at\":$(json_str "$(now)"),\"host_version\":$(json_str "$(host_version)"),\"checked_at\":$(json_str "$checked"),\"check_error\":$(json_str "$err")}"
}

# Removes what must not leave the host: passwords, tokens, keys, credentials
# in URLs.
redact() {
  sed -E \
    -e 's/("[A-Za-z_]*([Pp]assword|[Ss]ecret|[Tt]oken|[Kk]ey)[A-Za-z_]*"[[:space:]]*:[[:space:]]*")[^"]*"/\1[redacted]"/g' \
    -e 's/([A-Za-z_]*(PASSWORD|SECRET|TOKEN|KEY|password|secret|token)[A-Za-z_]*[=:][[:space:]]*)[^[:space:],;"]+/\1[redacted]/g' \
    -e 's#(://)[^/@[:space:]]+@#\1[redacted]@#g' \
    -e 's/((Bearer|Basic|bearer|basic)[[:space:]]+)[A-Za-z0-9._~+/=-]+/\1[redacted]/g'
}

JOB_ID='' JOB_VERSION='' JOB_FROM='' JOB_STATE='' JOB_REASON='' JOB_MESSAGE='' JOB_ROLLED=false JOB_BACKUP=''
JOB_REQUESTED='' JOB_STARTED='' JOB_FINISHED='' JOB_TAIL=

job_json() {
  local tail="[]" line first=1
  if [ -n "$JOB_TAIL" ]; then
    tail="["
    while IFS= read -r line; do
      [ "$first" = 1 ] || tail="$tail,"
      first=0
      tail="$tail$(json_str "${line:0:400}")"
    done <<<"$JOB_TAIL"
    tail="$tail]"
  fi
  printf '{"id":%s,"version":%s,"from_version":%s,"state":%s,"reason":%s,"message":%s,"rolled_back":%s,"backup":%s,"requested_at":%s,"started_at":%s,"updated_at":%s,"finished_at":%s,"log_tail":%s}' \
    "$(json_str "$JOB_ID")" "$(json_str "$JOB_VERSION")" "$(json_str "$JOB_FROM")" "$(json_str "$JOB_STATE")" \
    "$(json_str "$JOB_REASON")" "$(json_str "$JOB_MESSAGE")" "$JOB_ROLLED" "$(json_str "$JOB_BACKUP")" \
    "$(json_str "$JOB_REQUESTED")" "$(json_str "$JOB_STARTED")" "$(json_str "$(now)")" "$(json_str "$JOB_FINISHED")" "$tail"
}

step() {
  JOB_STATE=$1
  JOB_MESSAGE=$2
  log "$JOB_VERSION: $1: $2"
  printf '== %s %s: %s\n' "$(now)" "$1" "$2" >>"$JOB_LOG"
  write_state status.json "$(job_json)"
}

# finish STATE REASON MESSAGE: the final status, one line of history.
finish() {
  JOB_STATE=$1
  JOB_REASON=$2
  JOB_MESSAGE=$3
  JOB_FINISHED="$(now)"
  if [ "$1" = failed ]; then
    JOB_TAIL="$(tail -n 60 "$JOB_LOG" 2>/dev/null | redact | cut -c1-400 || true)"
    log "$JOB_VERSION: failed ($2): $3"
  else
    JOB_TAIL=
    log "$JOB_VERSION: $1: $3"
  fi
  local json
  json="$(job_json)"
  write_state status.json "$json"
  local hist="$STATE/history.jsonl" tmp
  tmp="$(mktemp "$STATE/.history.XXXXXX")"
  { [ -f "$hist" ] && tail -n 49 "$hist"; printf '%s\n' "$json"; } >"$tmp" || true
  chmod 644 "$tmp"
  mv -f "$tmp" "$hist"
  heartbeat
}

# ---------------------------------------------------------------------------
# Health of the stack, as install-server.sh checks it.

state_of() {
  local id
  id="$(dc ps -a -q "$1" 2>/dev/null | head -n 1)"
  [ -n "$id" ] || { echo missing; return; }
  docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$id" 2>/dev/null || echo missing
}

# wait_healthy DEADLINE SERVICE...: 0 when every service is running and healthy.
wait_healthy() {
  local deadline=$1 svc s
  shift
  for svc in "$@"; do
    while :; do
      s="$(state_of "$svc")"
      case "$s" in
        "running healthy") break ;;
        restarting*|exited*|dead*)
          printf 'service %s: %s\n' "$svc" "$s" >>"$JOB_LOG"
          return 1 ;;
      esac
      if [ "$(date +%s)" -ge "$deadline" ]; then
        printf 'service %s: %s after the time limit\n' "$svc" "$s" >>"$JOB_LOG"
        return 1
      fi
      sleep 3
    done
  done
}

# schema: number of applied migrations in PostgreSQL and ClickHouse, "?" when
# unknown. A change means the new server migrated: the old images must not
# run against that schema.
schema() {
  local pg ch
  pg="$(dc exec -T postgres psql -U netpulse -d netpulse -At -c 'SELECT count(*) FROM schema_migrations' </dev/null 2>/dev/null | tr -d '\r' | head -n 1)" || pg=
  ch="$(dc exec -T clickhouse sh -c 'exec clickhouse-client --user "${CLICKHOUSE_USER:-default}" --password "${CLICKHOUSE_PASSWORD:-}" --query "SELECT count() FROM netpulse.schema_migrations"' </dev/null 2>/dev/null | tr -d '\r' | head -n 1)" || ch=
  matches '[0-9]+' "$pg" || pg='?'
  matches '[0-9]+' "$ch" || ch='?'
  printf '%s/%s' "$pg" "$ch"
}

# ---------------------------------------------------------------------------

prepare_dirs() {
  [ "$(id -u)" = 0 ] || { log "must run as root"; exit 1; }
  mkdir -p "$STATE" "$WORK"
  if [ ! -d "$REQ_DIR" ]; then
    mkdir -p "$REQ_DIR"
    chown "$SERVER_UID:$SERVER_UID" "$REQ_DIR"
    chmod 700 "$REQ_DIR"
  fi
  chmod 755 "$HOST_DIR" "$STATE"
  chmod 700 "$WORK"
}

lock() {
  exec 9>"$WORK/lock"
  flock -w "$1" 9
}

cmd_check() {
  prepare_dirs
  if ! lock 5; then
    log "an update runs, the check is skipped"
    return 0
  fi
  local r k out err
  r="$(repo)"
  k="$(release_keys)"
  now >"$WORK/checked_at"
  if [ -z "$r" ]; then
    printf 'NETPULSE_REPOSITORY_URL in .env is not a github.com repository' >"$WORK/check_error"
  elif out="$(server_cmd update-latest -repo "$r" -keys "$k" 2>"$WORK/check.err")"; then
    if [ "${#out}" -le 65536 ] && [ "${out:0:1}" = "{" ]; then
      write_state available.json "$out"
      : >"$WORK/check_error"
      log "newest release: $(printf '%s' "$out" | sed -nE 's/.*"version":"([0-9.]+)".*/\1/p')"
    else
      printf 'the release check printed no release' >"$WORK/check_error"
    fi
  else
    err="$(tail -n 1 "$WORK/check.err" | sed 's/^update: //' | cut -c1-300)"
    printf '%s' "${err:-the release check failed}" >"$WORK/check_error"
    log "check failed: $err"
  fi
  heartbeat
}

# take_request: moves request.json out of the directory the server can write
# and reads ID and version from it. 1 when there is no request.
take_request() {
  local f="$REQ_DIR/request.json" t="$WORK/request.json" content id version at
  [ -e "$f" ] || [ -L "$f" ] || return 1
  rm -rf -- "$t" || return 1
  mv -f -T -- "$f" "$t" || return 1
  JOB_ID='' JOB_VERSION='' JOB_REQUESTED=
  if [ -L "$t" ] || [ ! -f "$t" ] || [ "$(stat -c %h -- "$t")" != 1 ] || [ "$(stat -c %s -- "$t")" -gt 4096 ]; then
    rm -rf -- "$t"
    return 0
  fi
  content="$(head -c 4096 -- "$t" | LC_ALL=C tr -d '\000-\037')"
  rm -f -- "$t"
  id="$(printf '%s' "$content" | sed -nE 's/.*"id"[[:space:]]*:[[:space:]]*"([0-9a-f-]{36})".*/\1/p' | head -n 1)"
  version="$(printf '%s' "$content" | sed -nE 's/.*"version"[[:space:]]*:[[:space:]]*"([0-9.]{5,29})".*/\1/p' | head -n 1)"
  at="$(printf '%s' "$content" | sed -nE 's/.*"requested_at"[[:space:]]*:[[:space:]]*"([0-9TZ:-]{20})".*/\1/p' | head -n 1)"
  if matches "$UUID_RE" "$id"; then JOB_ID=$id; fi
  if matches "$VERSION_RE" "$version"; then JOB_VERSION=$version; fi
  if matches "$TIME_RE" "$at"; then JOB_REQUESTED=$at; fi
  return 0
}

new_id() {
  if [ -r /proc/sys/kernel/random/uuid ]; then cat /proc/sys/kernel/random/uuid; else printf '00000000-0000-4000-8000-%012d' "$(date +%s)"; fi
}

OLD_HEAD=
restore_config() {
  if [ -f "$WORK/env.before" ]; then
    cat "$WORK/env.before" >"$ENV_FILE"
    chmod 600 "$ENV_FILE"
  fi
  if [ -n "$OLD_HEAD" ]; then
    git -C "$DIR" checkout -q --detach "$OLD_HEAD" >>"$JOB_LOG" 2>&1 || true
  fi
}

update() {
  local v=$JOB_VERSION r k out commit tag_commit backup_on backup_dir keep deadline before after
  local timeout
  r="$(repo)"
  k="$(release_keys)"

  step verifying "Checking the release on GitHub and its signature."
  if [ -z "$JOB_FROM" ]; then
    finish failed installed_unknown "The server image in .env carries no release version. Update by hand with install-server.sh."
    return
  fi
  if [ -z "$r" ]; then
    finish failed invalid_request "NETPULSE_REPOSITORY_URL in .env is not a github.com repository."
    return
  fi
  if ! out="$(server_cmd update-check -repo "$r" -keys "$k" -version "$v" -installed "$JOB_FROM" 2>>"$JOB_LOG")"; then
    local line code text
    line="$(grep '^update: ' "$JOB_LOG" | tail -n 1 || true)"
    code="$(printf '%s' "$line" | sed -nE 's/^update: ([a-z_]{1,40}): .*/\1/p')"
    text="$(printf '%s' "$line" | sed -nE 's/^update: [a-z_]{1,40}: (.*)$/\1/p' | cut -c1-300)"
    finish failed "${code:-verify}" "${text:-The release check failed. The installed server image may be too old for the updater.}"
    return
  fi
  commit="$(printf '%s\n' "$out" | sed -nE 's/^commit=([0-9a-f]{7,40})$/\1/p' | head -n 1)"
  if [ -z "$commit" ]; then
    finish failed signature "The release check named no signed commit."
    return
  fi
  if ! git -C "$DIR" fetch -q --force origin "+refs/tags/v$v:refs/tags/v$v" >>"$JOB_LOG" 2>&1; then
    finish failed fetch "The tag v$v could not be fetched into $DIR."
    return
  fi
  tag_commit="$(git -C "$DIR" rev-parse "refs/tags/v$v^{commit}" 2>>"$JOB_LOG" || true)"
  case "$tag_commit" in
    "$commit"*) ;;
    *)
      finish failed commit_mismatch "The tag v$v points at ${tag_commit:0:12}, the release key signed $commit."
      return ;;
  esac

  backup_on="$(get_env NETPULSE_UPDATER_BACKUP)"
  if [ "$backup_on" != off ]; then
    step backup "Backing up PostgreSQL and ClickHouse."
    backup_dir="$(get_env NETPULSE_UPDATER_BACKUP_DIR)"
    backup_dir="${backup_dir:-/var/backups/netpulse/pre-update}"
    keep="$(get_env NETPULSE_UPDATER_BACKUP_KEEP)"
    matches '[0-9]{1,3}' "$keep" || keep=3
    JOB_BACKUP="$(date -u +%Y%m%dT%H%M%SZ)-v$JOB_FROM-to-v$v"
    mkdir -p "$backup_dir"
    chmod 700 "$backup_dir"
    if ! (cd "$DIR" && COMPOSE_PROJECT=netpulse BACKUP_DIR="$backup_dir" BACKUP_NAME="$JOB_BACKUP" BACKUP_KEEP="$keep" \
      sh scripts/backup.sh) >>"$JOB_LOG" 2>&1; then
      JOB_BACKUP=
      finish failed backup "The backup failed. Nothing was changed."
      return
    fi
  fi

  step pulling "Loading the images of v$v."
  OLD_HEAD="$(git -C "$DIR" rev-parse HEAD)"
  cp -p "$ENV_FILE" "$WORK/env.before"
  chmod 600 "$WORK/env.before"
  before="$(schema)"
  if ! git -C "$DIR" checkout -q --detach "$tag_commit" >>"$JOB_LOG" 2>&1; then
    restore_config
    finish failed fetch "The checkout in $DIR could not switch to v$v. Are there local changes?"
    return
  fi
  if ! NETPULSE_DIR="$DIR" NETPULSE_BIN_DIR="$BIN_DIR" NETPULSE_UPDATER_HOST_DIR="$HOST_DIR" \
    bash "$DIR/infrastructure/install-server.sh" --update "$v" --no-start --lang en >>"$JOB_LOG" 2>&1 </dev/null; then
    restore_config
    finish failed configure "install-server.sh --update $v failed. Nothing was restarted."
    return
  fi
  case "$(git -C "$DIR" rev-parse HEAD)" in
    "$commit"*) ;;
    *)
      restore_config
      finish failed commit_mismatch "After the update the checkout is not at the signed commit $commit."
      return ;;
  esac
  if ! dc pull --quiet >>"$JOB_LOG" 2>&1; then
    restore_config
    finish failed pull "The images of v$v could not be loaded. Nothing was restarted."
    return
  fi

  step restarting "Restarting the stack with v$v. The website and the operations center are unavailable for a short time."
  dc up -d --remove-orphans >>"$JOB_LOG" 2>&1 || true

  step health_check "Waiting until every service is healthy."
  timeout="$(get_env NETPULSE_UPDATER_HEALTH_TIMEOUT)"
  matches '[0-9]{1,5}' "$timeout" || timeout=900
  deadline=$(( $(date +%s) + timeout ))
  if wait_healthy "$deadline" postgres clickhouse nats server web admin; then
    rm -f "$WORK/env.before"
    finish "done" "" "v$v runs."
    return
  fi

  {
    echo "--- last lines of the server log"
    dc logs --no-color --tail 40 server 2>&1 || true
  } >>"$JOB_LOG"
  after="$(schema)"
  if [ "$before" = "$after" ] && [ "${before#*\?}" = "$before" ]; then
    restore_config
    dc up -d --remove-orphans >>"$JOB_LOG" 2>&1 || true
    if wait_healthy "$(( $(date +%s) + timeout ))" postgres clickhouse nats server web admin; then
      JOB_ROLLED=true
      rm -f "$WORK/env.before"
      finish failed health "v$v did not become healthy. v$JOB_FROM runs again."
    else
      finish failed health "v$v did not become healthy, and v$JOB_FROM did not come back either. Check the host: netpulse ps, netpulse logs server."
    fi
    return
  fi
  finish failed health "v$v did not become healthy and changed the database schema ($before to $after migrations). The old version must not run against it. Fix the cause and run install-server.sh --update $v, or restore the backup ${JOB_BACKUP:-from before the update} and start v$JOB_FROM."
}

cmd_run() {
  prepare_dirs
  if ! lock 600; then
    log "another run holds the lock"
    return 0
  fi
  local handled=0
  # A request written while an update ran waits in the directory; the path
  # unit does not fire again for it, so the loop takes it now.
  while take_request; do
    handled=1
    : >"$JOB_LOG"
    chmod 600 "$JOB_LOG"
    JOB_FROM="$(host_version)" JOB_STARTED="$(now)" JOB_FINISHED='' JOB_REASON='' JOB_ROLLED=false JOB_BACKUP='' JOB_TAIL='' OLD_HEAD=
    if [ -z "$JOB_ID" ] || [ -z "$JOB_VERSION" ]; then
      JOB_ID="${JOB_ID:-$(new_id)}"
      JOB_VERSION="${JOB_VERSION:-0.0.0}"
      finish failed invalid_request "The request was not understood and was ignored."
      continue
    fi
    step queued "The host updater took the request."
    update
  done
  [ "$handled" = 1 ] || heartbeat
}

# on_exit reports a run that stopped on an unexpected error. Before the
# restart nothing was applied yet, so the configuration goes back.
# shellcheck disable=SC2329 # called by the trap below
on_exit() {
  local rc=$?
  case "$JOB_STATE" in
    queued|verifying|backup|pulling|restarting|health_check) ;;
    *) return "$rc" ;;
  esac
  case "$JOB_STATE" in queued|verifying|backup|pulling) restore_config ;; esac
  finish failed internal "The host updater stopped with an error in the step $JOB_STATE (exit code $rc). Check the host: journalctl -u netpulse-updater." || true
  return "$rc"
}
trap on_exit EXIT

main() {
  case "${1:-}" in
    run) cmd_run ;;
    check) cmd_check ;;
    status) cat "$STATE/status.json" 2>/dev/null || echo "no update yet" ;;
    version) echo "$UPDATER_VERSION" ;;
    *) echo "usage: netpulse-updater run|check|status" >&2; return 2 ;;
  esac
}

# The whole file is read before anything runs: an update may replace it on disk.
main "$@"
exit $?
