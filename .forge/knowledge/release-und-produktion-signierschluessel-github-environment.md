---
title: "Release und Produktion: Signierschlüssel, GitHub-Environment release, öffentliches Repo, Domain netpulse.huether.tech"
summary: "Wie der Agent-Release eingerichtet ist (Schlüssel, Environment, Tag, Veröffentlichung, Prüfung), wie die Produktion läuft und welche Stolperfallen es gab (Tag-Push, ghcr-Pakete, Installer-Version auf dem Server)."
tags: ["setup","docker","stolperfalle","release"]
updated: "2026-12-04T18:22:32.809Z"
---

## Release-Ablauf

- Arbeitsbranch `build/v1` (wird gepusht), `main` bleibt unverändert. Tag `vX.Y.Z` pushen startet Workflow „Release" (ca. 15 min). Das Release entsteht als Entwurf: `gh release edit vX.Y.Z --repo tjorvenhu/netpulse --draft=false`.
- Prüfen: `gh release download` in ein leeres Verzeichnis, dann aus `protocol/`: `go run ./cmd/netpulse-release verify -keys <öffentlicher Schlüssel als Wert, keine Datei> -dir <dir> <dir>/release-manifest.json`, dazu `sha256sum -c SHA256SUMS`.
- Release-Schlüssel (Ed25519) außerhalb des Repos, öffentlicher Schlüssel `3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c=`, Key-ID `0c85565a3c6b6b2a`. GitHub-Environment `release`: nur Tags `v*.*.*`, Secret `NETPULSE_RELEASE_SIGNING_KEY`, keine Required Reviewers (würden jeden Lauf blockieren).
- Das Repo ist seit 2026-12-04 **öffentlich**, damit Agent-Installationen und Selbst-Update ohne Token laden. Die ghcr-Pakete `netpulse-{agent,server,web,admin}` waren danach noch privat: Sichtbarkeit lässt sich nur in der GitHub-Oberfläche ändern, nicht per API.

## Produktion

- Docker-Host `docker-dmz`, Repo unter `/opt/netpulse`, Installation und Update über `infrastructure/install-server.sh` (holt den neuesten Tag). Domains `netpulse.huether.tech`, `admin.`, `agents.`. Reverse Proxy macht der Nutzer.
- Neue Agent-Version erst im Operations Center registrieren (Releases, Inhalt von `release-manifest.json` einfügen), sonst liefert `/install/manifest.json` die alte Version.

## Stolperfallen

- **Erster Tag-Push hat keinen Workflow ausgelöst** (direkt nach dem ersten Push des Branches). Abhilfe: Tag remote löschen und erneut pushen.
- **`install.sh` kommt vom laufenden Server**, nicht aus dem Release. Ein Fehler im Installer-Template ist erst behoben, wenn der Server aktualisiert ist. Beispiel 1.0.2: Das Skript schrieb Token und Token-Datei, der Agent startete nicht. Behoben in 1.0.3. Auf Hosts mit altem Skript hilft `sed -i '/^NETPULSE_ENROLLMENT_TOKEN=/d' /etc/netpulse/agent.conf` und Neustart.
- **Hetzner-Cloud-Server mit Root-Passwort** verlangen beim ersten Login einen Passwortwechsel. Ohne TTY bricht ssh ab („Password change required but no TTY available"). Lösung: einmal mit `expect` und `ssh -tt` das neue Passwort setzen.
- gitleaks über den ganzen Verlauf: alle Treffer Fehlalarme (Testwerte, Einstellungsschlüssel `retention.agg_*`, GCP-Status-Fixture).
