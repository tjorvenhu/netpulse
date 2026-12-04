# Location and network detection

How the controller turns the public address of a node into a location, a network and a name.
Code: `backend/internal/geoip` (providers, resolver, classification) and `backend/internal/naming`
(location codes, node names, change detection).

An IP-based location is an estimate. Every result carries `Confidence` and `AccuracyKm`, and the
rules below say exactly how they are set. Nothing in this document is a measured accuracy of the
platform; where a number is a fixed prior, it says so.

Facts about external services were read from their own pages on 2026-12-03 and 2026-12-04. Each
fact has its link. What could not be checked is listed in [Not verified](#not-verified).

## Contents

1. [Data sources](#data-sources)
2. [Attribution](#attribution)
3. [Configuration and wiring](#configuration-and-wiring)
4. [Database manager](#database-manager)
5. [Resolver chain](#resolver-chain)
6. [Confidence and accuracy](#confidence-and-accuracy)
7. [Network type](#network-type)
8. [Location codes and node names](#location-codes-and-node-names)
9. [Change detection](#change-detection)
10. [Privacy](#privacy)
11. [Tests and fixtures](#tests-and-fixtures)
12. [Not verified](#not-verified)
13. [Limitations](#limitations)

## Data sources

| Source | Used for | Needs | Default |
| --- | --- | --- | --- |
| DB-IP Lite (City, ASN) | location, ASN, AS name | nothing | on, downloaded automatically |
| MaxMind GeoLite2 (City, ASN) | location with radius, ASN | account ID and license key | off |
| IPinfo Lite | country, ASN, AS name | token | off |
| RIPEstat Data API | announced prefix, ASN, holder | nothing | fallback when no database knows the ASN |
| PeeringDB | kind of network per ASN | nothing, API key optional | synced once a day by the discovery role |

### DB-IP Lite

- Pages: <https://db-ip.com/db/download/ip-to-city-lite>, <https://db-ip.com/db/download/ip-to-asn-lite>,
  <https://db-ip.com/db/lite.php>.
- Download: `https://download.db-ip.com/free/dbip-city-lite-YYYY-MM.mmdb.gz` and
  `https://download.db-ip.com/free/dbip-asn-lite-YYYY-MM.mmdb.gz`. No account, no key.
- Cadence: "updated monthly". One file per month, named by year and month.
- License: Creative Commons Attribution 4.0 International. The page allows use "provided you give
  attribution to DB-IP.com for the data". A web application has to link back on the pages that
  display or use results. The snippet the page gives:
  `<a href='https://db-ip.com'>IP Geolocation by DB-IP</a>`.
- The download page has a checkbox "I agree with the licensing terms". The automatic download
  therefore means the operator accepts CC BY 4.0. `NETPULSE_GEOIP_AUTO_DOWNLOAD=false` turns it off.
- Checksums: the page shows MD5 and SHA-1. They are of the unpacked `.mmdb`, not of the `.gz`
  (checked for both files of December 2026). They exist only in the HTML of the page.
- December 2026 edition, as downloaded: City 125,263,009 bytes unpacked (59,488,534 packed), SHA-1
  `a7403d07372b8165fa2012ad9fb8ef6aea0b4a1e`; ASN 9,732,632 bytes unpacked (5,282,796 packed),
  SHA-1 `3676b2c5b9f79112809a7338ad95c38186782224`.
- The page states that the Lite edition has "reduced coverage and accuracy" compared with the
  commercial one.
- Schema (read from the files): `database_type` is `DBIP-City-Lite` and
  `DBIP-ASN-Lite (compat=GeoLite2-ASN)`. City records have `city.names.en` (often with the district
  in parentheses), `continent.code`, `country.iso_code`, `location.latitude`, `location.longitude`
  and `subdivisions[0].names.en`. They have no subdivision code, no accuracy radius and no time
  zone.

### MaxMind GeoLite2

- Pages: <https://dev.maxmind.com/geoip/geolite2-free-geolocation-data/>,
  <https://dev.maxmind.com/geoip/updating-databases/>, EULA <https://www.maxmind.com/en/geolite/eula>
  ("Updated on: February 12, 2026").
- Needs a free account: account ID and license key. Limit: 30 downloads per day; a request over
  the limit gets HTTP 429. HEAD requests do not count.
- Download API: `https://download.maxmind.com/geoip/databases/<edition>/download?suffix=<suffix>`
  with HTTP Basic authentication (account ID as user, license key as password). The answer is a
  redirect to a storage host that has to be followed.
- Release schedule (<https://support.maxmind.com/knowledge-base/articles/download-and-update-maxmind-databases>):
  ASN every weekday, City on Tuesday and Friday.
- License: the GeoLite EULA, not an open license. Section 3 grants use "for your own internal
  business purposes". Section 6.1 forbids passing the data to third parties without MaxMind's
  written consent. Section 6.3 and the developer page: "you must delete GeoLite databases within
  30 days of a new release".
- Attribution wording from the EULA: "This product includes GeoLite Data created by MaxMind,
  available from https://www.maxmind.com".
- Consequences: the controller never serves the database file and the repository never contains
  it. Each operator downloads with their own key. The manager replaces the file weekly and deletes
  the old one, which keeps well inside the 30 days. Whether showing a city derived from GeoLite2 on
  a public website is covered by "internal business purposes" is a question for the operator; this
  is the reason GeoLite2 is opt-in.
- Schema: `GeoLite2-City` has `subdivisions[0].iso_code`, `location.accuracy_radius` in kilometres
  and `location.time_zone`. `GeoLite2-ASN` has `autonomous_system_number` and
  `autonomous_system_organization`.

### IPinfo Lite

- Pages: <https://ipinfo.io/developers/ipinfo-lite-database>,
  <https://ipinfo.io/developers/database-download>, sample files
  <https://github.com/ipinfo/sample-database>.
- Contents: `network`, `country`, `country_code`, `continent`, `continent_code`, `asn` (as
  "AS13335"), `as_name`, `as_domain`. No city, no coordinates. "Updated daily".
- Needs a free token. Download: `https://ipinfo.io/data/ipinfo_lite.mmdb?token=<token>`, answered
  with a redirect. Limit: 10 downloads per day.
- License: CC BY-SA 4.0. Attribution: "Simply credit IPinfo as your data source by including a link
  to our website on your platform." Snippet:
  `<p>IP address data powered by <a href="https://ipinfo.io">IPinfo</a></p>`.
- Use here: it confirms or contradicts the country of another database and supplies ASN and AS
  name. It can never produce a city.

### RIPEstat Data API

- Page: <https://stat.ripe.net/docs/data-api/ripestat-data-api>.
- Endpoints used: `/data/network-info/data.json` (announced prefix and origin ASN of an address),
  `/data/as-overview/data.json` (holder of an ASN), `/data/prefix-overview/data.json`.
- Rules of the service: every request carries `sourceapp` (letters, digits, hyphen, underscore).
  "Please register if you plan to regularly do more than 1000 requests/day." At most 8 concurrent
  requests per address. Contact: stat@ripe.net.
- Terms: <https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions> (the page
  shows no date). Article 3.2: published work based on the data names the source. Article 3.3:
  commercial use needs written permission from the RIPE NCC, and the data may not be redistributed.
- Use here: 2 requests per second, 4 at once, 1000 per day by default, answers cached for 8 hours
  (routing data is published in 8-hour dumps), "not routed" cached for 1 hour.
- The endpoints `maxmind-geo-lite` and `rir-geo` exist but are not used: the first is GeoLite2
  again, the second is the country of the registration, not of the network.

### PeeringDB

- Pages: <https://docs.peeringdb.com/api_specs/>,
  <https://docs.peeringdb.com/howto/work_within_peeringdbs_query_limits/>,
  <https://docs.peeringdb.com/howto/api_keys/>, schema
  <https://www.peeringdb.com/s/2.85.0/api-schema.yaml>, acceptable use
  <https://www.peeringdb.com/aup>.
- The `net` object has `info_types`, a list. Values in the schema today: `NSP`, `Content`,
  `Cable/DSL/ISP`, `Enterprise`, `Educational/Research`, `Non-Profit`, `Route Server`,
  `Network Services`, `Route Collector`, `Government`. The old single field `info_type` still
  exists and is read as a fallback.
- Limits: anonymous 20 requests per minute per address, with an API key 40. The same anonymous
  request at most twice a minute, an anonymous answer over 100 kB once an hour. Up to 150 ASNs per
  request with `asn__in`. The page asks for at least 2 seconds between requests, an API key and a
  User-Agent that identifies the client.
- API key: header `Authorization: Api-Key <key>`.
- Acceptable use: the data is for Internet operations. No advertising or marketing lists, no bulk
  passing on without approval. NetPulse stores per ASN only the name, the website, the PeeringDB id
  and the info types.
- Checked against the live API: `since=<unix time>` also returns deleted objects with
  `status: "deleted"`; an error is HTTP 400 with `{"meta": {"error": "..."}}`.

## Attribution

`Service.Attributions()` returns one entry per source that is in use right now, with text, link,
HTML snippet, license and a flag whether the credit is required. The website shows these on every
page that displays a location or a network. DB-IP, MaxMind and IPinfo require it. RIPEstat is
listed as required too: its terms ask for the source to be named in published work, and a public
status page is read here as published.

| Source | Text | License |
| --- | --- | --- |
| `dbip` | IP Geolocation by DB-IP, link to https://db-ip.com | CC BY 4.0 |
| `maxmind` | This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com | GeoLite EULA |
| `ipinfo` | IP address data powered by IPinfo, link to https://ipinfo.io | CC BY-SA 4.0 |
| `ripestat` | Routing data from RIPEstat, RIPE NCC | RIPEstat terms |

PeeringDB asks for no credit and is not in the list.

## Configuration and wiring

```go
cfg, err := geoip.ConfigFromEnv(os.Getenv)
svc, err := geoip.New(cfg, geoip.Deps{Pool: pool, Logger: logger})
defer svc.Close()
go svc.Run(ctx)                    // downloads and refreshes databases
info, err := svc.Lookup(ctx, ip)   // svc implements geoip.Resolver
```

`New` makes no network request and loads whatever is on disk. Until the first download has
finished the databases cannot answer. A lookup then returns an `Info` with network data only, if
RIPEstat is on and knows the address (cached for 10 minutes), and otherwise an error that wraps
`geoip.ErrNotFound` and `geoip.ErrUnavailable`. A node registered in that window starts as
`XX-UNK-…`; the next lookup reports the location as gained, see
[Change detection](#change-detection).

| Variable | Default | Meaning |
| --- | --- | --- |
| `NETPULSE_GEOIP_DIR` | `data/geoip` | where database files are kept |
| `NETPULSE_GEOIP_AUTO_DOWNLOAD` | `true` | `false`: no DB-IP download; only files that are already there are used |
| `NETPULSE_GEOIP_DATABASES` | empty | comma-separated `.mmdb` files to load instead of the managed ones |
| `NETPULSE_GEOIP_ORDER` | `maxmind,dbip,ipinfo` | order of the database vendors |
| `NETPULSE_MAXMIND_ACCOUNT_ID`, `NETPULSE_MAXMIND_LICENSE_KEY` | empty | both set: GeoLite2 City and ASN are downloaded |
| `NETPULSE_IPINFO_TOKEN` | empty | set: IPinfo Lite is downloaded |
| `NETPULSE_RIPESTAT_MODE` | `fallback` | `off`, `fallback` (only when no database knows the ASN), `crosscheck` (every address) |
| `NETPULSE_RIPESTAT_SOURCEAPP` | `netpulse` | `sourceapp` parameter; an installation should set its own |
| `NETPULSE_RIPESTAT_DAILY_LIMIT` | `1000` | requests per day, negative for no limit |
| `NETPULSE_PEERINGDB_API_KEY` | empty | optional key for the daily sync |
| `NETPULSE_REPOSITORY_URL` | empty | appended to the User-Agent `netpulse-geoip/1` |

Keys and tokens are read from the environment only. They are never logged; error messages have
them removed.

The discovery role calls `svc.SyncNetworks(ctx)` once a day. `svc.Health()` and
`svc.Manager.Status()` feed the admin view of external sources.

A node that knows more about itself passes it on:
`svc.LookupWithHints(ctx, ip, geoip.Hints{Mobile: true, CGNAT: true})`. Hints only lower the
confidence of the location.

## Database manager

`geoip.Manager` owns the files in `NETPULSE_GEOIP_DIR`.

- File names carry the version: `dbip-city-lite-2026-12.mmdb`, `geolite2-city-20261203.mmdb`.
- A download goes to `<name>.mmdb.tmp`, is unpacked there, and is checked before it replaces
  anything:
  1. size at least 20 MiB for a city database, 1 MiB for an ASN database, 5 MiB for IPinfo Lite;
  2. checksum: for DB-IP the SHA-1 from the download page, for MaxMind the `.sha256` file, for
     IPinfo the `checksums` endpoint. A checksum that cannot be fetched is logged and recorded
     in the status ("published checksum not available"), and the other checks decide; a checksum
     that does not match rejects the file;
  3. the file opens, has the expected `database_type`, is not dated in the future and is not older
     than the one in use;
  4. the search tree is verified completely for files up to 32 MiB; larger files get 2000 records
     decoded and probe lookups.
- Only then is the file renamed, the provider switched to it and the previous file deleted. A
  failed download leaves the previous database in service.
- On Windows the database is read into memory, because a mapped file cannot be replaced. Elsewhere
  it is mapped.
- Refresh: DB-IP when the calendar month (UTC) is newer than the local file. A 404 means the month
  is not published yet: the manager tries again after 12 hours and, on a fresh installation, takes
  the previous month. MaxMind and IPinfo weekly. A failure blocks further attempts for one hour.
  The manager looks every 6 hours.
- A database older than 75 days is reported as degraded.
- After a new file is in service the lookup cache is emptied.

## Resolver chain

`geoip.Chain` implements `geoip.Resolver`.

1. An address that is not public is answered with `ErrNotFound` without asking anyone: private,
   loopback, link-local, multicast, carrier-grade NAT (100.64.0.0/10), documentation and benchmark
   ranges, 240.0.0.0/4, everything outside 2000::/3, 2001:db8::/32, 2002::/16, 64:ff9b::/96 and
   similar.
2. The cache is asked (8192 addresses, 6 hours; incomplete answers 10 minutes).
3. Every database provider is asked, in the configured order, each with a timeout of 3 seconds.
4. Depending on `NETPULSE_RIPESTAT_MODE`, RIPEstat is asked for prefix and ASN.
5. The answers are merged, the network type is decided, the location is rated.

Merge rules:

- **Location** (country, region, city, coordinates, radius) is taken as a whole from one provider:
  the first in order with a city, else the first with a region, else the first with a country.
  Fields are not mixed across providers. Exception: continent, time zone and subdivision code are
  filled in from another provider that names the same country and city.
- **ASN, AS name, ISP** come from the first provider that knows the ASN.
- **Prefix** is the announced prefix from RIPEstat if it was asked and answered, otherwise the
  range of the ASN database record. In `crosscheck` mode the ASN from routing wins over a database
  that names another one.
- **Hosting** and **Anycast** are set if any provider or a built-in list says so. The built-in
  anycast list is short: public DNS resolvers and the root name servers.
- `Info.Source` is the provider of the location. `Info.Sources` lists every provider that
  contributed a field.

Errors: if no provider knows the address the result is `ErrNotFound`. If at least one provider was
unavailable, the error also wraps `ErrUnavailable` and is not cached, so the caller can tell "not
known" from "ask again later".

## Confidence and accuracy

`Confidence` is about the most specific place the result names: the city if there is one, else the
region, else the country. The values are fixed priors that put the cases in order. They follow what
the database vendors say about themselves and are not measured on this platform.

1. Start value. Country only: 0.80. Region: 0.60. City without a radius from the database: 0.50.
   City with a radius: up to 10 km 0.70, up to 25 km 0.65, up to 50 km 0.55, up to 100 km 0.45, up
   to 250 km 0.35, more 0.25.
2. Agreement. Every other vendor is compared (two databases of one vendor count once). Same place:
   +0.20 for the first vendor, +0.10 for each further one. For a city, "same place" means the same
   normalized name in the same country, or coordinates within 50 km. For a region it means the same
   subdivision code or name. A vendor that is less precise and agrees on the country adds +0.05,
   once.
3. Disagreement on the city. A vendor that names another city more than 100 km away (without
   coordinates: just another city or another region): −0.20, once. `AccuracyKm` grows to that
   distance.
4. Disagreement on the country. Confidence is at most 0.30, and `AccuracyKm` grows to the distance
   if both have coordinates.
5. Mobile and CGNAT. A city-level answer is capped at 0.25 for a mobile network (network type MOB
   or `Hints.Mobile`) and at 0.30 behind carrier-grade NAT (`Hints.CGNAT`).
6. Anycast. At most 0.10 and `AccuracyKm` 0: there is no single place.
7. The result stays between 0.05 and 0.95. No location, no confidence.

`AccuracyKm` is only ever a radius a database stated or a distance observed between two databases.
Without either it is 0, which means unknown, not exact.

Examples: DB-IP Lite alone names a city: 0.50, radius unknown. GeoLite2 says Amsterdam with 20 km
and DB-IP agrees: 0.65 + 0.20 = 0.85. The same behind CGNAT: 0.30.

## Network type

The types are those of the protocol: DC, RES, MOB, ENT, EDU, UNK. Evidence is used in order of
trust, and the first source that has an opinion decides:

| Order | Source | `NetworkTypeSource` | Confidence of the type |
| --- | --- | --- | --- |
| 1 | operator override: row in `autonomous_systems` with `network_type_source = 'manual'` | `manual` | 1.0 |
| 2 | PeeringDB `info_types` of the ASN | `peeringdb` | 0.8 |
| 3 | flags of a database (hosting, mobile, a type field) | `provider` | 0.7 |
| 4 | built-in list of 24 large hosting ASNs | `heuristic` | 0.6 |
| 5 | words in the AS name | `heuristic` | 0.3 |
| | nothing | empty | UNK |

PeeringDB mapping:

| `info_types` value | Type |
| --- | --- |
| Content | DC |
| Cable/DSL/ISP | RES |
| Enterprise | ENT |
| Government | ENT |
| Educational/Research | EDU |
| NSP, Network Services, Non-Profit, Route Server, Route Collector, Not Disclosed, empty | no opinion |

A network with several values gets a type only if all values with an opinion agree; otherwise it
is UNK. PeeringDB never yields MOB: it has no such value. "Cable/DSL/ISP" as RES is the weakest
line of the table, because business ISPs use the value too.

Database flags: hosting gives DC, mobile gives MOB; both at once is a contradiction and gives no
opinion. None of the free databases carries such flags. The decoders read them from the paid
editions (GeoIP2 traits, IPinfo Core and Plus fields) if an operator loads such a file.

Name heuristics are conservative. A word counts only when it stands alone in the name. Words for
DC (hosting, datacenter, cloud, server, vps, colocation, cdn, ...), EDU (university, college,
hochschule, ...), MOB (mobile, mobilfunk, cellular, gsm) and RES (broadband, cable, dsl, ftth,
residential, ...). Words that fit several kinds of network (telecom, internet, communications,
networks, wireless, fiber) are left out on purpose. A name that matches two types is UNK. No word
marks an enterprise network, so there is no rule for ENT.

`PeeringDB.SyncNetworks` writes `autonomous_systems`: name, website, `peeringdb_id`,
`peeringdb_info_type` (the info types joined with commas), and `network_type` with
`network_type_source = 'peeringdb'` when the mapping has an opinion. When it has none, the type
stays UNK and the source stays empty. Rows with `network_type_source = 'manual'` keep their type.
The first run reads all networks in pages of 2500 with at least 4 seconds between requests (2 with
a key). Later runs ask for changes with `since` and do a full run every 30 days. State and the lock
against two controllers syncing at once are the row `peeringdb` in `external_sources`. A second
call within 24 hours returns `Skipped`.

## Location codes and node names

A node name is `CC-LOC-TYPE-NNN`, for example `DE-FRA-DC-001`.

- `naming.Format(country, locationCode, networkType, seq)` builds it. Unknown country: `XX`.
  Unknown location: `UNK`. The number has three digits and grows beyond 999 (`1000`).
- `naming.Parse(name)` takes it apart and accepts exactly what `Format` writes.
- `naming.Scheme{Separator, Order, SequenceWidth}` changes separator, order and width. It has JSON
  tags so that it can live in a settings row; the zero value is the default pattern.

`naming.LocationCode(info)` returns the `LOC` part:

1. No country, or `Confidence` below 0.20: `UNK`.
2. The country is a city state of the table (SG, HK, MO, MT, BH, GU): its code.
3. The result names a city and `Confidence` is at least 0.40: the code of that city, if the table
   lists it under this name in this country. A result whose coordinates are more than 100 km from
   the city centre, or that has no coordinates and names another subdivision, is a different city
   of the same name and does not match.
4. Rule 3 found nothing, the result has coordinates and `Confidence` is at least 0.40: the code of
   the nearest city of the same country whose centre is at most 25 km away, provided that this
   distance plus `AccuracyKm` is at most 50 km.
5. Otherwise the code of the subdivision.
6. Otherwise `UNK`.

With the confidence rules above this means: a city from one database without radius (0.50) is
named after the city. A city in a mobile network (0.25) or behind CGNAT (0.30) falls back to the
subdivision. An anycast address (0.10) is `UNK`.

An `Info` written by hand (operator override, test table) has to set `Confidence`; 0 means nothing
is known. `LocationCodeWith` takes other thresholds, negative for none.

Rule 4 deviates from the first plan, which used coordinates only when the city name was missing.
The check against the real database showed why that is not enough: DB-IP Lite names the district or
suburb for most addresses in large cities. Of the records within 15 km of the centre of Brussels,
67,216 of 87,477 are named "Evere"; in Tokyo 123,793 of 186,370 are "Chiyoda City". A metro code
stands for the metropolitan area, so these belong to it.

### The city table

`backend/internal/naming/cities.txt`, compiled into the binary: 571 metropolitan areas in 178
countries, each with a three-letter code that is unique in the whole table, country, coordinates
of the centre, and other spellings. The code is the IATA metropolitan area code where one exists
(LON, NYC, TYO, PAR), otherwise the airport code the city is commonly abbreviated by (FRA, AMS,
SIN). A city without such a code is not in the table and gets the code of its subdivision.

Matching ignores case, diacritics, punctuation and a district in parentheses, and knows "ue" for
"ü" ("Muenchen", "München", "Munich" are one entry).

### The subdivision rule

The code is the ISO 3166-2 code without the country prefix, in upper case, letters and digits
only. Then:

- a code without a letter, or of one character, gets the prefix `R`: AT-9 becomes `R9`, JP-13
  becomes `R13`, SE-M becomes `RM`;
- a code that is also the metro code of a city in the same country gets the prefix `R`: MX-MEX
  (State of México) becomes `RMEX` and stays apart from Mexico City (`MEX`);
- the result has two to four characters, anything else is `UNK`.

Databases without subdivision codes (DB-IP Lite) give only the name of the region.
`backend/internal/naming/regions.txt` translates names to codes for 21 countries: DE, AT, CH, NL,
BE, FR, GB, IT, ES, US, CA, MX, BR, AU, JP, CN, KR, IN, ZA, SE, PL. In other countries a city that
is not in the table yields `UNK` when the database has no code.

### Coverage, measured

`TestRealDatabaseCoverage` ran every record of DB-IP City Lite 2026-12 (14,025,901 networks)
through `LocationCode` with the confidence of a single database (0.50). Share of IPv4 addresses:
metro code 78.1 %, subdivision code 18.8 %, `UNK` 3.1 %. This measures how much of the database
the tables cover. It says nothing about whether the database is right.

## Change detection

`naming.Diff(old, new)` compares two lookups of one node and reports per field one of `Same`,
`Gained` (unknown before), `Lost` (unknown now) and `Changed` (known on both sides and different).
Fields: country, region, city, location code, ASN, prefix, network type.

The split between `Lost` and `Changed` is the point. A lookup that knows less than the one before,
because a database edition dropped the city or RIPEstat was down, is no evidence that the node
moved.

- `Moved()`: country, region or location code changed, or the city changed to one outside the
  same metropolitan area.
- `NetworkChanged()`: ASN, prefix or network type changed.
- `Rename()`: a component of the name (country, location code, network type) changed or became
  known. A component that was only lost keeps the name the node has.
- A location code that goes from a metro area to the subdivision around it without the city
  changing (`FRA` to `HE` because the new lookup is less sure) counts as `Lost`, the opposite
  direction as `Gained`.

One case needs care by the caller: when RIPEstat is unavailable the prefix falls back to the range
of the ASN database, which usually differs from the announced prefix. `Info.Sources` shows whether
`ripestat` contributed.

## Privacy

- Public answers never contain addresses, hostnames, exact coordinates or owners of community
  nodes. `Info` is internal. The public side shows country, location code and network type, not
  `Latitude` and `Longitude`.
- The only data that leaves the controller is the address being looked up, sent to RIPEstat, and
  only in the modes `fallback` and `crosscheck`. With `NETPULSE_RIPESTAT_MODE=off` and local
  databases no address leaves the machine. PeeringDB is asked for lists of networks, never about a
  node.
- The User-Agent is `netpulse-geoip/1`, plus the repository URL if configured. It contains no
  installation name.

## Tests and fixtures

- MMDB files for tests are written by a small MMDB writer inside the tests
  (`mmdbwriter_test.go`). No database file is in the repository.
- `backend/internal/geoip/testdata/ripestat/*.json` and `testdata/peeringdb/*.json` are answers of
  the real APIs, recorded on 2026-12-03. The PeeringDB ones are reduced to the fields the client
  asks for. `testdata/dbip/ip-to-asn-lite_excerpt.html` is an excerpt of the real download page
  with its checksums.
- Tests against the real services run only with `NETPULSE_TEST_INTERNET=1`:
  `go test ./internal/geoip/ -run TestInternet -v`. They download both DB-IP files (about 65 MB)
  and make two RIPEstat and two PeeringDB requests.
- Tests against real database files run only with `NETPULSE_TEST_GEOIP_SAMPLES=<directory>`
  containing `dbip-city.mmdb`, `dbip-asn.mmdb`, `geolite2-city.mmdb`, `geolite2-asn.mmdb` and
  `ipinfo-lite.mmdb`. `TestRealDatabaseCoverage` in `naming` needs only `dbip-city.mmdb` and takes
  about a minute.
- PostgreSQL tests use throwaway databases from `internal/testdb`.

## Not verified

- **MaxMind download.** The documentation that was read shows the URL pattern with a commercial
  CSV edition as its example. That `GeoLite2-City` and `GeoLite2-ASN` are served with
  `suffix=tar.gz` and their checksum with `suffix=tar.gz.sha256` follows the same pattern but was
  not confirmed by the pages read and not tried: there was no account. The code path is tested
  against a local server only.
- **IPinfo Lite download.** The URL is documented. The checksum endpoint is documented for another
  file (`.../country.csv.gz/checksums`); the same form is assumed for `ipinfo_lite.mmdb`. Not
  tried: there was no token.
- **GeoLite2 and IPinfo schemas** were read from the vendors' small sample and test files, not
  from full databases.
- **Metro codes.** The 571 codes were written from knowledge of IATA city and airport codes and
  were not compared with an IATA list. What is checked: every code is unique and well formed, and
  every city of the table is named by DB-IP City Lite 2026-12, under its name or one of its
  aliases, within 100 km of the table's centre.
- **Subdivision codes.** The codes of AT, CH, NL, FR, IT, ES, MX, BR, JP, CN, KR, IN, ZA, SE and PL
  were compared with the ISO 3166-2 pages of the English Wikipedia on 2026-12-04. Those of DE, US,
  CA, AU, GB and BE were not looked up.
- **Confidence values** are priors, see above. Nobody has measured how often a location with
  confidence 0.85 is right.

## Limitations

- DB-IP Lite, the default, has no radius, no subdivision code and no time zone. With it alone,
  `AccuracyKm` is always 0 and the confidence of a city is always 0.50.
- IPv6 coverage of the free databases is thinner than IPv4.
- RIPEstat: commercial use needs written permission from the RIPE NCC. A commercial installation
  sets `NETPULSE_RIPESTAT_MODE=off` or gets that permission.
- GeoLite2: see the EULA notes above. Opt-in for that reason.
- No source tells mobile networks apart reliably. MOB comes from a database flag, from the AS
  name, or from the node itself through `Hints`.
- The anycast list is short. An anycast address outside it gets a normal city with normal
  confidence unless a database flags it.
- A node whose provider announces its prefix in another country than the node stands in gets the
  location the database assigns to the prefix. Agreement between databases does not help here:
  they tend to share the mistake.
- Region names are translated for 21 countries only.
- The location code of a place can change when the city table grows. Existing node names are not
  touched by that; a rename happens only when `Diff` between two lookups asks for one.
