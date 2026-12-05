#!/usr/bin/env bash
# NetPulse server installer for one Docker host.
#
# Installs or updates the compose stack of infrastructure/docker/compose.yml
# with the published images: fetches the repository, asks for the settings on
# the first run (domain, first administrator, reverse proxy, mail), generates
# the secrets, starts the stack, waits until it is healthy and prints what the
# reverse proxy has to route. Running it again updates the installation and
# keeps .env and its secrets.
#
# Fresh host:
#
#   curl -fsSLO https://raw.githubusercontent.com/tjorvenhu/netpulse/build/v1/infrastructure/install-server.sh
#   sudo bash install-server.sh --lang de
#
# A private fork needs GitHub tokens: GITHUB_TOKEN for the repository
# (Contents: Read-only) and GHCR_TOKEN for private images (read:packages). The
# script asks for them when an anonymous download is refused.
#
# Host with a clone:   sudo bash /opt/netpulse/infrastructure/install-server.sh
#
# Options:
#   --reconfigure      ask all questions again (secrets are kept)
#   --lang de|en       language of the messages (default: from $LANG)
#   --no-start         write the configuration only
#   --update VERSION   update an existing installation to the release
#                      vVERSION (1.4.0) without any question. The host
#                      updater calls it this way.
#   --no-updater       do not install the host updater (see below)
#
# Host updater: on a host with systemd the script installs
# /usr/local/bin/netpulse-updater with a path unit and a timer
# (infrastructure/updater). The operations center then shows new releases
# and updates the stack with one button. The server container gets no Docker
# socket and no privilege for it, only the directory
# NETPULSE_UPDATER_HOST_DIR (/var/lib/netpulse-updater), where it may write
# an update request. docs/operations/deployment.md, section "Updates".
#
# Every question can be answered in advance with an environment variable,
# which also allows an unattended run: NETPULSE_DOMAIN, NETPULSE_ADMIN_EMAIL,
# NETPULSE_PROXY_MODE (local|remote), NETPULSE_PROXY_ADDR, NETPULSE_HOST_ADDR,
# NETPULSE_HTTP_PORT, NETPULSE_WEB_PORT, NETPULSE_ADMIN_PORT (default 8080, 3000,
# 3001, or the next free ports from 18080, 13000, 13100 when those are taken),
# NETPULSE_LOCALE, NETPULSE_SMTP_ADDR (empty: no mail; "-" skips the question),
# NETPULSE_SMTP_FROM, NETPULSE_SMTP_USERNAME, NETPULSE_SMTP_PASSWORD,
# GITHUB_TOKEN (repository), GHCR_TOKEN (images), NETPULSE_IMAGE_OWNER.
# Paths: NETPULSE_DIR (/opt/netpulse), NETPULSE_BIN_DIR (/usr/local/bin),
# NETPULSE_REPO_URL, NETPULSE_REF (build/v1), NETPULSE_VERSION (image tag,
# default: the newest tag of the checked out commit), NETPULSE_UPDATER
# (auto|on|off, default auto: with systemd), NETPULSE_UPDATER_HOST_DIR,
# NETPULSE_SYSTEMD_DIR (/etc/systemd/system).

set -euo pipefail

DIR="${NETPULSE_DIR:-/opt/netpulse}"
BIN_DIR="${NETPULSE_BIN_DIR:-/usr/local/bin}"
REPO_URL="${NETPULSE_REPO_URL:-https://github.com/tjorvenhu/netpulse.git}"
REF="${NETPULSE_REF:-build/v1}"
# Public key of the release key of this repository (not a secret). Agents
# releases are offered only with artifacts it signed.
RELEASE_KEY_DEFAULT="3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c="

RECONFIGURE=0
START=1
UPDATE_TO=
WANT_UPDATER="${NETPULSE_UPDATER:-auto}"
UPDATER=0
case "${LANG:-}" in de*) L=de ;; *) L=en ;; esac
while [ $# -gt 0 ]; do
  case "$1" in
    --reconfigure) RECONFIGURE=1 ;;
    --no-start) START=0 ;;
    --lang) shift; L="${1:-en}" ;;
    --lang=*) L="${1#--lang=}" ;;
    --update) shift; UPDATE_TO="${1:-}" ;;
    --update=*) UPDATE_TO="${1#--update=}" ;;
    --no-updater) WANT_UPDATER=off ;;
    -h|--help) sed -n '/^set -euo pipefail$/q;2,$p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done
[ "$L" = de ] || L=en
if [ -n "$UPDATE_TO" ]; then
  UPDATE_TO="${UPDATE_TO#v}"
  if ! grep -Eqx '(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})' <<<"$UPDATE_TO"; then
    echo "--update needs a release version such as 1.4.0" >&2; exit 2
  fi
  REF="v$UPDATE_TO"
fi

# ---------------------------------------------------------------------------
# Output and questions

if [ -t 1 ]; then B=$'\033[1m'; R=$'\033[31m'; G=$'\033[32m'; Y=$'\033[33m'; N=$'\033[0m'; else B=; R=; G=; Y=; N=; fi
msg() { if [ "$L" = de ]; then printf '%s\n' "$2"; else printf '%s\n' "$1"; fi; }
step() { printf '\n%s== %s%s\n' "$B" "$(msg "$1" "$2")" "$N"; }
ok() { printf '%s[ok]%s %s\n' "$G" "$N" "$(msg "$1" "$2")"; }
warn() { printf '%s[!]%s %s\n' "$Y" "$N" "$(msg "$1" "$2")" >&2; }
die() { printf '%s[x]%s %s\n' "$R" "$N" "$(msg "$1" "$2")" >&2; exit 1; }

TTY=/dev/tty
have_tty() { [ -r "$TTY" ] && { : <"$TTY"; } 2>/dev/null; }

# ask VAR "question en" "frage de" default [secret]
# A value already in the environment answers the question.
ask() {
  local var=$1 en=$2 de=$3 def=${4-} secret=${5-} reply
  if [ -n "${!var+x}" ] && [ -n "${!var}" ]; then return 0; fi
  local env_name="NETPULSE_$var"
  case "$var" in TOKEN) env_name=GITHUB_TOKEN ;; GHCR) env_name=GHCR_TOKEN ;; esac
  have_tty || die "No terminal for the question \"$en\". Set $env_name." "Kein Terminal für die Frage \"$de\". Setze $env_name."
  local q; q="$(msg "$en" "$de")"
  [ -n "$def" ] && [ -z "$secret" ] && q="$q [$def]"
  if [ -n "$secret" ]; then
    read -r -s -p "$q: " reply <"$TTY"; echo >&2
  else
    read -r -p "$q: " reply <"$TTY"
  fi
  [ -z "$reply" ] && reply=$def
  printf -v "$var" '%s' "$reply"
}

# ---------------------------------------------------------------------------
# .env helpers. Values are written unquoted when they are plain and in single
# quotes otherwise, so that "#" or spaces do not cut them (compose syntax).

ENV_FILE="$DIR/.env"
get_env() {
  [ -f "$ENV_FILE" ] || return 0
  local v
  v="$(sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1)"
  v="${v%%[[:space:]]#*}"
  case "$v" in \'*\') v="${v#\'}"; v="${v%\'}" ;; \"*\") v="${v#\"}"; v="${v%\"}" ;; esac
  printf '%s' "$v"
}
set_env() {
  local key=$1 val=$2 line
  case "$val" in *"'"*) die "$key: single quotes are not allowed." "$key: einfache Anführungszeichen sind nicht erlaubt." ;; esac
  if grep -Eq '^[A-Za-z0-9._@:/+=,%-]*$' <<<"$val"; then line="$key=$val"; else line="$key='$val'"; fi
  KEY="$key" LINE="$line" awk '
    BEGIN { k = ENVIRON["KEY"]; l = ENVIRON["LINE"]; done = 0 }
    !done && ($0 ~ "^#?[[:space:]]*" k "=") { print l; done = 1; next }
    { print }
    END { if (!done) print l }
  ' "$ENV_FILE" >"$ENV_FILE.tmp"
  cat "$ENV_FILE.tmp" >"$ENV_FILE"
  rm -f "$ENV_FILE.tmp"
}

# compose_files: the -f arguments of the stack, relative to $DIR.
compose_files() {
  printf '%s\n' -f infrastructure/docker/compose.yml -f infrastructure/docker/compose.backup.yml
  if [ "$UPDATER" = 1 ]; then printf '%s\n' -f infrastructure/docker/compose.updater.yml; fi
}
dc() {
  local files
  mapfile -t files < <(compose_files)
  (cd "$DIR" && docker compose --env-file .env "${files[@]}" "$@")
}

# ---------------------------------------------------------------------------
step "Checking the host" "Host prüfen"

for cmd in docker git curl openssl awk sed grep; do
  command -v "$cmd" >/dev/null 2>&1 || die "$cmd is missing. Install it and run the script again." "$cmd fehlt. Installiere es und starte das Skript erneut."
done
docker info >/dev/null 2>&1 || die "Docker does not answer. Is the daemon running, and may this user use it (root or group docker)?" "Docker antwortet nicht. Läuft der Dienst, und darf dieser Benutzer ihn nutzen (root oder Gruppe docker)?"
docker compose version >/dev/null 2>&1 || die "The Docker Compose plugin is missing (apt install docker-compose-plugin)." "Das Docker-Compose-Plugin fehlt (apt install docker-compose-plugin)."
ok "Docker $(docker version -f '{{.Server.Version}}' 2>/dev/null), $(docker compose version --short)" "Docker $(docker version -f '{{.Server.Version}}' 2>/dev/null), Compose $(docker compose version --short)"

if command -v timedatectl >/dev/null 2>&1; then
  if [ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null)" = yes ]; then
    ok "Clock synchronized" "Uhr ist synchronisiert"
  else
    warn "The clock is not synchronized. Agents more than 90 seconds off are refused (timedatectl set-ntp true)." "Die Uhr ist nicht synchronisiert. Agents mit mehr als 90 Sekunden Abweichung werden abgelehnt (timedatectl set-ntp true)."
  fi
fi

mem_kb="$(awk '/^MemTotal:/ {print $2}' /proc/meminfo 2>/dev/null || echo 0)"
if [ "${mem_kb:-0}" -gt 0 ] && [ "$mem_kb" -lt 3500000 ]; then
  warn "Less than 4 GB of memory. ClickHouse may be stopped by the kernel." "Weniger als 4 GB Arbeitsspeicher. ClickHouse kann vom Kernel beendet werden."
fi

# ---------------------------------------------------------------------------
step "Fetching NetPulse" "NetPulse holen"

TOKEN="${GITHUB_TOKEN:-}"
g() {
  if [ -n "$TOKEN" ]; then
    git -c "http.https://github.com/.extraheader=AUTHORIZATION: basic $(printf 'x-access-token:%s' "$TOKEN" | base64 | tr -d '\n')" "$@"
  else
    GIT_TERMINAL_PROMPT=0 git "$@"
  fi
}
if [ -z "$TOKEN" ] && ! GIT_TERMINAL_PROMPT=0 git ls-remote "$REPO_URL" HEAD >/dev/null 2>&1; then
  msg "The repository needs a GitHub token with read access to its contents." "Das Repository braucht einen GitHub-Token mit Lesezugriff auf den Inhalt."
  ask TOKEN "GitHub token (input hidden)" "GitHub-Token (Eingabe unsichtbar)" "" secret
fi
g ls-remote "$REPO_URL" HEAD >/dev/null 2>&1 || die "Cannot read $REPO_URL. Check the token (Contents: Read-only for this repository)." "$REPO_URL ist nicht lesbar. Prüfe den Token (Contents: Read-only für dieses Repository)."

if [ -n "$UPDATE_TO" ] && [ ! -d "$DIR/.git" ]; then
  die "--update needs an existing installation in $DIR." "--update braucht eine bestehende Installation in $DIR."
fi
if [ -d "$DIR/.git" ]; then
  g -C "$DIR" fetch -q --tags origin "$REF"
  git -C "$DIR" checkout -q --detach FETCH_HEAD
else
  if [ -e "$DIR" ] && [ -n "$(ls -A "$DIR" 2>/dev/null)" ]; then
    die "$DIR exists and is not a NetPulse checkout." "$DIR existiert und ist kein NetPulse-Verzeichnis."
  fi
  mkdir -p "$DIR"
  g clone -q --branch "$REF" "$REPO_URL" "$DIR"
fi
COMMIT="$(git -C "$DIR" rev-parse --short HEAD)"
VERSION="${UPDATE_TO:-${NETPULSE_VERSION:-$(git -C "$DIR" describe --tags --abbrev=0 2>/dev/null || true)}}"
VERSION="${VERSION#v}"
[ -n "$VERSION" ] || die "No release tag found. Set NETPULSE_VERSION." "Kein Release-Tag gefunden. Setze NETPULSE_VERSION."
OWNER="${NETPULSE_IMAGE_OWNER:-$(printf '%s' "$REPO_URL" | sed -E 's#^.*github\.com[:/]+([^/]+)/.*$#\1#' | tr '[:upper:]' '[:lower:]')}"
ok "$DIR at $REF ($COMMIT), images $VERSION" "$DIR auf $REF ($COMMIT), Images $VERSION"

# ---------------------------------------------------------------------------
step "Configuration" "Konfiguration"

NEW_ENV=0
if [ ! -f "$ENV_FILE" ]; then
  cp "$DIR/.env.example" "$ENV_FILE"
  NEW_ENV=1
fi
chmod 600 "$ENV_FILE"

need_questions=$RECONFIGURE
[ "$NEW_ENV" = 1 ] && need_questions=1
for k in NETPULSE_PUBLIC_URL NETPULSE_AGENT_URL NETPULSE_ADMIN_URL NETPULSE_BOOTSTRAP_EMAIL; do
  v="$(get_env "$k")"
  case "$k:$v" in *:|*_URL:*example.org*) need_questions=1 ;; esac
done

if [ "$need_questions" = 1 ] && [ -n "$UPDATE_TO" ]; then
  die "The configuration in $ENV_FILE is incomplete. Run the script once without --update." "Die Konfiguration in $ENV_FILE ist unvollständig. Das Skript einmal ohne --update starten."
fi

valid_domain() { grep -Eq '^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$' <<<"$1"; }
# port_taken PORT: another program listens on PORT (NetPulse itself does not count).
port_taken() {
  command -v ss >/dev/null 2>&1 || return 1
  [ -n "$(ss -Hltn "sport = :$1" 2>/dev/null)" ] || return 1
  [ -z "$(docker ps --filter "publish=$1" --filter "label=com.docker.compose.project=netpulse" -q)" ]
}
in_list() { local x=$1 y; shift; for y in "$@"; do [ "$x" = "$y" ] && return 0; done; return 1; }
# free_port WANTED FALLBACK USED...: WANTED when it is free, else the first free port from FALLBACK on.
free_port() {
  local want=$1 p=$2; shift 2
  if ! port_taken "$want" && ! in_list "$want" "$@"; then echo "$want"; return; fi
  while port_taken "$p" || in_list "$p" "$@"; do p=$((p + 1)); done
  echo "$p"
}
cur_port() { local b; b="$(get_env "$1")"; b="${b##*:}"; printf '%s' "${b:-$2}"; }
valid_addr() { grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}(/[0-9]{1,2})?$|^[0-9a-fA-F:]+:[0-9a-fA-F:]*(/[0-9]{1,3})?$' <<<"$1"; }

if [ "$need_questions" = 1 ]; then
  cur="$(get_env NETPULSE_PUBLIC_URL)"; cur="${cur#https://}"; case "$cur" in *example.org*) cur= ;; esac
  DOMAIN="${NETPULSE_DOMAIN:-}"
  while :; do
    ask DOMAIN "Domain of the website (admin. and agents. are put in front)" "Domain der Website (admin. und agents. kommen davor)" "${cur:-netpulse.huether.tech}"
    DOMAIN="$(printf '%s' "$DOMAIN" | tr '[:upper:]' '[:lower:]')"; DOMAIN="${DOMAIN#https://}"; DOMAIN="${DOMAIN%/}"
    valid_domain "$DOMAIN" && break
    warn "Not a domain: $DOMAIN" "Keine gültige Domain: $DOMAIN"; DOMAIN=
  done

  cur="$(get_env NETPULSE_BOOTSTRAP_EMAIL)"
  ADMIN_EMAIL="${NETPULSE_ADMIN_EMAIL:-}"
  while :; do
    ask ADMIN_EMAIL "Email address of the first administrator" "E-Mail-Adresse des ersten Administrators" "$cur"
    grep -Eq '^[^@[:space:]]+@[^@[:space:]]+\.[^@[:space:]]+$' <<<"$ADMIN_EMAIL" && break
    warn "Not an email address." "Keine gültige E-Mail-Adresse."; ADMIN_EMAIL=
  done

  echo
  msg "Where does the reverse proxy with TLS run?" "Wo läuft der Reverse Proxy mit TLS?"
  msg "  1) on this host, as a program (not in a container)" "  1) auf diesem Host, als Programm (nicht im Container)"
  msg "  2) on another machine (for example HAProxy in the DMZ)" "  2) auf einem anderen Rechner (zum Beispiel HAProxy in der DMZ)"
  PROXY_MODE="${NETPULSE_PROXY_MODE:-}"
  case "$PROXY_MODE" in local) PROXY_MODE=1 ;; remote) PROXY_MODE=2 ;; esac
  cur_bind="$(get_env NETPULSE_HTTP_BIND)"
  def_mode=1; case "$cur_bind" in ""|127.0.0.1:*) ;; *) def_mode=2 ;; esac
  while :; do
    ask PROXY_MODE "Choice" "Auswahl" "$def_mode"
    case "$PROXY_MODE" in 1|2) break ;; esac
    PROXY_MODE=
  done

  if [ "$PROXY_MODE" = 1 ]; then
    HOST_ADDR=127.0.0.1
    PROXY_ADDR=127.0.0.1
  else
    detected="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "src") print $(i + 1)}' | head -n 1 || true)"
    cur="${cur_bind%:*}"; case "$cur" in ""|127.0.0.1) cur="$detected" ;; esac
    HOST_ADDR="${NETPULSE_HOST_ADDR:-}"
    while :; do
      ask HOST_ADDR "Address of THIS host that the proxy connects to (0.0.0.0: all addresses)" "Adresse DIESES Hosts, mit der sich der Proxy verbindet (0.0.0.0: alle Adressen)" "$cur"
      if ! valid_addr "$HOST_ADDR"; then
        warn "Not an IP address." "Keine gültige IP-Adresse."; HOST_ADDR=; continue
      fi
      # Docker can bind only to an address the host has (or 0.0.0.0).
      host_addrs="$(ip -o addr show 2>/dev/null | awk '{print $4}' | cut -d/ -f1 || true)"
      own_addrs="$(ip -o -4 addr show scope global 2>/dev/null | awk '{printf "%s ", $4}' | sed 's#/[0-9]*##g' || true)"
      if [ "$HOST_ADDR" != 0.0.0.0 ] && [ -n "$host_addrs" ] && ! grep -qxF "$HOST_ADDR" <<<"$host_addrs"; then
        warn "$HOST_ADDR is not an address of this host. Its addresses: $own_addrs" "$HOST_ADDR ist keine Adresse dieses Hosts. Seine Adressen: $own_addrs"
        HOST_ADDR=; continue
      fi
      break
    done
    cur="$(get_env NETPULSE_TRUSTED_PROXIES)"; case "$cur" in 127.0.0.1) cur= ;; esac
    PROXY_ADDR="${NETPULSE_PROXY_ADDR:-}"
    while :; do
      ask PROXY_ADDR "Address of the proxy as this host sees it (IP or network, e.g. 10.0.0.5)" "Adresse des Proxys, wie dieser Host ihn sieht (IP oder Netz, z. B. 10.0.0.5)" "$cur"
      ok_all=1
      IFS=',' read -r -a parts <<<"$PROXY_ADDR"
      for p in "${parts[@]}"; do valid_addr "${p// /}" || ok_all=0; done
      [ "$ok_all" = 1 ] && [ -n "$PROXY_ADDR" ] && break
      warn "Not an IP address or network." "Keine gültige IP-Adresse oder Netz."; PROXY_ADDR=
    done
    PROXY_ADDR="${PROXY_ADDR// /}"
  fi

  cur="$(get_env NETPULSE_DEFAULT_LOCALE)"
  LOCALE="${NETPULSE_LOCALE:-}"
  while :; do
    ask LOCALE "Default language of the website (de or en)" "Standardsprache der Website (de oder en)" "${cur:-$L}"
    case "$LOCALE" in de|en) break ;; esac
    LOCALE=
  done

  echo
  msg "Mail server for confirmations and password resets. Empty: no mail for now (can be added later with --reconfigure)." "Mailserver für Bestätigungen und Passwort-Links. Leer: vorerst keine Mails (später mit --reconfigure nachtragen)."
  SMTP_ADDR="${NETPULSE_SMTP_ADDR-__ask__}"
  if [ "$SMTP_ADDR" = "__ask__" ]; then
    SMTP_ADDR=
    cur="$(get_env NETPULSE_SMTP_ADDR)"
    if have_tty; then
      read -r -p "$(msg "SMTP server host:port (e.g. smtp.example.org:587)" "SMTP-Server host:port (z. B. smtp.example.org:587)")${cur:+ [$cur]}: " SMTP_ADDR <"$TTY"
    fi
    [ -z "$SMTP_ADDR" ] && SMTP_ADDR=$cur
  fi
  [ "$SMTP_ADDR" = "-" ] && SMTP_ADDR="$(get_env NETPULSE_SMTP_ADDR)"
  if [ -n "$SMTP_ADDR" ]; then
    case "$SMTP_ADDR" in *:[0-9]*) ;; *) SMTP_ADDR="$SMTP_ADDR:587" ;; esac
    SMTP_FROM="${NETPULSE_SMTP_FROM:-}"
    ask SMTP_FROM "Sender address" "Absenderadresse" "$(get_env NETPULSE_SMTP_FROM || true)"
    [ -n "$SMTP_FROM" ] || SMTP_FROM="netpulse@$DOMAIN"
    SMTP_USERNAME="${NETPULSE_SMTP_USERNAME:-}"
    ask SMTP_USERNAME "SMTP user name (empty: none)" "SMTP-Benutzername (leer: keiner)" "$(get_env NETPULSE_SMTP_USERNAME || true)" || true
    SMTP_PASSWORD="${NETPULSE_SMTP_PASSWORD:-}"
    if [ -n "$SMTP_USERNAME" ]; then
      prev_pw="$(get_env NETPULSE_SMTP_PASSWORD)"
      ask SMTP_PASSWORD "SMTP password (input hidden${prev_pw:+, empty keeps the old one})" "SMTP-Passwort (Eingabe unsichtbar${prev_pw:+, leer behält das alte})" "$prev_pw" secret
    fi
  fi

  set_env NETPULSE_PUBLIC_URL "https://$DOMAIN"
  set_env NETPULSE_ADMIN_URL "https://admin.$DOMAIN"
  set_env NETPULSE_AGENT_URL "https://agents.$DOMAIN"
  set_env NETPULSE_BOOTSTRAP_EMAIL "$ADMIN_EMAIL"
  set_env NETPULSE_TRUSTED_PROXIES "$PROXY_ADDR"
  HTTP_PORT="${NETPULSE_HTTP_PORT:-$(free_port "$(cur_port NETPULSE_HTTP_BIND 8080)" 18080)}"
  WEB_PORT="${NETPULSE_WEB_PORT:-$(free_port "$(cur_port NETPULSE_WEB_BIND 3000)" 13000 "$HTTP_PORT")}"
  ADMIN_PORT="${NETPULSE_ADMIN_PORT:-$(free_port "$(cur_port NETPULSE_ADMIN_BIND 3001)" 13100 "$HTTP_PORT" "$WEB_PORT")}"
  ok "Ports: server $HTTP_PORT, website $WEB_PORT, operations center $ADMIN_PORT" "Ports: Server $HTTP_PORT, Website $WEB_PORT, Operations Center $ADMIN_PORT"
  set_env NETPULSE_HTTP_BIND "$HOST_ADDR:$HTTP_PORT"
  set_env NETPULSE_WEB_BIND "$HOST_ADDR:$WEB_PORT"
  set_env NETPULSE_ADMIN_BIND "$HOST_ADDR:$ADMIN_PORT"
  set_env NETPULSE_DEFAULT_LOCALE "$LOCALE"
  if [ -n "$SMTP_ADDR" ]; then
    set_env NETPULSE_SMTP_ADDR "$SMTP_ADDR"
    set_env NETPULSE_SMTP_FROM "$SMTP_FROM"
    set_env NETPULSE_SMTP_FROM_NAME "$(get_env NETPULSE_BRAND_NAME || true)"
    [ -n "${SMTP_USERNAME:-}" ] && set_env NETPULSE_SMTP_USERNAME "$SMTP_USERNAME"
    [ -n "${SMTP_PASSWORD:-}" ] && set_env NETPULSE_SMTP_PASSWORD "$SMTP_PASSWORD"
    case "$SMTP_ADDR" in *:465) set_env NETPULSE_SMTP_IMPLICIT_TLS true ;; esac
  fi
fi

# Secrets: generated once, never replaced. The databases keep the passwords
# they were created with, so a new password would lock the server out.
volume_exists() { docker volume inspect "netpulse_$1" >/dev/null 2>&1; }
if [ -z "$(get_env NETPULSE_SECRET_KEY)" ]; then
  volume_exists pgdata && die "NETPULSE_SECRET_KEY is empty, but a database exists. Restore the key from your password manager into $ENV_FILE." "NETPULSE_SECRET_KEY ist leer, aber es gibt schon eine Datenbank. Trage den Schlüssel aus deinem Passwortmanager in $ENV_FILE ein."
  set_env NETPULSE_SECRET_KEY "$(openssl rand -base64 32)"
  NEW_SECRET=1
fi
for k in POSTGRES_PASSWORD:pgdata CLICKHOUSE_PASSWORD:chdata; do
  name=${k%%:*}; vol=${k#*:}
  if [ -z "$(get_env "$name")" ]; then
    volume_exists "$vol" && die "$name is empty, but the volume netpulse_$vol exists. Enter the old password in $ENV_FILE." "$name ist leer, aber das Volume netpulse_$vol existiert. Trage das alte Passwort in $ENV_FILE ein."
    set_env "$name" "$(openssl rand -hex 24)"
  fi
done
[ -n "$(get_env NETPULSE_METRICS_TOKEN)" ] || set_env NETPULSE_METRICS_TOKEN "$(openssl rand -hex 32)"
[ -n "$(get_env NETPULSE_RELEASE_KEY)" ] || set_env NETPULSE_RELEASE_KEY "$RELEASE_KEY_DEFAULT"
[ -n "$(get_env NETPULSE_REPOSITORY_URL)" ] || set_env NETPULSE_REPOSITORY_URL "${REPO_URL%.git}"
for img in server web admin; do
  set_env "NETPULSE_$(printf '%s' "$img" | tr '[:lower:]' '[:upper:]')_IMAGE" "ghcr.io/$OWNER/netpulse-$img:$VERSION"
done
set_env NETPULSE_AGENT_IMAGE "ghcr.io/$OWNER/netpulse-agent:$VERSION"

# ---------------------------------------------------------------------------
# Built-in measurement node (service agent of compose.yml, see
# docs/operations/deployment.md). On unless NETPULSE_LOCAL_NODE=0, here or in
# .env. Its image is NETPULSE_AGENT_IMAGE above, the same version as the
# server. The enrollment token is generated once and kept like the other
# secrets; the server stores its hash at start. A missing token is simply
# generated anew, also on an existing installation: the server then revokes
# the previous one, and an enrolled node keeps working with its key.
LOCAL_NODE="${NETPULSE_LOCAL_NODE:-$(get_env NETPULSE_LOCAL_NODE)}"
case "$LOCAL_NODE" in 0|false|no|off) LOCAL_NODE=0 ;; *) LOCAL_NODE=1 ;; esac
set_env NETPULSE_LOCAL_NODE "$LOCAL_NODE"
[ -n "$(get_env NETPULSE_LOCAL_NODE_TOKEN)" ] || set_env NETPULSE_LOCAL_NODE_TOKEN "$(openssl rand -hex 32)"
# End of the built-in measurement node.
# ---------------------------------------------------------------------------

# Values with a comment after them are a frequent mistake in hand edited files.
if grep -Eq '^[A-Z_]+=[^#'"'"'"]*[[:space:]]#' "$ENV_FILE"; then
  warn "Some lines in .env have a comment after the value. Put comments on their own line:" "In .env stehen Kommentare hinter Werten. Kommentare gehören in eine eigene Zeile:"
  grep -En '^[A-Z_]+=[^#'"'"'"]*[[:space:]]#' "$ENV_FILE" | sed 's/=.*/=.../' >&2
fi
ok "$ENV_FILE" "$ENV_FILE"

# ClickHouse backup disk (docs/operations/backup-restore.md).
mkdir -p "$DIR/infrastructure/docker/clickhouse"
if [ ! -f "$DIR/infrastructure/docker/clickhouse/backup_disk.xml" ]; then
  cat >"$DIR/infrastructure/docker/clickhouse/backup_disk.xml" <<'EOF'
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
EOF
fi
if [ ! -f "$DIR/infrastructure/docker/compose.backup.yml" ]; then
  cat >"$DIR/infrastructure/docker/compose.backup.yml" <<'EOF'
services:
  clickhouse:
    volumes:
      - ./clickhouse/backup_disk.xml:/etc/clickhouse-server/config.d/backup_disk.xml:ro
EOF
fi

# Host updater (infrastructure/updater). The server may write an update
# request into request/, owned by its user (65532 in the image); everything
# the updater reports is in state/, which the server only reads.
UPDATER_HOST_DIR="${NETPULSE_UPDATER_HOST_DIR:-$(get_env NETPULSE_UPDATER_HOST_DIR)}"
UPDATER_HOST_DIR="${UPDATER_HOST_DIR:-/var/lib/netpulse-updater}"
SYSTEMD_DIR="${NETPULSE_SYSTEMD_DIR:-/etc/systemd/system}"
UPDATER_UNITS="netpulse-updater.service netpulse-updater.path netpulse-updater-check.service netpulse-updater-check.timer"
have_systemd() { command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; }
if [ -f "$DIR/infrastructure/updater/netpulse-updater.sh" ] && [ -f "$DIR/infrastructure/docker/compose.updater.yml" ]; then
  case "$WANT_UPDATER" in
    on) UPDATER=1 ;;
    auto) if have_systemd && command -v flock >/dev/null 2>&1; then UPDATER=1; fi ;;
  esac
fi
if [ "$UPDATER" = 1 ]; then
  for p in "$DIR" "$UPDATER_HOST_DIR" "$BIN_DIR" "$SYSTEMD_DIR"; do
    grep -Eqx '/[A-Za-z0-9._/-]*' <<<"$p" || die "Path with unusual characters: $p" "Pfad mit ungewöhnlichen Zeichen: $p"
  done
  mkdir -p "$UPDATER_HOST_DIR/state" "$UPDATER_HOST_DIR/request" "$UPDATER_HOST_DIR/work" "$SYSTEMD_DIR" "$BIN_DIR"
  chown root:root "$UPDATER_HOST_DIR" "$UPDATER_HOST_DIR/state" "$UPDATER_HOST_DIR/work" 2>/dev/null || true
  chmod 755 "$UPDATER_HOST_DIR" "$UPDATER_HOST_DIR/state"
  chmod 700 "$UPDATER_HOST_DIR/work" "$UPDATER_HOST_DIR/request"
  chown 65532:65532 "$UPDATER_HOST_DIR/request"
  # Through a new file and a rename: the updater may be running this script.
  tmp="$(mktemp "$BIN_DIR/.netpulse-updater.XXXXXX")"
  cp "$DIR/infrastructure/updater/netpulse-updater.sh" "$tmp"
  chmod 755 "$tmp"
  mv -f "$tmp" "$BIN_DIR/netpulse-updater"
  for u in $UPDATER_UNITS; do
    sed -e "s#@NETPULSE_DIR@#$DIR#g" -e "s#@UPDATER_HOST_DIR@#$UPDATER_HOST_DIR#g" -e "s#@BIN_DIR@#$BIN_DIR#g" \
      "$DIR/infrastructure/updater/$u" >"$SYSTEMD_DIR/.$u.tmp"
    chmod 644 "$SYSTEMD_DIR/.$u.tmp"
    mv -f "$SYSTEMD_DIR/.$u.tmp" "$SYSTEMD_DIR/$u"
  done
  set_env NETPULSE_UPDATER_HOST_DIR "$UPDATER_HOST_DIR"
  if have_systemd; then
    systemctl daemon-reload
    systemctl enable --now netpulse-updater.path netpulse-updater-check.timer >/dev/null 2>&1 ||
      warn "systemctl could not enable the host updater." "systemctl konnte den Host-Updater nicht aktivieren."
  fi
  ok "Host updater: updates from the operations center (netpulse-updater, $UPDATER_HOST_DIR)" "Host-Updater: Updates aus dem Operations Center (netpulse-updater, $UPDATER_HOST_DIR)"
elif [ "$WANT_UPDATER" = off ] && [ -f "$SYSTEMD_DIR/netpulse-updater.path" ]; then
  if have_systemd; then systemctl disable --now netpulse-updater.path netpulse-updater-check.timer >/dev/null 2>&1 || true; fi
  ok "Host updater switched off" "Host-Updater abgeschaltet"
elif [ "$WANT_UPDATER" != off ]; then
  warn "No systemd here: the host updater is not installed. Update with this script." "Kein systemd: Der Host-Updater wird nicht eingerichtet. Updates mit diesem Skript."
fi

# The command "netpulse" runs docker compose with the right files.
if [ -w "$BIN_DIR" ]; then
  compose_line="$(compose_files | tr '\n' ' ')"
  cat >"$BIN_DIR/netpulse" <<EOF
#!/bin/sh
# NetPulse: docker compose for $DIR. Examples: netpulse ps, netpulse logs server
cd "$DIR" || exit 1
exec docker compose --env-file .env ${compose_line}"\$@"
EOF
  chmod 755 "$BIN_DIR/netpulse"
  ok "Command: netpulse ps | netpulse logs server | netpulse restart" "Befehl: netpulse ps | netpulse logs server | netpulse restart"
fi

dc config --quiet || die "docker compose rejects the configuration (see above)." "docker compose lehnt die Konfiguration ab (siehe oben)."

if [ "$START" = 0 ]; then
  ok "Configuration written. Start with: netpulse up -d" "Konfiguration geschrieben. Start mit: netpulse up -d"
  exit 0
fi

# ---------------------------------------------------------------------------
step "Loading images" "Images laden"

pull_log="$(mktemp)"
trap 'rm -f "$pull_log"' EXIT
if ! dc pull --quiet >"$pull_log" 2>&1; then
  if grep -Eqi 'denied|unauthorized|authentication required|403' "$pull_log"; then
    msg "The images are private. Docker needs a GitHub token (classic) with the scope read:packages." "Die Images sind privat. Docker braucht einen GitHub-Token (classic) mit dem Recht read:packages."
    GHCR="${GHCR_TOKEN:-}"
    ask GHCR "Token for ghcr.io (input hidden)" "Token für ghcr.io (Eingabe unsichtbar)" "" secret
    printf '%s' "$GHCR" | docker login ghcr.io -u "$OWNER" --password-stdin >/dev/null || die "Login at ghcr.io failed. Check the token and its scope read:packages." "Anmeldung bei ghcr.io fehlgeschlagen. Prüfe den Token und das Recht read:packages."
    dc pull --quiet || die "Loading the images failed." "Laden der Images fehlgeschlagen."
  else
    cat "$pull_log" >&2
    die "Loading the images failed." "Laden der Images fehlgeschlagen."
  fi
fi
ok "Images $VERSION loaded" "Images $VERSION geladen"

# ---------------------------------------------------------------------------
step "Starting" "Starten"

for k in NETPULSE_HTTP_BIND NETPULSE_WEB_BIND NETPULSE_ADMIN_BIND; do
  port="$(cur_port "$k" "")"
  [ -n "$port" ] || continue
  if port_taken "$port"; then
    die "Port $port ($k) is used by another program on this host. Run the script with --reconfigure: it picks free ports." "Port $port ($k) ist auf diesem Host schon belegt. Starte das Skript mit --reconfigure: Es wählt dann freie Ports."
  fi
done

up_log="$(mktemp)"
trap 'rm -f "$pull_log" "$up_log"' EXIT
dc up -d --remove-orphans >"$up_log" 2>&1 || true

# state SERVICE: "running healthy", "exited", "restarting", ...
state() {
  local id; id="$(dc ps -a -q "$1" 2>/dev/null | head -n 1)"
  [ -n "$id" ] || { echo missing; return; }
  docker inspect -f '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$id"
}
show_failure() {
  echo >&2
  # Errors of docker itself (a port that cannot be bound, a missing image)
  # leave the container unstarted and appear only in the output of "up".
  if grep -Eqi 'error|failed|cannot|denied' "$up_log"; then
    msg "docker compose up reported:" "docker compose up meldete:" >&2
    grep -Ei 'error|failed|cannot|denied' "$up_log" | awk '!seen[$0]++' | tail -n 15 >&2
    echo >&2
  fi
  msg "Last lines of the log of $1:" "Letzte Zeilen aus dem Log von $1:" >&2
  dc logs --no-color --tail 60 "$1" 2>&1 | awk '!seen[$0]++' >&2 || true
  echo >&2
  die "$1 does not start. The cause is in the log above. Most often a value in $ENV_FILE: the server names it. Fix it and run the script again." "$1 startet nicht. Die Ursache steht im Log oben. Meist ist es ein Wert in $ENV_FILE, den der Server dort nennt. Korrigieren und das Skript erneut starten."
}
wait_healthy() {
  local svc=$1 i s
  for i in $(seq 1 90); do
    s="$(state "$svc")"
    case "$s" in
      "running healthy") return 0 ;;
      *unhealthy*|exited*|dead*|created*|missing) [ "$i" -gt 5 ] && show_failure "$svc" ;;
      restarting*) show_failure "$svc" ;;
    esac
    sleep 2
  done
  show_failure "$svc"
}

for svc in postgres clickhouse nats server; do
  wait_healthy "$svc"
  ok "$svc" "$svc"
done
dc up -d >"$up_log" 2>&1 || true
for svc in web admin; do
  wait_healthy "$svc"
  ok "$svc" "$svc"
done

# Requests that reach the server through the web or admin container come
# from the network of the stack. Trusting it lets the server read the client
# address those containers pass on in X-Forwarded-For.
trusted="$(get_env NETPULSE_TRUSTED_PROXIES)"
trusted_before=$trusted
for subnet in $(docker network inspect netpulse_default -f '{{range .IPAM.Config}}{{.Subnet}} {{end}}' 2>/dev/null || true); do
  case ",$trusted," in *",$subnet,"*) ;; *) trusted="${trusted:+$trusted,}$subnet" ;; esac
done
if [ "$trusted" != "$trusted_before" ]; then
  set_env NETPULSE_TRUSTED_PROXIES "$trusted"
  dc up -d server web admin >"$up_log" 2>&1 || true
  for svc in server web admin; do wait_healthy "$svc"; done
  ok "Trusted proxies: $trusted" "Vertrauenswürdige Proxys: $trusted"
fi

http_bind="$(get_env NETPULSE_HTTP_BIND)"; http_bind="${http_bind:-127.0.0.1:8080}"
case "$http_bind" in 0.0.0.0:*) http_bind="127.0.0.1:${http_bind##*:}" ;; esac
if curl -fsS --max-time 10 "http://$http_bind/readyz" >/dev/null 2>&1; then
  ok "Server ready (http://$http_bind/readyz)" "Server bereit (http://$http_bind/readyz)"
else
  warn "http://$http_bind/readyz does not answer yet. Check with: netpulse logs server" "http://$http_bind/readyz antwortet noch nicht. Prüfen mit: netpulse logs server"
fi

# ---------------------------------------------------------------------------
# Built-in measurement node: wait until it is enrolled (see the block next to
# NETPULSE_AGENT_IMAGE above). A node that does not come up is reported; it
# does not stop the installation.
step "Built-in measurement node" "Eingebauter Messknoten"
if [ "$(get_env NETPULSE_LOCAL_NODE)" = 0 ]; then
  ok "Off (NETPULSE_LOCAL_NODE=0 in $ENV_FILE)" "Aus (NETPULSE_LOCAL_NODE=0 in $ENV_FILE)"
else
  local_node_status=
  for _ in $(seq 1 45); do
    local_node_status="$(dc exec -T agent /netpulse-agent status --json 2>/dev/null </dev/null || true)"
    grep -Eq '"enrolled": *true' <<<"$local_node_status" && break
    case "$(state agent)" in exited*|dead*|restarting*|missing) break ;; esac
    sleep 2
  done
  local_node_name="$(sed -n 's/^ *"name": *"\([^"]*\)".*/\1/p' <<<"$local_node_status" | head -n 1)"
  if grep -Eq '"mode": *"revoked"' <<<"$local_node_status"; then
    warn "The built-in node $local_node_name was revoked or retired in the operations center and stays idle. See docs/operations/deployment.md, section \"Built-in node\"." "Der eingebaute Knoten $local_node_name wurde im Operations Center gesperrt oder stillgelegt und bleibt untätig. Siehe docs/operations/deployment.md, Abschnitt \"Built-in node\"."
  elif grep -Eq '"enrolled": *true' <<<"$local_node_status"; then
    ok "Enrolled as $local_node_name. It measures from this host and talks to the server inside the stack." "Angemeldet als $local_node_name. Er misst von diesem Host aus und spricht innerhalb des Stacks mit dem Server."
  else
    warn "The built-in node has not enrolled yet. Check with: netpulse logs agent" "Der eingebaute Knoten ist noch nicht angemeldet. Prüfen mit: netpulse logs agent"
  fi
  msg "To switch it off: NETPULSE_LOCAL_NODE=0 in $ENV_FILE, then: netpulse up -d" "Abschalten: NETPULSE_LOCAL_NODE=0 in $ENV_FILE, danach: netpulse up -d"
fi
# End of the built-in measurement node.
# ---------------------------------------------------------------------------

# ---------------------------------------------------------------------------
PUB="$(get_env NETPULSE_PUBLIC_URL)"; ADM="$(get_env NETPULSE_ADMIN_URL)"; AGT="$(get_env NETPULSE_AGENT_URL)"
PUB="${PUB#https://}"; ADM="${ADM#https://}"; AGT="${AGT#https://}"
HB="$(get_env NETPULSE_HTTP_BIND)"; WB="$(get_env NETPULSE_WEB_BIND)"; AB="$(get_env NETPULSE_ADMIN_BIND)"
HB="${HB:-127.0.0.1:8080}"; WB="${WB:-127.0.0.1:3000}"; AB="${AB:-127.0.0.1:3001}"

step "Reverse proxy" "Reverse Proxy"
msg "Point the three DNS names at the proxy and route them like this (TLS ends at the proxy):" "Die drei DNS-Namen auf den Proxy zeigen lassen und so weiterleiten (TLS endet am Proxy):"
printf '\n  %-34s %-44s -> http://%s\n' "$PUB" "/api/v1/... /install/..." "$HB"
printf '  %-34s %-44s -> http://%s\n' "" "$(msg "everything else" "alles andere")" "$WB"
printf '  %-34s %-44s -> http://%s\n' "$ADM" "/api/..." "$HB"
printf '  %-34s %-44s -> http://%s\n' "" "$(msg "everything else" "alles andere")" "$AB"
printf '  %-34s %-44s -> http://%s\n' "$AGT" "/agent/... /install.sh /install.ps1 /install/..." "$HB"
printf '  %-34s %-44s -> %s\n\n' "" "$(msg "everything else" "alles andere")" "404"
msg "The proxy must: keep paths unchanged, not buffer text/event-stream (timeouts of 1 hour), allow uploads of 4 MiB, set X-Forwarded-For and X-Forwarded-Proto, set HSTS. /healthz, /readyz and /metrics stay internal." "Der Proxy muss: Pfade unverändert lassen, text/event-stream nicht puffern (Timeouts 1 Stunde), Uploads bis 4 MiB erlauben, X-Forwarded-For und X-Forwarded-Proto setzen, HSTS setzen. /healthz, /readyz und /metrics bleiben intern."
case "$HB" in 127.0.0.1:*) ;; *)
  msg "Ports 8080, 3000 and 3001 listen on ${HB%:*}. Allow them in the firewall for the proxy only." "Die Ports 8080, 3000 und 3001 lauschen auf ${HB%:*}. In der Firewall nur für den Proxy freigeben." ;;
esac

step "Done" "Fertig"
admin_line="$(dc logs --no-color server 2>/dev/null | grep -o '"email":"[^"]*","one_time_password":"[^"]*"' | tail -n 1 || true)"
if [ -n "$admin_line" ]; then
  email="$(printf '%s' "$admin_line" | sed -E 's/.*"email":"([^"]*)".*/\1/')"
  otp="$(printf '%s' "$admin_line" | sed -E 's/.*"one_time_password":"([^"]*)".*/\1/')"
  msg "First sign-in at https://$ADM" "Erste Anmeldung auf https://$ADM"
  printf '  %s: %s\n  %s: %s%s%s\n' "$(msg "Email" "E-Mail")" "$email" "$(msg "One-time password" "Einmal-Passwort")" "$B" "$otp" "$N"
  msg "It is valid until you set your own password. Then /setup asks for a second factor." "Es gilt, bis du ein eigenes Passwort setzt. Danach fragt /setup nach dem zweiten Faktor."
else
  msg "The administrator account exists already. Sign in at https://$ADM" "Das Administratorkonto existiert schon. Anmeldung auf https://$ADM"
fi
if [ "${NEW_SECRET:-0}" = 1 ]; then
  echo
  warn "Copy NETPULSE_SECRET_KEY from $ENV_FILE into your password manager now. Without it no backup can be restored." "Kopiere NETPULSE_SECRET_KEY aus $ENV_FILE jetzt in deinen Passwortmanager. Ohne ihn lässt sich kein Backup wiederherstellen."
fi
echo
if [ "$UPDATER" = 1 ]; then
  if have_systemd; then systemctl start --no-block netpulse-updater-check.service >/dev/null 2>&1 || true; fi
  msg "Updates: operations center, page Update. Or run this script again." "Updates: im Operations Center auf der Seite Update. Oder dieses Skript erneut ausführen."
else
  msg "Update later: run this script again." "Später aktualisieren: dieses Skript erneut ausführen."
fi
