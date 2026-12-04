---
title: "Übersetzbare Server-Texte: englischer Satz plus Schlüssel und Parameter (i18n, texts, code/params)"
summary: "Wie Sätze, die der Go-Server erzeugt (Incidents, Routing, Warnungen, Basis des Zustands), in der UI auf Deutsch erscheinen. Lesen, bevor ein neuer Servertext dazukommt."
tags: ["i18n","konvention","api","frontend"]
updated: "2026-12-04T09:32:44.181Z"
---

## Regel

Der Server schickt jeden erzeugten Satz weiter auf **Englisch** (Feld bleibt, damit RSS, Logs, alte Clients funktionieren) und **zusätzlich** additiv einen Schlüssel mit Parametern. Der Client baut den Satz aus dem Wörterbuch und fällt bei unbekanntem Schlüssel oder fehlendem Parameter auf den englischen Satz zurück. Parameter sind nur Werte (Zahlen, Namen, Präfixe, Codes, UTC-Zeiten), nie englische Satzteile.

## Drei Ausprägungen im Code

| Wo | Form | Client |
|---|---|---|
| Incident- und Routing-Sätze | `LocalizedText {key, params}` in Feldern `*_text` (`title_text`, `summary_text`, `analysis.observations_text`, ...). Schlüssel aus `backend/internal/loctext`, Golden-Dateien `backend/internal/incidents/testdata/texts.golden.json`, `backend/internal/routing/testdata/texts.golden.json` | `renderText()` / `localizeTitles()` in `packages/i18n`, Wörterbuch-Namespace `texts` (`packages/i18n/src/messages/{en,de}/texts.ts`). Ein Vitest rendert jedes Golden-Beispiel auf Englisch und vergleicht mit dem Server |
| Warnungen der Admin-Übersicht | `AdminAlert.code` + `params` (`backend/internal/adminapi/overview.go`) | `useAlertText` in `apps/admin/src/components/overview/OverviewView.tsx`, Texte unter `overview.alerts.text.<code>.{title,detail}`. Fehlt `detail` im Wörterbuch, wird das API-Detail roh gezeigt (z. B. technische Fehlermeldungen) |
| Basis des beobachteten Zustands | `observed.basis_code` + `reporting` | `observedBasis()` in `apps/web/src/lib/observed.ts` |

## Wenn ein neuer Servertext dazukommt

1. Englischen Satz behalten, Schlüssel/Code und Parameter additiv ergänzen (Vertrag `packages/api-client/src/types.ts`, `docs/api/contract.md`).
2. `cd backend && go test ./api -run 'TestOpenAPI|TestTypeScript' -update` und bei Bedarf `go test ./internal/httpx/contract -update` (neue TS-Interfaces brauchen einen Eintrag in der `registry` von `contract_test.go`).
3. Demo-Transport (`packages/api-client/src/demo/`) mit denselben Schlüsseln und denselben englischen Sätzen wie der Server.
4. en und de im Wörterbuch, deutsche Vorlagen so bauen, dass ungebeugte Bezeichnungen passen (hinter "an", "auf", "für" oder Doppelpunkt).

Vom Admin bearbeitete Texte: der Server verwirft dann die Schlüssel genau dieser Texte, damit nicht der alte generierte Satz angezeigt wird.
