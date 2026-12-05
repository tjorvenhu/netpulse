#!/usr/bin/env bash
# Test of install-server.sh and the host updater in a throwaway container.
# Docker and systemctl are stubs on the PATH, a local bare repository with the
# tags v1.3.0 and v1.4.0 is the origin. Run by TestUpdaterInContainer
# (backend/internal/updater, NETPULSE_TEST_DOCKER=1), or by hand from the
# repository root:
#
#   docker run --rm -v "$PWD:/repo:ro" buildpack-deps:bookworm-scm bash /repo/infrastructure/updater/test/run.sh
#
# With /out mounted, the state files of every scenario are copied there for
# the Go test to read.
set -euo pipefail

REPO=/repo
T=/tmp/t
H=/var/lib/netpulse-updater
D=/opt/netpulse
mkdir -p "$T/bin" /run/systemd/system
export PATH="$T/bin:$PATH"

cat >"$T/bin/systemctl" <<'EOF'
#!/bin/sh
echo "$*" >>/tmp/t/systemctl.log
exit 0
EOF

# The fake docker answers like a stack whose services become healthy. Files
# in /tmp/t switch failures on.
cat >"$T/bin/docker" <<'EOF'
#!/usr/bin/env bash
args="$*"
echo "$args" >>/tmp/t/docker.log
case "$args" in
  info*|"version -f"*) echo 27.0 ;;
  "compose version"*) echo 2.30 ;;
  "run "*update-check*)
    if [ -f /tmp/t/fail-check ]; then cat /tmp/t/fail-check >&2; exit 1; fi
    v="$(sed -nE 's/.*-version ([0-9.]+).*/\1/p' <<<"$args")"
    commit="$(cat "/tmp/t/commit-$v" 2>/dev/null || echo 0000000)"
    if [ -f /tmp/t/wrong-commit ]; then commit=deadbee; fi
    printf 'version=%s\ntag=v%s\ncommit=%s\n' "$v" "$v" "$commit" ;;
  "run "*update-latest*)
    echo '{"version":"1.4.0","published_at":"2026-12-01T08:00:00Z","html_url":"https://github.com/tjorvenhu/netpulse/releases/tag/v1.4.0","notes":"Notes","notes_truncated":false,"verified":true}' ;;
  "run "*) exit 1 ;;
  compose*" pull"*)
    if [ -f /tmp/t/fail-pull ]; then echo "pull access denied" >&2; exit 1; fi ;;
  compose*" up "*)
    img="$(sed -n 's/^NETPULSE_SERVER_IMAGE=//p' /opt/netpulse/.env)"
    echo "$img" >/tmp/t/running
    if [ -f /tmp/t/migrate ] && [ "${img##*:}" = 1.4.0 ]; then echo 31 >/tmp/t/pgcount; fi ;;
  compose*" ps -a -q "*) echo "id-${args##* }" ;;
  "inspect -f"*)
    svc="${args##* id-}"
    running="$(cat /tmp/t/running 2>/dev/null || true)"
    if [ "$svc" = server ] && [ -f /tmp/t/unhealthy ] && [ "${running##*:}" = 1.4.0 ]; then
      echo "running unhealthy"
    else
      echo "running healthy"
    fi ;;
  compose*" logs "*)
    echo 'dial postgres://netpulse:hunter2@postgres:5432/netpulse failed'
    echo 'NETPULSE_SECRET_KEY=c2VjcmV0LWtleS1vZi10ZXN0'
    echo '{"level":"ERROR","msg":"x","password":"hunter2"}' ;;
  compose*" exec -T "*)
    case "$args" in
      *postgres*schema_migrations*) cat /tmp/t/pgcount 2>/dev/null || echo 30 ;;
      *schema_migrations*) echo 12 ;;
      *pg_dumpall*) echo "-- globals" ;;
      *pg_dump*) if [ -f /tmp/t/fail-backup ]; then echo "pg_dump: connection refused" >&2; exit 1; fi; echo PGDMP ;;
      *server_version*) echo 18.1 ;;
      *system.disks*) echo /var/lib/clickhouse/backups/ ;;
      *"BACKUP DATABASE"*) printf 'x\tBACKUP_CREATED\n' ;;
      *"version()"*) echo 26.8 ;;
      *" cat "*) echo PK ;;
    esac ;;
esac
exit 0
EOF
chmod 755 "$T/bin/docker" "$T/bin/systemctl"

fail() { echo "FAIL: $*" >&2; [ -f "$H/state/status.json" ] && cat "$H/state/status.json" >&2; exit 1; }
status_has() { grep -qF -- "$1" "$H/state/status.json" || fail "$2: status.json lacks $1"; }
env_image() { sed -n 's/^NETPULSE_SERVER_IMAGE=//p' "$D/.env"; }
save() {
  if [ -d /out ]; then
    mkdir -p "/out/$1"
    cp "$H/state/"*.json* "/out/$1/" 2>/dev/null || true
  fi
}
request() {
  printf '{"id":"%s","version":"%s","requested_at":"2026-12-05T10:00:00Z"}\n' "$(cat /proc/sys/kernel/random/uuid)" "$1" >"$H/request/request.json"
  chown 65532:65532 "$H/request/request.json"
}
updater_run() { NETPULSE_REPO_URL="$T/origin.git" NETPULSE_IMAGE_OWNER=tjorvenhu netpulse-updater run; }

git config --global user.email test@example.org
git config --global user.name test
git config --global init.defaultBranch main
git config --global advice.detachedHead false

echo "--- origin with two releases"
mkdir -p "$T/src/infrastructure/docker" "$T/src/infrastructure/updater" "$T/src/scripts"
cp "$REPO/infrastructure/install-server.sh" "$T/src/infrastructure/"
cp "$REPO/infrastructure/docker/compose.yml" "$REPO/infrastructure/docker/compose.updater.yml" "$T/src/infrastructure/docker/"
cp "$REPO"/infrastructure/updater/netpulse-updater* "$T/src/infrastructure/updater/"
cp "$REPO/scripts/backup.sh" "$T/src/scripts/"
cp "$REPO/.env.example" "$T/src/"
git -C "$T/src" init -q
git -C "$T/src" add -A
git -C "$T/src" commit -qm "release 1.3.0"
git -C "$T/src" tag v1.3.0
echo "1.4.0" >"$T/src/CHANGES"
git -C "$T/src" add -A
git -C "$T/src" commit -qm "release 1.4.0"
git -C "$T/src" tag v1.4.0
git -C "$T/src" rev-parse --short v1.4.0 >"$T/commit-1.4.0"
git clone -q --bare "$T/src" "$T/origin.git"

echo "--- an installation of 1.3.0 from before the updater"
git clone -q "$T/origin.git" "$D"
git -C "$D" checkout -q --detach v1.3.0
cat >"$D/.env" <<'EOF'
NETPULSE_PUBLIC_URL=https://netpulse.test
NETPULSE_ADMIN_URL=https://admin.netpulse.test
NETPULSE_AGENT_URL=https://agents.netpulse.test
NETPULSE_BOOTSTRAP_EMAIL=admin@netpulse.test
NETPULSE_SECRET_KEY=c2VjcmV0LWtleS1vZi10ZXN0LTEyMzQ1Njc4OTAxMjM0
POSTGRES_PASSWORD=hunter2
CLICKHOUSE_PASSWORD=hunter3
NETPULSE_METRICS_TOKEN=metrics
NETPULSE_RELEASE_KEY=3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c=
NETPULSE_REPOSITORY_URL=https://github.com/tjorvenhu/netpulse
NETPULSE_SERVER_IMAGE=ghcr.io/tjorvenhu/netpulse-server:1.3.0
NETPULSE_WEB_IMAGE=ghcr.io/tjorvenhu/netpulse-web:1.3.0
NETPULSE_ADMIN_IMAGE=ghcr.io/tjorvenhu/netpulse-admin:1.3.0
NETPULSE_AGENT_IMAGE=ghcr.io/tjorvenhu/netpulse-agent:1.3.0
NETPULSE_HTTP_BIND=127.0.0.1:8080
NETPULSE_WEB_BIND=127.0.0.1:3000
NETPULSE_ADMIN_BIND=127.0.0.1:3001
NETPULSE_TRUSTED_PROXIES=127.0.0.1
NETPULSE_UPDATER_HEALTH_TIMEOUT=6
NETPULSE_UPDATER_BACKUP_DIR=/var/backups/np
EOF

echo "--- install-server.sh installs the updater"
NETPULSE_REPO_URL="$T/origin.git" NETPULSE_REF=v1.3.0 NETPULSE_IMAGE_OWNER=tjorvenhu \
  bash "$D/infrastructure/install-server.sh" --lang en >"$T/install.log" 2>&1 || { cat "$T/install.log"; fail "install"; }
test -x /usr/local/bin/netpulse-updater || fail "updater not installed"
grep -qx 'ExecStart=/usr/local/bin/netpulse-updater run' /etc/systemd/system/netpulse-updater.service || fail "service unit"
grep -qx 'PathExists=/var/lib/netpulse-updater/request/request.json' /etc/systemd/system/netpulse-updater.path || fail "path unit"
grep -qx 'Environment=NETPULSE_DIR=/opt/netpulse' /etc/systemd/system/netpulse-updater-check.service || fail "check unit"
grep -qx 'enable --now netpulse-updater.path netpulse-updater-check.timer' "$T/systemctl.log" || fail "units not enabled"
[ "$(stat -c '%a %u' "$H/request")" = "700 65532" ] || fail "request directory: $(stat -c '%a %u' "$H/request")"
[ "$(stat -c '%a %u' "$H/state")" = "755 0" ] || fail "state directory"
grep -qx 'NETPULSE_UPDATER_HOST_DIR=/var/lib/netpulse-updater' "$D/.env" || fail ".env lacks the host directory"
grep -q 'compose.updater.yml' /usr/local/bin/netpulse || fail "the netpulse command lacks compose.updater.yml"
grep -q -- '-f infrastructure/docker/compose.updater.yml up -d' "$T/docker.log" || fail "the stack started without the updater directory"
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "image after install: $(env_image)"

echo "--- check writes the newest release and a heartbeat"
NETPULSE_REPO_URL="$T/origin.git" netpulse-updater check
grep -q '"version":"1.4.0"' "$H/state/available.json" || fail "available.json"
grep -q '"host_version":"1.3.0"' "$H/state/updater.json" || fail "updater.json"
grep -q 'update-latest -repo tjorvenhu/netpulse -keys 3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c=' "$T/docker.log" || fail "check arguments"
grep -q -- '--network\|--privileged\|docker.sock' "$T/docker.log" && fail "the check container got more than it needs"
save check

echo "--- a request with shell in the version is refused, nothing runs"
: >"$T/docker.log"
printf '{"id":"%s","version":"1.4.0; touch /tmp/pwned","requested_at":"x"}' "$(cat /proc/sys/kernel/random/uuid)" >"$H/request/request.json"
updater_run
status_has '"state":"failed"' invalid
status_has '"reason":"invalid_request"' invalid
[ ! -e /tmp/pwned ] || fail "the version was executed"
[ ! -s "$T/docker.log" ] || fail "docker was called for an invalid request: $(cat "$T/docker.log")"
[ ! -e "$H/request/request.json" ] || fail "request not taken"
save invalid

echo "--- a symbolic link as request is refused and its target stays"
echo secret >/root/target
ln -s /root/target "$H/request/request.json"
updater_run
status_has '"reason":"invalid_request"' symlink
[ "$(cat /root/target)" = secret ] || fail "the link target was touched"

echo "--- the release check refuses a downgrade"
echo "update: downgrade: 1.2.0 is older than the installed 1.3.0; migrations only go forward" >"$T/fail-check"
request 1.2.0
updater_run
rm -f "$T/fail-check"
status_has '"reason":"downgrade"' downgrade
status_has 'migrations only go forward' downgrade
save downgrade

echo "--- a tag that is not the signed commit is refused"
touch "$T/wrong-commit"
request 1.4.0
updater_run
rm -f "$T/wrong-commit"
status_has '"reason":"commit_mismatch"' mismatch
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "mismatch changed .env"

echo "--- a failed backup stops the update"
touch "$T/fail-backup"
request 1.4.0
updater_run
rm -f "$T/fail-backup"
status_has '"reason":"backup"' backup
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "backup failure changed .env"
[ "$(git -C "$D" describe --tags)" = v1.3.0 ] || fail "backup failure changed the checkout"

echo "--- a failed pull restores the configuration"
touch "$T/fail-pull"
request 1.4.0
updater_run
rm -f "$T/fail-pull"
status_has '"reason":"pull"' pull
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "pull failure left .env at $(env_image)"
[ "$(git -C "$D" describe --tags)" = v1.3.0 ] || fail "pull failure left the checkout at $(git -C "$D" describe --tags)"

echo "--- unhealthy without schema change: back to 1.3.0"
touch "$T/unhealthy"
request 1.4.0
updater_run
status_has '"reason":"health"' rollback
status_has '"rolled_back":true' rollback
status_has 'runs again' rollback
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "rollback left .env at $(env_image)"
[ "$(git -C "$D" describe --tags)" = v1.3.0 ] || fail "rollback left the checkout at $(git -C "$D" describe --tags)"
[ "$(cat "$T/running")" = ghcr.io/tjorvenhu/netpulse-server:1.3.0 ] || fail "1.3.0 was not started again"
status_has 'last lines of the server log' rollback
status_has '[redacted]' rollback
if grep -q 'hunter2\|c2VjcmV0' "$H/state/status.json" "$H/state/history.jsonl"; then fail "a secret reached the status"; fi
save rollback

echo "--- unhealthy after migrations: no rollback"
touch "$T/migrate"
request 1.4.0
updater_run
rm -f "$T/unhealthy" "$T/migrate"
status_has '"reason":"health"' migrated
status_has '"rolled_back":false' migrated
status_has 'changed the database schema (30/12 to 31/12 migrations)' migrated
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.4.0 ] || fail "after migrations .env is at $(env_image)"
save migrated

echo "--- back to 1.3.0 by hand for the last scenario"
git -C "$D" checkout -q --detach v1.3.0
sed -i 's/:1\.4\.0$/:1.3.0/' "$D/.env"
echo 30 >"$T/pgcount"

echo "--- update to 1.4.0"
request 1.4.0
updater_run
status_has '"state":"done"' "done"
status_has '"from_version":"1.3.0"' "done"
status_has '"requested_at":"2026-12-05T10:00:00Z"' "done"
[ "$(env_image)" = ghcr.io/tjorvenhu/netpulse-server:1.4.0 ] || fail "after the update .env is at $(env_image)"
grep -qx 'NETPULSE_WEB_IMAGE=ghcr.io/tjorvenhu/netpulse-web:1.4.0' "$D/.env" || fail "web image"
[ "$(git -C "$D" describe --tags)" = v1.4.0 ] || fail "checkout at $(git -C "$D" describe --tags)"
[ "$(cat "$T/running")" = ghcr.io/tjorvenhu/netpulse-server:1.4.0 ] || fail "1.4.0 not started"
ls /var/backups/np/*-v1.3.0-to-v1.4.0/MANIFEST.txt >/dev/null || fail "no backup"
[ "$(stat -c %a "$D/.env")" = 600 ] || fail ".env mode"
[ "$(wc -l <"$H/state/history.jsonl")" -ge 9 ] || fail "history"
grep -q '"host_version":"1.4.0"' "$H/state/updater.json" || fail "heartbeat after the update"
[ ! -e "$H/work/env.before" ] || fail "copy of .env left behind"
save "done"

echo "--- no request: only a heartbeat"
updater_run
status_has '"state":"done"' idle

echo "--- install-server.sh --update refuses what is not a version"
if bash "$D/infrastructure/install-server.sh" --update '1.4.0;id' >/dev/null 2>&1; then fail "--update accepted a bad version"; fi

echo UPDATER-TEST-OK
