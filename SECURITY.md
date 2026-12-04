# Security policy

NetPulse runs measurement agents on other people's machines and publishes data about the
Internet. A security problem in it affects those people. Please report it privately.

## Reporting a vulnerability

Do not open a public issue for a security problem.

- **In the code of this repository:** use the private vulnerability reporting of this
  repository on GitHub. Open the "Security" tab and choose "Report a vulnerability".
- **On a running installation:** use the contact that installation publishes in
  `/.well-known/security.txt` on its website. Each installation is run by its own operator,
  who sets that contact. An installation without that file has not named one. In that case,
  report through GitHub as above.

Please include:

- what you found and where (component, version or commit, the installation if it matters),
- how to reproduce it, as exactly as you can,
- what an attacker could do with it,
- whether you have told anyone else.

## What you can expect

- An acknowledgement within 3 working days.
- An assessment within 10 working days: whether we can reproduce it, how severe we think it
  is, and what we plan to do.
- Updates at least every 14 days until it is fixed.
- Credit in the release notes if you want it.

We aim to release a fix within 90 days of the report. If we need longer, we will tell you why
and agree on a date with you before anything is published.

## Supported versions

Security fixes go into the `main` branch and the next release. Only the latest release is
supported. Older releases get no fixes: update to the latest one.

Agents update themselves only to releases that the operator of their installation has
registered. Operators find the steps in `docs/operations/deployment.md`, section "Agent
releases".

## Scope

In scope:

- the agent: anything that lets a controller, a target or a network attacker make it send
  traffic outside its rules, reach private networks, or run code,
- the agent protocol: impersonation, replay, plan forgery,
- the server: authentication, authorization, injection, request forgery, exposure of node
  addresses, locations or owners,
- the web applications,
- the update and release process, and the build (dependencies, images, workflows),
- the install script.

Out of scope:

- denial of service by sheer volume,
- reports from automated scanners without a demonstrated effect,
- missing hardening headers without a demonstrated attack,
- social engineering of maintainers or operators,
- vulnerabilities in third party services that NetPulse only reads from,
- the setup of one installation (its proxy, its accounts, its servers). Report those to the
  contact of that installation.

## Rules for testing

- Test against your own installation. The repository contains everything needed to run one.
- Do not test against installations you do not operate, and never against the agents or
  networks of other contributors.
- Do not access, change or delete data that is not yours. If you come across personal data,
  stop and tell us.
- Do not use the measurement network to send traffic to third parties.

If you follow these rules and report in good faith, we will not take legal action against you
and will not ask anyone else to.

## Not a vulnerability, but still important

If your network is being measured and you want that to stop, that is an opt-out, not a
security report. See `docs/security/abuse-and-opt-out.md`. It is handled faster than a
vulnerability.
