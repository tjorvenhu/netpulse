---
title: "Entwicklungsumgebung NetPulse: Go-Pfad, Docker-Datenbanken, Ports, Testisolation"
summary: "Wo Go liegt, welche Docker-Dienste für Entwicklung und Tests laufen und wie Tests sich isolieren. Vor jedem Build oder Test lesen."
tags: ["setup","tests","docker","go"]
updated: "2026-12-03T21:52:12.130Z"
---

## Werkzeuge

- **Go 1.27.4** liegt unter `C:\Users\tjorven\sdk\go\bin` (ohne Admin-Rechte als ZIP entpackt, nicht im PATH). In Git Bash vor jedem Go-Befehl: `export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"`.
- Node 24, pnpm 11. Nie npm oder yarn.
- Docker Desktop muss laufen (`C:\Program Files\Docker\Docker\Docker Desktop.exe`).

## Gemeinsame Entwicklungsdatenbanken

Start: `docker compose -p netpulse-dev -f infrastructure/docker/compose.dev.yml up -d`

| Dienst | Adresse | Zugang |
|---|---|---|
| PostgreSQL 18 | `127.0.0.1:55432` | `netpulse` / `netpulse-dev` |
| ClickHouse 26.8 | HTTP `127.0.0.1:58123`, nativ `127.0.0.1:59000` | `netpulse` / `netpulse-dev` |
| NATS 2.15 JetStream | `127.0.0.1:54222` | ohne Anmeldung |

Die FORGE-Testdatenbank (Port 54355) wird nicht verwendet, weil das Projekt zusätzlich ClickHouse und NATS braucht.

## Testisolation

Integrationstests holen sich über `backend/internal/testdb` eine eigene Wegwerf-Datenbank (`np_test_<zufall>`) in PostgreSQL und ClickHouse und einen eigenen NATS-Präfix. Ohne erreichbare Server überspringen sie sich (`t.Skip`). Tests mit echten Zielen im Internet laufen nur mit `NETPULSE_TEST_INTERNET=1`.

## Stolperfallen

- `docker exec` in Git Bash immer mit `</dev/null`, sonst hängt der Aufruf an der offenen Eingabe.
- ClickHouse-Migrationen: Der eigene Migrator trennt Anweisungen an Zeilen, die mit `;` enden. Ein `;` darf sonst nirgends in der Datei stehen, auch nicht in Kommentaren am Zeilenende.
- Rollup-Tabellen (`agg_1m` usw.) sind AggregatingMergeTree mit Nullable-Eingaben: fehlende Latenz wird übersprungen, nie als 0 gezählt. Abfragen mit `countMerge`, `quantilesTDigestMerge(...)`.
- Linux-spezifischer Agent-Code (ICMP, Raw Sockets) wird im Container getestet: `MSYS_NO_PATHCONV=1 docker run --rm -v "$(pwd -W):/src" -w /src/agent golang:1.27 go test ./...`.

## Verträge

Agent-Protokoll `protocol/`, Schemata `backend/migrations/`, HTTP-API `packages/api-client/src/types.ts` und `docs/api/contract.md`, Design `packages/ui/src/tokens.css` und `docs/design/concept.md`. Projektregeln stehen in `CLAUDE.md` im Repository.
