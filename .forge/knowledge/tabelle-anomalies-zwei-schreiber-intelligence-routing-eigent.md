---
title: "Tabelle anomalies: zwei Schreiber (Intelligence, Routing), Eigentum über details.family"
summary: "Wer offene Anomalien liest, schließt oder übernimmt, muss nach Schreiber filtern; sonst schließt eine Komponente die Zeilen der anderen."
tags: ["go","stolperfalle","intelligence","routing"]
updated: "2026-12-04T06:41:10.746Z"
---

In PostgreSQL `anomalies` schreiben zwei Komponenten mit teils gleichen `kind`-Werten (`bgp_origin_change`, `rpki_invalid`, `bgp_leak_suspected`, `bgp_mass_withdrawal`):

- **Intelligence-Engine** (`backend/internal/intelligence`): setzt immer `details.family` (latency, routing, external, path, dropout, platform …). Fingerprint `family|scope_type|scope_id|dimension`.
- **Routing-Observatorium** (`backend/internal/routing/sink.go`): setzt nie `details.family`. Fingerprint `<anomaly_kind>|<prefix>|<asn>`.

Regel: Jede Seite liest, schließt und übernimmt nur ihre eigenen offenen Zeilen.
- `intelligence/queries.go` `loadOpenAnomalies`: `WHERE status = 'open' AND details ? 'family'`
- `routing/sink.go` `loadOpenFindings`: `... AND NOT details ? 'family'`

Warum: Ohne Filter hat die Intelligence-Engine Routing-Anomalien beim nächsten Lauf als `no_data` geschlossen und deren Details durch ihr eigenes Struct ersetzt (Zusatzschlüssel wie `summary`, `as_path` gingen verloren). Die Routing-Komponente hätte beim Neustart gleichnamige Intelligence-Zeilen übernommen und später geschlossen. Regressionstests: `intelligence/engine_db_test.go` TestForeignAnomaliesAreLeftAlone, `routing/adopt_db_test.go`.

Die Incident-Korrelation (`backend/internal/incidents`) liest alle offenen Zeilen, wertet aber nur die mit Familie aus (Switch auf `Details.Family`). Ein neuer Schreiber in `anomalies` muss entscheiden, ob er eine Familie setzt (dann verwaltet ihn die Intelligence-Engine) oder nicht (dann muss er seine Zeilen selbst schließen).
