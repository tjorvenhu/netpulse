---
title: "Release und Produktion: Signierschlüssel, GitHub-Environment release, privates Repo, Domain netpulse.huether.tech"
summary: "Wie der Agent-Release eingerichtet ist (Schlüssel, Environment, Tag), wo die Produktions-.env liegt und welche Stolperfallen das private Repo und der erste Tag-Push hatten."
tags: ["setup","docker","stolperfalle","release"]
updated: "2026-12-04T15:41:09.441Z"
---

## Stand seit 2026-12-04

- Branch `build/v1` ist zu `origin` gepusht, `main` bleibt unverändert (faa5705). Erstes Release: Tag `v1.0.0` auf e086f1f.
- Release-Schlüssel (Ed25519) außerhalb des Repos erzeugt: `C:\Users\tjorven\netpulse-secrets\release.key` (privat; Nutzer soll ihn in den Passwortmanager legen und die Datei löschen). Öffentlicher Schlüssel `3+OVPgQTAJwizt1RSTXaUrNhmNX6uqHmLmkMud49G/c=`, Key-ID `0c85565a3c6b6b2a`. Der öffentliche Schlüssel gehört in `NETPULSE_RELEASE_KEY` auf dem Server.
- GitHub-Environment `release` per API angelegt: Deployment-Policy nur Tags `v*.*.*`, Secret `NETPULSE_RELEASE_SIGNING_KEY`. **Keine Required Reviewers**: Sie würden jeden Lauf blockieren, bis jemand freigibt. Ruleset für Tag-Schutz geht nicht: Das Repo ist privat und auf dem Free-Plan (HTTP 403 „Upgrade to GitHub Pro or make this repository public").
- Produktions-.env vorbereitet: `C:\Users\tjorven\netpulse-secrets\netpulse.env` mit Domains `netpulse.huether.tech`, `admin.netpulse.huether.tech`, `agents.netpulse.huether.tech`, erzeugten Geheimnissen und Release-Key. Offen (Nutzer): `NETPULSE_BOOTSTRAP_EMAIL`, `NETPULSE_TRUSTED_PROXIES`, SMTP. Den Reverse Proxy richtet der Nutzer selbst ein.

## Stolperfallen

- **Erster Tag-Push hat keinen Workflow ausgelöst**: Auf `main` liegen keine Workflows. Direkt nach dem ersten Push von `build/v1` war kein Workflow registriert (`gh workflow list --all` leer, keine Runs). Abhilfe: den Tag remote löschen und erneut pushen (`git push origin :refs/tags/vX && git push origin vX`). Danach lief „Release".
- **Privates Repo**: Release-Assets (`github.com/.../releases/download/...`) und ghcr-Images sind ohne Anmeldung nicht abrufbar. `install.sh`/`install.ps1` und das Selbst-Update der Agents laden aber genau von dort, deshalb scheitern Installationen per Skript, solange das Repo privat ist. Ausweg ohne Veröffentlichung: Agent als lokal gebautes Docker-Image (`docker build -f agent/Dockerfile`). Auch auf dem Docker-Host braucht `git clone` bzw. `docker login ghcr.io` dann einen Token.
- gitleaks über den ganzen Verlauf: 34 Treffer, alle Fehlalarme (Testwerte, Einstellungsschlüssel `retention.agg_*`, GCP-Status-Fixture).
