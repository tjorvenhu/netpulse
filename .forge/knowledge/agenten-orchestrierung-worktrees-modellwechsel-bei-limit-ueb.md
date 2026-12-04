---
title: "Agenten-Orchestrierung: Worktrees, Modellwechsel bei Limit, Übergabe-Protokolle"
summary: "Wie parallele Unteragenten in Worktrees fortgesetzt werden, wenn das Modell-Limit greift, und welche Stolperfallen es bei Worktrees gibt."
tags: ["orchestrierung","stolperfalle","worktree","agenten"]
updated: "2026-12-04T05:42:18.654Z"
---

## Stolperfallen

- **Worktree-Basis:** Agent-Worktrees (`isolation: worktree`) starten bei `main`, nicht beim aktuellen Arbeitsbranch (`build/v1`). Neue Agenten müssen zuerst `git merge --ff-only build/v1` auf ihrem Branch ausführen. Sonst fehlt ihnen das Fundament.
- **`cd` in Bash ändert das Arbeitsverzeichnis:** Ein `cd` in einen Worktree macht ihn zum primären Arbeitsverzeichnis der Hauptsitzung. Für Lesezugriffe immer absolute Pfade oder `git -C <worktree>` nehmen, nie `cd`.
- **Wiederaufnahme nach Limit:** Ein per SendMessage fortgesetzter Agent läuft mit seinem ursprünglichen Modell weiter. Ist dessen Limit erreicht, scheitert er sofort wieder mit 429, auch wenn die Hauptsitzung inzwischen ein anderes Modell nutzt.

## Fortsetzung mit einem anderen Modell (erprobt am 2026-12-04)

1. Übergabe-Protokoll erzeugen: Die Transkripte der Unteragenten liegen unter `~/.claude/projects/<projekt>/<session-id>/subagents/agent-<id>.jsonl`. Daraus extrahiert ein Python-Skript:
   - den ursprünglichen Auftrag (erste Nutzernachricht),
   - weitere Nachrichten an den Agenten,
   - seine Textnotizen,
   - die letzten 60 Werkzeugaufrufe.

   Ablage als `C:\Users\tjorven\Documents\Coding\netpulse-handover\<id>.md`, außerhalb des Repos.
2. Neuen Agenten mit `model: "opus"` starten, **ohne** `isolation`. Er arbeitet mit absoluten Pfaden im bestehenden Worktree und auf dessen Branch weiter.
3. Der Auftrag enthält:
   - Pfad des Übergabe-Protokolls,
   - den uncommitteten Stand,
   - die letzte Notiz des Vorgängers,
   - die Anweisung, `build/v1` in den eigenen Branch zu mergen und das eigene Paket in `backend/cmd/netpulse-server/modules.go` zu verdrahten,
   - die Commit-Regeln.

Die Transkripte in `tasks/<id>.output` nicht mit der Shell lesen: Sie sind sehr groß und sprengen den Kontext.
