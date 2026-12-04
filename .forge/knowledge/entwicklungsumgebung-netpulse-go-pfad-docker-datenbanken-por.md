---
title: "Entwicklungsumgebung NetPulse: Go-Pfad, Docker-Datenbanken, Ports, Testisolation"
summary: "Wo Go liegt, welche Docker-Dienste für Entwicklung und Tests laufen, wie Tests sich isolieren und welche Test-Suiten es gibt. Vor jedem Build oder Test lesen."
tags: ["setup","tests","docker","go"]
updated: "2026-12-04T15:13:37.719Z"
---

# Entwicklungsumgebung NetPulse: Go-Pfad, Docker-Datenbanken, Ports, Testisolation

## Werkzeuge

- **Go 1.27.4** liegt unter `C:\Users\tjorven\sdk\go\bin` (ohne Admin-Rechte als ZIP entpackt, nicht im PATH). In Git Bash vor jedem Go-Befehl: `export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"`.
- Node 24, pnpm 11. Nie npm oder yarn.
- Docker Desktop muss laufen (`C:\Program Files\Docker\Docker\Docker Desktop.exe`).
- Die Sitzung läuft ohne Administratorrechte: `netpulse-agent service install` (Windows-Dienst) lässt sich hier nicht testen.

## Gemeinsame Entwicklungsdatenbanken

Start: `docker compose -p netpulse-dev -f infrastructure/docker/compose.dev.yml up -d`

| Dienst | Adresse | Zugang |
|---|---|---|
| PostgreSQL 18 | `127.0.0.1:55432` | `netpulse` / `netpulse-dev` |
| ClickHouse 26.8 | HTTP `127.0.0.1:58123`, nativ `127.0.0.1:59000` | `netpulse` / `netpulse-dev` |
| NATS 2.15 JetStream | `127.0.0.1:54222` | ohne Anmeldung |

Die Container haben keine Restart-Policy. Nach einem Neustart von Docker Desktop oder des Rechners sind sie gestoppt: `docker start netpulse-dev-postgres-1 netpulse-dev-clickhouse-1 netpulse-dev-nats-1` (behält Volumes). Nie `down -v`.

Die FORGE-Testdatenbank (Port 54355) wird nicht verwendet, weil das Projekt zusätzlich ClickHouse und NATS braucht.

## Testisolation

Integrationstests holen sich über `backend/internal/testdb` eine eigene Wegwerf-Datenbank (`np_test_<zufall>`) in PostgreSQL und ClickHouse und einen eigenen NATS-Präfix. Ohne erreichbare Server überspringen sie sich (`t.Skip`). Tests mit echten Zielen im Internet laufen nur mit `NETPULSE_TEST_INTERNET=1`.

## Test-Suiten (Stand 2026-12-04)

- Go: `go test ./...` in `protocol`, `agent`, `backend`, `tests/load`, `tests/e2e` (E2E und Last nur mit eigenen Umgebungsvariablen, siehe READMEs).
- Agent unter Linux: `MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/src" -w /src/agent golang:1.27 go test ./... </dev/null`.
- Frontend: `pnpm -r typecheck && pnpm -r lint && pnpm -r test`.
- Browser (bauen die Apps selbst, Demo-Modus): `pnpm --filter @netpulse/web test:e2e`, `pnpm --filter @netpulse/admin test:e2e` (axe, Tastatur, Deutsch, feindliche Eingaben, 375 px), `pnpm test:ui` (Smoke).
- Passkeys mit echtem Server und Chromium-Authenticator: `pnpm --filter @netpulse/passkey-e2e e2e` (braucht PostgreSQL).
- Reproduzierbare Images: `.github/scripts/reproducible-images.sh` (Agent und Server bitgleich; Next.js-Images sind es absichtlich nicht: zufällige Build-ID und Server-Actions-Schlüssel).
- Die Browser-Suiten nacheinander laufen lassen, nicht parallel: sie bauen dieselben `.next`-Verzeichnisse.
- Unter Last (Go-Suite parallel) überschreiten schwere Vitest-Tests 5 s; `packages/api-client` hat deshalb `testTimeout: 30_000`.

## Stolperfallen

- `docker exec` in Git Bash immer mit `</dev/null`, sonst hängt der Aufruf an der offenen Eingabe.
- ClickHouse-Migrationen: Der eigene Migrator trennt Anweisungen an Zeilen, die mit `;` enden. Ein `;` darf sonst nirgends in der Datei stehen, auch nicht in Kommentaren am Zeilenende.
- Rollup-Tabellen (`agg_1m` usw.) sind AggregatingMergeTree mit Nullable-Eingaben: fehlende Latenz wird übersprungen, nie als 0 gezählt. Abfragen mit `countMerge`, `quantilesTDigestMerge(...)`.
- Linux-spezifischer Agent-Code (ICMP, Raw Sockets) wird im Container getestet (Befehl oben).
- Nach jedem Merge, der die API berührt: `cd backend && go test ./api -run 'TestOpenAPI|TestTypeScript' -update` und `go test ./internal/httpx/contract -update`, dann prüfen, ob sich erzeugte Dateien ändern.
- Dockerfiles der Apps: `pnpm install` läuft zuerst nur mit den `package.json`-Dateien; nach dem Kopieren der Quellen folgt ein zweites `pnpm install --offline`, sonst fehlen die Befehle von Workspace-Paketen (`netpulse-globe-assets`) und der Build bricht ab.

## Verträge

Agent-Protokoll `protocol/`, Schemata `backend/migrations/`, HTTP-API `packages/api-client/src/types.ts` und `docs/api/contract.md`, Design `packages/ui/src/tokens.css` und `docs/design/concept.md`. Projektregeln stehen in `CLAUDE.md` im Repository.
