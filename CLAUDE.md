# NetPulse

Globale Plattform zur Beobachtung des Internets: verteilte Mess-Agents, Controller, Scheduler,
Ingestion, Incident-Erkennung, öffentliche Website mit Globus, Operations Center.

Verbindlich vor jeder Arbeit lesen: `docs/architecture/overview.md`. Verträge:

| Vertrag | Ort | Regel |
|---|---|---|
| Agent ↔ Controller | `protocol/` (Go) | nur additive Änderungen |
| PostgreSQL-Schema | `backend/migrations/postgres/` | bestehende Dateien nie ändern, neue Nummer anlegen |
| ClickHouse-Schema | `backend/migrations/clickhouse/` | wie oben. Jede Anweisung endet mit `;` am Zeilenende, sonst nirgends ein `;` |
| HTTP-API (public, admin) | `packages/api-client/src/types.ts`, `docs/api/contract.md` | Backend hält sich an die Typen, Erweiterungen additiv |
| Design-Tokens | `packages/ui/src/tokens.css`, `docs/design/concept.md` | keine Hex-Literale außerhalb der Tokens |

Wer einen Vertrag erweitern muss, tut das additiv und nennt es im Abschlussbericht.

## Werkzeuge auf diesem Rechner (Windows 11, Git Bash)

- **Go 1.27** liegt unter `C:\Users\tjorven\sdk\go\bin` und ist nicht im PATH.
  In jedem Bash-Aufruf zuerst: `export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"`.
- **pnpm** (nie npm oder yarn, `pnpm dlx` statt `npx`). Node 24.
- **Docker Desktop** läuft. Gemeinsame Entwicklungsdatenbanken (laufen bereits, nicht stoppen,
  nicht neu erstellen, keine Volumes löschen):

  | Dienst | Adresse | Zugang |
  |---|---|---|
  | PostgreSQL 18 | `127.0.0.1:55432` | `netpulse` / `netpulse-dev`, DB `netpulse` |
  | ClickHouse 26.8 | HTTP `127.0.0.1:58123`, nativ `127.0.0.1:59000` | `netpulse` / `netpulse-dev`, DB `netpulse` |
  | NATS 2.15 JetStream | `127.0.0.1:54222` | ohne Anmeldung |

  Mehrere Agenten arbeiten gleichzeitig mit diesen Servern. Deshalb gilt: **Integrationstests
  legen eine eigene Wegwerf-Datenbank an** (`np_test_<zufall>` in PostgreSQL und ClickHouse,
  eigener Stream- und Subject-Präfix in NATS) und löschen sie am Ende. Nie in der Datenbank
  `netpulse` testen. Tests ohne erreichbare Datenbank überspringen sich selbst (`t.Skip`), sie
  schlagen nicht fehl. Umgebungsvariablen für Tests:
  `NETPULSE_TEST_POSTGRES_URL=postgres://netpulse:netpulse-dev@127.0.0.1:55432/postgres?sslmode=disable`,
  `NETPULSE_TEST_CLICKHOUSE_ADDR=127.0.0.1:59000` (Benutzer und Passwort wie oben),
  `NETPULSE_TEST_NATS_URL=nats://127.0.0.1:54222`. Diese Werte sind die Vorgabe, wenn die
  Variablen fehlen.
- Eigene Server in Tests und zum Ausprobieren nur auf zufälligen freien Ports starten
  (`:0`, `httptest`), nie auf festen Ports. Feste Ports sind vergeben: 8080 Server,
  3000 Web, 3001 Admin.
- Linux-spezifischen Go-Code (Raw Sockets, Capabilities) in einem Container testen:
  `docker run --rm -v "$(pwd -W):/src" -w /src/agent golang:1.27 go test ./...`
  (unter Git Bash `MSYS_NO_PATHCONV=1` voranstellen).
- `docker exec` in Git Bash immer mit `</dev/null`, wenn keine Eingabe gebraucht wird, sonst
  hängt der Aufruf.

## Go

- Module: `github.com/tjorvenhu/netpulse/{protocol,agent,backend}`, verbunden über `go.work` und
  `replace`. Go 1.27, kein cgo (`CGO_ENABLED=0`).
- Standardbibliothek zuerst. Router: `net/http` mit Methodenmustern. Logging: `log/slog` (JSON).
  PostgreSQL: `pgx/v5` mit `pgxpool`, SQL von Hand, keine ORM. ClickHouse: `clickhouse-go/v2`
  (nativ). NATS: `nats.go` mit `jetstream`. Neue Abhängigkeiten nur mit Grund.
- Pakete unter `internal/`. Jedes Paket bekommt seine Abhängigkeiten über eine `Deps`-Struktur
  im Konstruktor (Pool, ClickHouse-Verbindung, Logger, Uhr), keine globalen Variablen.
  `context.Context` als erstes Argument. Fehler mit `%w` einpacken.
- Zeit über eine injizierbare Uhr, damit Tests nicht schlafen müssen.
- IDs: UUIDv7 (`github.com/google/uuid`, `uuid.NewV7`).
- Tests: tabellengetrieben, `go test ./...` muss ohne Netz ins Internet laufen. Tests, die echte
  Ziele im Internet brauchen, hängen an der Umgebungsvariable `NETPULSE_TEST_INTERNET=1`.
- Vor dem Abschluss: `gofmt -l .` leer, `go vet ./...` sauber, `go test ./...` grün.

## Sicherheit (nicht verhandelbar)

- Agent: keine Shell, kein Nachladen von Code, keine frei wählbaren Befehle. Jede Zieladresse
  läuft zum Verbindungszeitpunkt durch `agent/internal/netguard` (auch nach DNS-Auflösung und bei
  jedem Redirect). Portlisten aus `protocol.AllowedPorts`.
- Controller: keine globalen Agent-Geheimnisse. Öffentliche Antworten enthalten nie IP-Adressen,
  Hostnamen, genaue Koordinaten oder Besitzer von Community-Nodes.
- Keine Geheimnisse im Repository. Konfiguration über `NETPULSE_*`-Variablen.
- Keine erfundenen Zahlen. Beispieldaten nur im ausdrücklich gekennzeichneten Demo-Modus.

## Frontend

- pnpm-Workspace. Next.js 16 (App Router), React 19, TypeScript strict. Kein Tailwind, kein
  CSS-in-JS: CSS Modules plus Tokens aus `packages/ui/src/tokens.css`.
- **Erst `packages/ui` lesen, dann bauen.** Keine rohen `<select>`, kein `confirm()`, kein
  `alert()`. Fehlt ein Baustein, den beide Apps brauchen, kommt er in `packages/ui`.
- Icons: `lucide-react`. Keine Emoji in der UI.
- Sprache: Die Plattform ist international. Jede sichtbare Zeichenkette läuft über das
  Wörterbuch (`messages/en/*.ts`, `messages/de/*.ts`, typgeprüft, Deutsch muss vollständig
  sein). Vorgabe Englisch, Deutsch wählbar. Code-Bezeichner Englisch.
- Texte: kurze, konkrete Sätze. Keine Metaphern als Einstieg. Keine Gedankenstriche (weder
  Geviert noch Halbgeviert), stattdessen Punkt, Doppelpunkt oder Komma. Keine Behauptungen über
  Dinge, die es nicht gibt.
- Zustände nie nur über Farbe: immer Form oder Text dazu. `prefers-reduced-motion` beachten.
- Daten kommen über `packages/api-client`. Fehlende Werte (`null`) werden als „keine Daten"
  gezeigt, nie als 0.
- Kompression macht der Reverse Proxy, nicht Next.

## Befehle

```bash
export PATH="/c/Users/tjorven/sdk/go/bin:$PATH"
(cd backend && go test ./...)          # Backend
(cd agent && go test ./...)            # Agent
pnpm install                           # einmal im Wurzelverzeichnis
pnpm --filter @netpulse/web dev        # Website, Port 3000
pnpm --filter @netpulse/admin dev      # Operations Center, Port 3001
pnpm -r typecheck && pnpm -r lint && pnpm -r test
docker compose -p netpulse-dev -f infrastructure/docker/compose.dev.yml up -d   # Datenbanken
```

## Arbeiten in parallelen Worktrees

Mehrere Agenten arbeiten gleichzeitig in eigenen Git-Worktrees. Jeder bleibt in den Verzeichnissen
seines Auftrags, committet auf seinem Branch (kleine, sprechende Commits, Deutsch oder Englisch)
und fasst am Ende zusammen: was fertig und getestet ist, was offen ist, welche Verträge er
erweitert hat. Nicht pushen. Keine Dateien außerhalb des eigenen Bereichs ändern, außer der
Auftrag erlaubt es.
