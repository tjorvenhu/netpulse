---
title: "Parallele Agenten: Worktrees starten auf main, Arbeit liegt auf build/v1 (Merge-Ablauf)"
summary: "Wie Agenten-Worktrees im NetPulse-Bau aufgesetzt, zusammengeführt und aufgeräumt werden, und welche Stolperfallen dabei auftraten."
tags: ["agenten","worktree","orchestrierung","stolperfalle"]
updated: "2026-12-04T15:13:50.410Z"
---

# Parallele Agenten im NetPulse-Bau

## Branches

- Der Code liegt auf `build/v1`. `main` enthält nur den ersten Commit ("chore: Projekt angelegt") und bleibt unangetastet, es wird nicht gepusht.
- Worktrees des Agent-Werkzeugs (`isolation: worktree`) werden manchmal vom Stand von `main` angelegt statt von `build/v1`. Deshalb im Auftrag an den Agenten als ersten Schritt verlangen: `git log --oneline -1` prüfen und sonst `git reset --hard build/v1`.

## Auftrag an einen Agenten

- Feste Migrationsnummer pro Agent vergeben (PostgreSQL und ClickHouse getrennt), damit sich parallele Agenten nicht überschneiden. Belegt bis 2026-12-04: PG 0001 bis 0020, 0022, 0024; CH 0001, 0002, 0005 bis 0008, 0011. Frei: PG 0021, 0023, 0025+; CH 0003, 0004, 0009, 0010, 0012+.
- Verzeichnisbereich klar abgrenzen und nennen, welcher andere Agent woran arbeitet.

## Zusammenführen

1. `git merge --no-ff --no-edit <branch>` auf `build/v1`.
2. Konflikte entstehen fast nur in `docs/implementation-plan.md`, `docs/api/contract.md`, `docs/architecture/data-model.md`, `.github/workflows/ci.yml`, `packages/api-client/src/client.ts`, `contract-routes.ts`, `demo/index.ts`. Beide Seiten zusammenführen; bei Tabellenzeilen die neuere offene Liste nehmen.
3. Erzeugte Dateien nie von Hand auflösen: `cd backend && go test ./api -run 'TestOpenAPI|TestTypeScript' -update` und `go test ./internal/httpx/contract -update`.
4. Semantische Konflikte zeigen erst die Tests: z. B. nahm ein Test nach dem Datenrechte-Merge noch an, `DELETE /me` lösche sofort (jetzt nur mit `immediately: true`). Neue Seiten fehlen in den Routenlisten der Browsertests (`apps/*/e2e/routes.ts`).
5. Danach volle Prüfung (siehe Eintrag Entwicklungsumgebung, Abschnitt Test-Suiten).

## Aufräumen

- Fertige Worktrees: `git worktree unlock`, `git worktree remove --force`, `git branch -D`. Reste mit langen `node_modules`-Pfaden löscht nur PowerShell mit `\\?\`-Präfix: `Remove-Item -LiteralPath "\\?\C:\...\agent-<id>" -Recurse -Force`.
- Nach einem Neustart von FORGE sind laufende Agenten gestoppt, ihre Arbeit liegt (teils unkommittiert) im Worktree. Mit SendMessage an die Agent-ID fortsetzen und auf den unkommittierten Stand hinweisen.
