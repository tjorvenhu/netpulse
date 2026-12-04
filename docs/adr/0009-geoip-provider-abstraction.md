# ADR 0009: GeoIP behind a provider interface, DB-IP Lite as default

Status: accepted

## Context

The controller turns the public address of a node into a country, a region, a city, coordinates
with an accuracy radius, an autonomous system and a network type. Much depends on the answer:

- the automatic node name (`CC-LOC-TYPE-NNN`),
- the cell on the public map,
- scheduling by region and network,
- trust checks that compare latency with distance (`../trust.md`),
- coverage needs and community scores.

GeoIP data comes from vendors with different licences, prices, update rhythms and accuracy. A
self-hosted project cannot assume that every installation has an account with a given vendor.
Node addresses are personal data (`../privacy.md`), so a lookup should not send them to a third
party by default.

## Decision

All lookups go through one interface, `geoip.Resolver`
(`backend/internal/geoip/geoip.go`). A result carries, besides the location and network, an
accuracy radius, a confidence between 0 and 1, the provider that supplied the location, and the
list of all providers that contributed a field. Consumers must read accuracy and confidence
with every location.

Default provider: **DB-IP Lite**, as a database file on the server. It is free, needs no
account, is licensed under CC BY 4.0 and is updated monthly. It has country, city and ASN data.

Optional providers behind the same interface: MaxMind GeoLite2, IPinfo, and RIPEstat for ASN
and prefix data. An operator can also correct a node's location by hand, down to city level
(`nodes.location_override`).

How providers are combined and how the databases are updated is specified in
`../architecture/geolocation.md`.

## Alternatives considered

**MaxMind GeoLite2 as the default.** Widely used and well supported by libraries. Not the
default because downloading it requires an account and a licence key, and its licence requires
users to keep the data current: old databases must be deleted within 30 days of a new release.
A project whose installations are run by volunteers cannot make that promise on their behalf.
It stays available for operators who have an account.

**IPinfo Lite as the default.** Free, updated daily, licensed under CC BY-SA 4.0 with
attribution. Not the default because it contains country and ASN data only, with no city, and
is obtained with an access token. Node naming and the map need at least a city level estimate.
It is a good source for the network part.

**A commercial database as a requirement.** Best accuracy. Rejected: it would put a paid
subscription between a new operator and a first working installation.

**A remote lookup API.** No file to update. Rejected as default: every lookup would send a node
address to a third party, and enrollment would depend on that service being up.

**No GeoIP, the operator states the location.** No vendor at all. Rejected: public enrollment
is a single command without questions, and a stated location cannot be trusted for scoring or
naming.

## Consequences

Good:

- A new installation works without any account.
- Lookups are local by default. No node address leaves the server.
- A better database improves every consumer at once.
- Tests and the end-to-end environment use a fixed table (`geoip.Static`).

Costs and risks:

- Free databases are less accurate than paid ones, most of all at city level. MaxMind says so
  about its own free product, and the same must be assumed for any Lite edition. A wrong city
  means a wrong node name, a wrong cell and a wrong distance in trust checks. The mitigations
  are the accuracy and confidence fields, the operator correction, a delay before a relocation
  renames a node, and never treating a GeoIP position as a physical position.
- CC BY 4.0 requires attribution. For DB-IP Lite that is a visible link back to db-ip.com on
  pages that show data derived from it. The website must carry it, and it is easy to lose in a
  redesign.
- Each optional provider brings its own licence terms: GeoLite2 its update duty, IPinfo Lite a
  share-alike clause. Whether a share-alike licence reaches the aggregates an installation
  publishes is a question for the operator who enables that provider. This document does not
  answer it.
- The database must be refreshed monthly. A stale file slowly degrades naming and coverage.
  The age of the database should be monitored.
- Several providers can disagree. The merge rule decides which nodes get renamed when a
  provider is added or updated, so changing it is not a harmless configuration change.
- Mobile and carrier NAT addresses often resolve to a provider hub far from the user. No
  provider fixes that.

## When to revisit

If node naming or the map turn out to be visibly wrong for a large share of community nodes,
make a better city source the recommended setup and keep DB-IP Lite as the fallback that works
without an account.
