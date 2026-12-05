---
title: "Release und Produktion: Signierschlüssel, GitHub-Environment release, öffentliches Repo, Domain netpulse.huether.tech"
summary: "Wie der Agent-Release eingerichtet ist (Schlüssel, Environment, Tag, Veröffentlichung, Prüfung), wie die Produktion läuft (Updater, Platte, RAM) und welche Stolperfallen es gab (Tag-Push, ghcr-Pakete, Installer-Version, NATS-Platz, ClickHouse-Speicher)."
tags: ["setup","docker","stolperfalle","release"]
updated: "2026-12-05T01:36:46.982Z"
---

# Release und Produktion

## Release-Ablauf

- Arbeitsbranch `build/v1` (wird gepusht), `main` bleibt unverändert. Tag `vX.Y.Z` pushen startet Workflow „Release" (ca. 10 bis 15 min). Das Release entsteht als Entwurf: `gh release edit vX.Y.Z --repo tjorvenhu/netpulse --draft=false`.
- Prüfen: `gh release download` in ein leeres Verzeichnis, dann aus `protocol/`: `go run ./cmd/netpulse-release verify -keys <öffentlicher Schlüssel als Wert, keine Datei> -dir <dir> <dir>/release-manifest.json` (5 Zeilen `ok`), dazu `sha256sum -c SHA256SUMS`.
- Release-Schlüssel (Ed25519) außerhalb des Repos, öffentlicher Schlüssel `3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c=`, Key-ID `0c85565a3c6b6b2a`. GitHub-Environment `release`: nur Tags `v*.*.*`, Secret `NETPULSE_RELEASE_SIGNING_KEY`, keine Required Reviewers.
- Repo ist öffentlich (Agent-Installation und Selbst-Update ohne Token). ghcr-Pakete-Sichtbarkeit nur in der GitHub-Oberfläche änderbar.

## Produktion

- Docker-Host `docker-dmz`, Repo unter `/opt/netpulse`, Befehl `netpulse` = docker compose für den Stack. Domains `netpulse.huether.tech`, `admin.`, `agents.`. Reverse Proxy (HAPM/HAProxy mit CrowdSec) macht der Nutzer.
- Update: seit v1.3.0 Knopf im Operations Center (Seite „Update", Host-Updater per systemd). Der Updater fragt GitHub nur beim Booten und um 0/6/12/18 Uhr. Neue Version sofort sichtbar machen: `systemctl start netpulse-updater-check.service`. Fallback: `install-server.sh` aus `build/v1` laden und mit `--lang de` ausführen.
- Neue Agent-Version im Operations Center registrieren (Releases, URL von `release-manifest.json`), sonst liefert `/install/manifest.json` die alte.
- Mein MCP-Zugang (netpulse) ist nur lesend; Quellen schalten, Zugangsdaten setzen und Updates macht der Nutzer in der GUI.

## Stolperfallen

- **Server startet nicht: `nats: insufficient storage resources available` (10047).** NATS gibt JetStream 75 % des beim Start freien Plattenplatzes, der Server reserviert ~3 GiB für Streams. Auf docker-dmz war die Platte mit alten Images (12 GB) und Build-Cache voll. Abhilfe: `docker builder prune -af`, `docker image prune -af`, `NETPULSE_RESULTS_STREAM_MAX_MB=512` in `.env`, **`netpulse restart nats`** (rechnet nur beim Start neu), dann `netpulse up -d`.
- **Cloud-Seite „query too expensive" (400) sporadisch:** war ClickHouse-Code 241 „(total) memory limit" bei ~750 MB RAM-Grenze (ClickHouse nimmt 90 % des RAM). Seit v1.2.0 als 503 gemeldet und mit Ursache geloggt. Host auf 8 GB erhöht; nach RAM-Änderung `netpulse restart clickhouse`. Prüfen: `system.query_log` nach exception_code 158/159/241/307/396.
- **ClickHouse-Systemlogs** (text_log, trace_log ...) wuchsen ohne TTL; seit v1.2.0 `infrastructure/docker/clickhouse/system-logs.xml` (TTL, Profiling aus). Alte Tabellen heißen danach `<name>_0` und müssen von Hand gelöscht werden (deployment.md).
- **CrowdSec bannt Agent-IPs** bei 403-Serien (z. B. falscher Enrollment-Token). Ban über hapm-dmz MCP aufheben; Agent wartet seit v1.1.2 bei abgelehnter Einschreibung 15 min.
- **Erster Tag-Push hat keinen Workflow ausgelöst.** Tag remote löschen und neu pushen.
- **`install.sh` kommt vom laufenden Server**, nicht aus dem Release: Installer-Fixes wirken erst nach Server-Update.
- **Hetzner-Cloud-Server mit Root-Passwort** verlangen beim ersten Login Passwortwechsel; ohne TTY bricht ssh ab. Lösung: `expect` mit `ssh -tt`.
- **Öffentlicher Globus zeigt nur Anker mit ownership=platform** (Datenschutz). Selbst eingeschriebene eigene Server per Knoten-Aktion „Als Plattform-Knoten übernehmen" (set_ownership, v1.3.1) umstellen.
- **RIPEstat routing-status für AS13335** antwortet nicht in 90 s; seit v1.3.3 behält der Abgleich den Namen und zählt nicht als Teilfehler.
