# Data sources

This document lists every external data source that was examined for NetPulse: what it provides, how it is reached, what its
terms allow and what NetPulse does with it. It is the basis for the license fields of the `external_sources` table and for the
default state of each discovery connector.

How to read it:

- The terms were read on the official pages on the date given as "Checked". Quoted text is verbatim from the page named next to
  it. "Not verified" means that the official pages did not state it or could not be read, with the reason. Nothing here is legal
  advice. Terms change: check again before a source is enabled in a new deployment.
- "Commercial use" uses the values of the `commercial_use` column: `allowed`, `restricted` (allowed under conditions or with
  permission), `forbidden`, `unknown` (no statement found).
- "How NetPulse uses it" says which connector reads the source, what it writes and whether it runs by default. A connector is
  enabled by default only if it needs no credentials and the terms of the source allow automated retrieval for this purpose.
  Everything else starts disabled, and a source whose terms rule the use out has no connector at all.

Rules that hold for every connector (package `backend/internal/discovery`):

- Reference data (exchanges, facilities, networks, regions, name servers) is imported. Anything that could be measured is only
  proposed: a row in `targets` with `status='pending_review'`, a suggested approval basis, the source URL and a note. A person
  approves or rejects it. No connector enables a target.
- No connector probes, scans or resolves a host. Connectors read what the source states and nothing else.
- Every request identifies NetPulse in the User-Agent (brand and site URL), is paced per source, honors `Retry-After` and uses
  conditional requests where the source supports them.
- Credentials are read when a run starts: first the value an administrator saved in the operations center (Discovery,
  column Credentials), else the environment variable (`NETPULSE_*`). A saved value is sealed with `NETPULSE_SECRET_KEY` in
  `source_credentials`, never returned by the API and never logged. Removing it brings the variable back. A change applies
  to the next run without a restart; saving the missing token of an enabled source starts a sync at once.
- Every imported row carries its source (`source_id`, `source_ref`, `license`). A value an administrator changed is not
  overwritten by a later import.

The summary table is at the end.

## PeeringDB

- **Provides:** A community database of interconnection data: networks, Internet exchanges, facilities, organizations, carriers, campuses and the links between them (for example `net`, `ix`, `netixlan`). The full list of object tags lives at https://www.peeringdb.com/apidocs/ and was not verified, because that page renders by JavaScript and returned only its title.
- **API or download URL:** REST API at `https://www.peeringdb.com/api/OBJ` and `https://www.peeringdb.com/api/OBJ/id` (JSON). Specification: https://docs.peeringdb.com/api_specs/
- **Authentication:** Optional for reads. Guest access: "In order to access the API as a guest simply omit any authentication". Authenticated: "API key, sent in the Authorization header as Authorization: Api-Key <KEY>". Basic auth is rejected: "Basic HTTP authorization is deprecated and is no longer accepted. Authenticated requests that use it are rejected with a 403." Keys exist per user (normal or read-only) and per organization. Organization keys are recommended for automation that should not be tied to one person (https://docs.peeringdb.com/howto/api_keys/).
- **Documented rate limits:** From https://docs.peeringdb.com/howto/work_within_peeringdbs_query_limits/ verbatim: "Anonymous queries limited to 20/minute per IP address". "Authenticated queries limited to 40/minute per user or organization (when an organizational API key is used)". "Repeated anonymous identical requests with a response size above 100kb are being limited to 1/hour". "Repeated anonymous identical requests of any size are being limited to 2/minute". Also: "We also encourage you to leave at least two seconds between queries."
- **License and terms:** PeeringDB Acceptable Use Policy (https://www.peeringdb.com/aup). It permits reproducing and storing the data only "for Internet operational purposes approved by PeeringDB". It forbids advertising use ("Any use of this material to target advertising or similar activities is explicitly forbidden and will be prosecuted.") and bulk onward transfer ("The PeeringDB data may not be passed on in bulk to any other person or organization unless approved by PeeringDB.").
- **Required attribution:** none specified
- **Commercial use:** `restricted`. The AUP allows full downloads only for "Internet operational issues", which "would include network trouble-shooting, abuse reporting, and Internet research and analysis" and "would not include compiling marketing lists, demographic mapping, or any other commercial application". Anything beyond that needs approval from PeeringDB.
- **Automated access:** yes with conditions. Anonymous reads are allowed within the limits above. The limits page asks: "Please use API Keys when automating queries to PeeringDB and set a User-Agent header that identifies the unique software you are using, rather than just a generic query library name." A local cache with periodic sync is the documented, encouraged pattern.
- **Update cadence:** Live database, no fixed publication cycle. Recommended sync rhythm for a local cache: "synchronize it at least once a day, possibly as frequently as once per hour", at "a random time" so that clients do not all pull at once.
- **How NetPulse uses it:** Connector `peeringdb`. It imports facilities (`fac`) as `datacenter` entities, Internet exchanges (`ix`) as `ixp` entities, the links between them (`ixfac`) to give an exchange the position of its facilities (accuracy 25 km), and networks (`net`) into `autonomous_systems` (name, website, PeeringDB id, `info_type` mapped to the network type). It does not import contacts (`poc`), organizations, peering sessions (`netixlan`, `netfac`), carriers or campuses. The first run reads everything in pages of 500, later runs ask only for objects changed `since` the last run. Pacing is one request per 3.1 s without a key and per 1.6 s with a key (operations center or `NETPULSE_PEERINGDB_API_KEY`), which stays under the documented limits. No target is proposed from PeeringDB. **Default: enabled**, every 24 hours: no credentials are needed and the AUP covers operational use for running Internet infrastructure. The row is stored as `restricted`. An operator who runs NetPulse commercially or republishes the data in bulk must read the AUP first and disable the source if the use is not covered.
- **Checked:** 2026-12-03
- **Notes:**
  - Response envelope: `{ "meta": {...}, "data": [ ... ] }`. "meta are optional", "data always array". A single object comes back as an array with one element.
  - List parameters (verbatim descriptions): `limit` "limits rows in the result set", `skip` "skips n rows in the result set", `depth` "nested sets will be loaded (slow)", `fields` "comma separated list of field names - only matching fields will be returned in the data", `since` "retrieve all objects updated since specified time (unix timestamp, seconds)".
  - `depth` on lists: 0 expands nothing (default), 1 expands first level sets to ids, 2 expands first level sets to objects. On lists it only expands `_set` fields. On a single object the default is 2, the range is 0 to 4, and single relations such as `net_id` are expanded too.
  - Incremental sync: `?since=<unix seconds>`. Deletions: "Deleted objects can be retrieved by filtering on status=deleted with since > 0."
  - Filters: exact match by field name, numeric suffixes `__lt`, `__lte`, `__gt`, `__gte`, `__in`, string suffixes `__contains`, `__startswith`, `__in`. Batch lookups with `asn__in=...`. The docs encourage "lists of up to 150 ASNs in a single query".
  - Gotcha: an anonymous full-table request repeated with an identical URL and a response above 100 kB is limited to 1 per hour. The duplicate-request rules are stated for anonymous requests only.
  - The User-Agent header is a request ("please"), not a stated hard requirement.
  - Not verified: any AUP wording specific to contact data (`poc` objects). The AUP text does not mention contacts separately. It only forbids advertising targeting and marketing lists. Visibility rules for `poc` records were not checked.
  - Reference client and reference implementation for a local cache: peeringdb-py (https://github.com/peeringdb/peeringdb-py/).

## RIPEstat Data API

- **Provides:** Per-resource Internet data (ASN, prefix, IP, country) from RIPE NCC data sets and external sources: routing status from RIS, registry data, RPKI validation, whois and more. About 60 endpoints.
- **API or download URL:** `https://stat.ripe.net/data/<endpoint>/data.json?param1=value1&...`. Endpoint metadata: `https://stat.ripe.net/data/<endpoint>/meta`. Documentation: https://stat.ripe.net/docs/data-api/ripestat-data-api (the paths https://stat.ripe.net/docs/data-api/ and https://stat.ripe.net/docs/data-api/api-overview/ returned HTTP 404 on the check date).
- **Authentication:** None. No API key exists in the documentation.
- **Documented rate limits:** From the "Rules of Usage" section, verbatim: "No limit on the amount of requests but please register if you plan to regularly do more than 1000 requests/day". "The system limits the usage to 8 concurrent (at the same time) requests coming from one IP address."
- **License and terms:** RIPEstat Service Terms and Conditions (https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions/). Article 3.1 makes the service available "for purposes such as network analysis, network monitoring and debugging and research". Article 3.3 forbids redistribution: "A User may not re-package, compile, re-distribute the RIPEstat Service and any (or all) of the RIPEstat Data."
- **Required attribution:** Only specified for published research. Article 3.2: the user "must also attribute the RIPE NCC and the source of the RIPEstat Data (if different than the RIPE NCC) when they make publicly available their research results" and must notify stat@ripe.net about the results. No exact attribution text is given. For other uses: none specified.
- **Commercial use:** `restricted`. Article 3.3: "Use of the RIPEstat Service for commercial purposes, such as by providing paid services, products or any other derivatives that are based on the RIPEstat Service, or by incorporating the RIPEstat Data with other sources of data and packaging it as commercial product is not allowed unless permission to do so is granted in writing by the RIPE NCC." Requests go to stat@ripe.net. The docs page "What is RIPEstat?" says the same: applications "for non-commercial purposes", otherwise "please contact us".
- **Automated access:** yes with conditions. The terms define "Use" as access "either directly or through the intermediation of automated means". Conditions: stay at or below 8 concurrent requests per IP, register when regularly above 1000 requests per day, and identify the client with `sourceapp`.
- **Update cadence:** Depends on the endpoint. Routing endpoints follow the RIS dumps: `routing-status` data is aligned to "00:00, 08:00 and 16:00 UTC". A live call at 21:51 UTC returned `query_time` 16:00 of the same day.
- **How NetPulse uses it:** Connector `ripestat`. For autonomous systems that a node or a target uses, it calls `as-overview` and `routing-status` and writes the holder (`org_name`) and the number of announced IPv4 and IPv6 prefixes. An empty AS name is filled from the holder. At most 40 autonomous systems per run, two requests each, one request per 500 ms, every request with the `sourceapp` parameter, each AS again after 7 days at the earliest. That is at most 320 requests per day, below the 1000 per day that need registration. **Default: enabled**, every 6 hours: no credentials, automated use is covered by the terms. The row is stored as `restricted`: a commercial deployment needs written permission from the RIPE NCC, and without it the source must be disabled.
- **Checked:** 2026-12-03
- **Notes:**
  - `sourceapp`: "If you are using the API on a regular basis you can use the "sourceapp" parameter to provide a unique identifier to every endpoint." Format: alphanumeric plus hyphens and underscores, no whitespace. RIPE NCC asks for a short mail to stat@ripe.net with the identifier and a contact address. Example: `https://stat.ripe.net/data/<endpoint>/data.json?resource=AS3333&sourceapp=<your-identifier>`.
  - Common envelope fields: `status` ("ok", "error", "maintenance"), `status_code`, `data_call_status` ("supported", "deprecated", "development"), `data_call_name`, `version`, `cached`, `messages`, `process_time`, `data`. Check `data_call_status` regularly, deprecated endpoints get removed.
  - Holder name: `GET https://stat.ripe.net/data/as-overview/data.json?resource=AS3333`. Verified live response (version 1.3): `data.holder` (string, documented as "Descriptive name of the ASN holder, when the ASN has been registered by an RIR. "null" otherwise"), `data.announced` (bool, true when the ASN originates prefixes seen by at least 10 RIS full-feed peers, a transit-only ASN reports false), `data.block` (`resource`, `desc`, `name` from the IANA registry), `data.resource`, `data.type`, `data.query_starttime`, `data.query_endtime`.
  - Announced prefix counts per ASN: `GET https://stat.ripe.net/data/routing-status/data.json?resource=AS3333`. Verified live response (version 3.4): `data.announced_space.v4.prefixes`, `data.announced_space.v4.ips`, `data.announced_space.v6.prefixes`, `data.announced_space.v6["48s"]`. The docs label the last field "/48s", the live JSON key is `48s`. Also present: `data.visibility.v4|v6.ris_peers_seeing` and `total_ris_peers`, `data.observed_neighbours`, `data.first_seen`, `data.last_seen`, `data.query_time`.
  - `routing-status` parameters: `resource` (required), `timestamp` (optional, aligned to a RIS collection time), `min_peers_seeing` (default 10, routes seen by fewer peers are excluded). The response carries the info message "Results exclude routes with very low visibility (less than 10 RIS full-feed peers seeing)."
  - `routing-status` is the best single call for current v4 and v6 prefix counts of one ASN. `prefix-count` (https://stat.ripe.net/data/prefix-count/data.json?resource=3333) returns a time series (`ipv4` and `ipv6` series with `timestamp`, `prefixes`, `address-space`) and suits history, not a current snapshot. `announced-prefixes` lists the prefixes themselves (output shape not verified).
  - Both calls are per ASN. A sync over many thousands of ASNs exceeds the 1000 requests per day registration threshold. For platform-wide counts, deriving them from RIS or RouteViews dumps avoids that.
  - JSON-P wrapper via `callback`. `data_overload_limit=ignore` suppresses the soft limit warning for non-browser clients. HTTPS is strongly encouraged, plain HTTP is planned for removal.

## RIPE RIS raw data and RIS Live

- **Provides:** BGP routing data collected by the RIPE NCC Remote Route Collectors (RRCs, numbered from RRC00). Raw data as MRT files (RFC 6396): full table dumps (`bview`) and update files (`update`) per collector. RIS Live: a real-time stream of the same BGP messages as JSON.
- **API or download URL:** Raw data: `https://data.ris.ripe.net/rrcXX/YYYY.MM/TYPE.YYYYMMDD.HHmm.gz` with TYPE `bview` or `update` (documented at https://ris.ripe.net/docs/mrt/). RIS Live WebSocket: `wss://ris-live.ripe.net/v1/ws/`. RIS Live HTTP stream: `https://ris-live.ripe.net/v1/stream/?format=json` or `format=sse`. Manual: https://ris-live.ripe.net/manual/. Project page: https://ris.ripe.net/ (redirects to https://www.ripe.net/analyse/internet-measurements/routing-information-service-ris/).
- **Authentication:** None. RIS Live manual: "RIS Live does not currently require any authentication. This may change at a later stage." No authentication is mentioned for the raw data.
- **Documented rate limits:** none documented (no numbers on the pages checked). RIS Live states one behavioural rule: "If a client is unable to keep up with the incoming data, then a final error message will be sent and the connection will be closed."
- **License and terms:** RIPE NCC Website and Publicly Available RIPE NCC Services Terms of Service (https://www.ripe.net/about-us/legal/terms-of-service/) plus the RIS Commercial Use Terms and Conditions (https://www.ripe.net/analyse/internet-measurements/routing-information-service-ris/commercial-use/). The Terms of Service forbid use "for advertising, direct marketing, and marketing research" without written permission (3.4) and forbid to "re-package, download, compile, re-distribute or re-Use" data "unless this is permitted as part of their Use" of the service (3.5). The commercial page grants "by default a revocable permission" for paid products based on RIS data if its attribution rules are met.
- **Required attribution:** For commercial products, all of the following (from the commercial use page): the RIPE NCC logo on the product, website or report, a link to https://www.ripe.net/ris, and this boilerplate text: "The RIPE Routing Information Service (RIS) is a RIPE NCC service. With the help of network operators all over the world, RIS employs a globally distributed set of Remote Route Collectors (RRCs), typically located at Internet Exchange Points, to collect and store Internet routing data. Volunteers peer with the RRCs using the BGP protocol and RIS stores the update and withdraw messages. RIS data can be accessed via: - RIPEstat, the “one-stop shop” for all available information about Internet number resources. RIPEstat uses individual widgets to display routing and other information; - RIS Live, a real time BGP streaming API allowing server-side filtering of BGP messages by prefix or autonomous system; - RIS Raw Data, available for each route collector, with state dumps and batches of updates made available periodically; - RISwhois, that searches the latest RIS data for details of an IP address using a plaintext “whois”-style interface. It is useful when querying RIS data using scripts." (The four access paths are a bullet list on the page.) For non-commercial use: none specified.
- **Commercial use:** `allowed`. The commercial use page says that to "provide paid services, products, reports, or any other derivative based on RIPE RIS data to third parties", "The RIPE NCC grants by default a revocable permission to all organisations that adhere to the following rules": accept the Terms of Service and give the attribution above. The permission "can be revoked at any time".
- **Automated access:** yes. The Terms of Service define "Use" as access "either directly or through the intermediation of automated means", no credentials exist, and the manual documents script and stream clients. RIS Live asks for a client identifier (see Notes).
- **Update cadence:** Raw data: "Currently dumps are created every 8 hours, and updates are created every 5 minutes". RIS Live: real time.
- **How NetPulse uses it:** Not read by a discovery connector. The routing observatory is the consumer of BGP data. This section records the terms it has to follow, among them logo, link and boilerplate text for a commercial product.
- **Checked:** 2026-12-03
- **Notes:**
  - Client identification, verbatim: "Although not required, it is highly recommended to include ?client=<some-meaningful-identifier> in all URLs."
  - WebSocket protocol: every message is JSON with `type` and `data`. Client messages: `ris_subscribe`, `ris_unsubscribe`, `request_rrc_list`, `ping`. Server messages: `ris_message`, `ris_error`, `ris_rrc_list`, `ris_subscribe_ok`, `pong`.
  - `ris_subscribe` filters include `host` (one RRC, for example "rrc21"), `type` (UPDATE, OPEN, NOTIFICATION, KEEPALIVE, RIS_PEER_STATE), `require` ("announcements" or "withdrawals"), `peer`, `path`, `prefix`, `moreSpecific`, and `socketOptions.includeRaw`.
  - The HTTP stream sends the full feed by default ("firehose"). A narrower subscription goes into the `X-RIS-Subscribe` header as a JSON object in the `ris_subscribe` format. Subscriptions cannot change during a stream connection.
  - A slow consumer is disconnected, so the client needs reconnect logic and must not block on processing.
  - MRT parsers named by the docs: bgpdump, CAIDA BGPStream, BGPKit parser, java-mrt and others.
  - Not verified: the page https://ris.ripe.net/docs/legal/ exists but has no content. The "Terms and Conditions" link in the RIS Live manual navigation (https://www.ripe.net/about-us/legal/ripe-data-repository-terms-and-conditions) returned HTTP 404. No RIS-specific terms page other than the commercial use page was found.

## RIPE Atlas

- **Provides:** A global active measurement platform. Probes and anchors hosted by volunteers run ping, traceroute, DNS, SSL certificate and other measurements. The API exposes probes, anchors, measurements, results and credits. Built-in and public user-defined measurement results are readable.
- **API or download URL:** REST API at `https://atlas.ripe.net/api/v2/` (for example `/api/v2/probes/`, `/api/v2/measurements/`). Streaming API for live results. Documentation: https://atlas.ripe.net/docs/
- **Authentication:** Optional for reads: "Most RIPE Atlas API endpoints can be accessed without any authentication." and "Any read operation on public resources works without authentication." Creating measurements and reading non-public objects needs an API key, sent as `Authorization: Key YOUR-KEY`. Keys are created at https://atlas.ripe.net/keys/ with a RIPE NCC Access account and carry explicit permissions. A missing permission returns HTTP 403.
- **Documented rate limits:** No numbers documented. https://atlas.ripe.net/docs/apis/rest-api-manual/core-concepts/rate-limiting/ says: "Rate limits are in place across all API endpoints. Normal, non-excessive usage is generally not affected. The measurement creation API has stricter limits than read-only endpoints". Exceeding a limit returns "HTTP 429 Too Many Requests". Maximum `page_size` is 500.
- **License and terms:** RIPE Atlas Service Terms and Conditions, version 3.5, updated 26 September 2025, effective 4 November 2025 (https://www.ripe.net/about-us/legal/ripe-atlas-service-terms-and-conditions/). Article 3.1 names the purposes: "research, network monitoring, network debugging and alerting about network events". Article 3.3: "Users are entitled to perform Measurements provided they have sufficient Credits and provided the Measurements are reasonable in terms of resource usage."
- **Required attribution:** none specified. Article 4.5 only says users "can notify the RIPE NCC about the results" of research by mail to atlas@ripe.net.
- **Commercial use:** `restricted`. Article 4.5: "Any commercial use of the RIPE Atlas Data is subject to prior permission by the RIPE NCC."
- **Automated access:** yes with conditions for public read endpoints (no credentials needed, rate limits without published numbers, back off on 429). Creating measurements is not possible without credentials: it needs an API key, an account with a valid email address (Article 3.4) and credits.
- **Update cadence:** Live API, results arrive continuously. No fixed publication cycle is documented on the pages checked. The docs recommend the Streaming API over polling for real-time results.
- **How NetPulse uses it:** Not used. NetPulse measures from its own nodes and neither schedules Atlas measurements nor imports Atlas results, so no credits are spent.
- **Checked:** 2026-12-03
- **Notes:**
  - Credits are the currency for user-defined measurements. Those measurements run on probes hosted by other people (Article 5.4: "The Probe Host agrees that other Users may perform their own Measurements using his/her Probe."), and every delivered result costs credits.
  - How credits are earned (https://atlas.ripe.net/docs/getting-started/credits): hosting a probe ("15 credits for each minute that their probe is connected", "roughly 21,600 credits every 24 hours"), hosting an anchor ("ten times as many credits as regular probe hosts"), sponsoring probes, RIPE NCC membership ("one million credits is available once per month per LIR"), transfers from other users, vouchers, and a one-time starter grant of 50,000 credits for new accounts. One extra credit per delivered measurement result goes to the host.
  - Cost per result: ping default 3 credits (N * (int(S/1500) + 1)), traceroute default 30, DNS 10 over UDP and 20 over TCP, SSLCert 10. "A one-off measurement result is twice as expensive than a periodic measurement result." Charging happens "in batches every four to six hours".
  - Out of credits: a warning mail when the balance is projected to hit zero within five days. In debt, the most costly measurement is stopped.
  - Rate limit best practices from the docs: no tight polling loops, large `page_size`, client-side caching, exponential backoff after 429.
  - Probe coordinates are always obfuscated by 80 to 400 metres. IP addresses of non-public probes are hidden.
  - Not verified: per-user quotas such as a maximum number of concurrent measurements, probes per measurement or daily credit spend. The pages checked did not state them.

## RouteViews

- **Provides:** BGP routing data from the University of Oregon RouteViews collectors at Internet exchange points and via multi-hop peering: MRT RIB snapshots and UPDATE files per collector, plus older Cisco "show ip bgp" text dumps. Archive back to 1997.
- **API or download URL:** HTTPS archive at https://archive.routeviews.org/ with one tree per collector, for example `https://archive.routeviews.org/route-views2/bgpdata/YYYY.MM/RIBS/rib.YYYYMMDD.HHMM.bz2` (file name pattern confirmed in the live directory listing). The project page also names https://lg.routeviews.org/ (looking glass) and https://api.routeviews.org/ (not checked).
- **Authentication:** None. The archive is a public directory listing.
- **Documented rate limits:** none documented for the archive. The FAQ only mentions rate limiting for telnet access to the collectors.
- **License and terms:** Creative Commons Attribution 4.0 International (CC BY 4.0), stated at https://www.routeviews.org/routeviews/ and https://www.routeviews.org/routeviews/licenses/ (the latter is the "Commercial Terms of Use" page). Verbatim: "Use of the data created and owned by RouteViews ("RouteViews Data") is licensed under a Creative Commons Attribution 4.0 International License (CC BY 4.0)." The belief is confirmed: there is a Creative Commons license and a citation request. The license can be revoked: "RouteViews and University of Oregon may revoke your license to use RouteViews Data at any time if you do not provide the attribution called for above, or if you abuse this permission in any way."
- **Required attribution:** For research and publications: "please acknowledge the source by using the RouteViews Digital Object Identifier (DOI)", the DOI is 10.7264/1y7v-2d90. For commercial products, this exact clause: "This [Product/Report] utilizes data provided by RouteViews (www.routeviews.org). Use of this data is subject to the CC BY 4.0 license." In addition the commercial terms ask for the RouteViews logo (https://www.routeviews.org/routeviews/logos/) and this boilerplate: "With contributions from network operators and volunteers all over the world, RouteViews collects BGP data by direct peering at Internet Exchange Points (IXPs) or multi-hop peering. Data are archived and made publicly available for download at archive.routeviews.org, lg.routeviews.org, and api.routeviews.org."
- **Commercial use:** `allowed`. CC BY 4.0 permits commercial use, and the licenses page sets the conditions: "Commercial Terms of Use apply when selling services, products, reports, or other derivative works based on RouteViews Data" and "RouteViews permits revocable use of RouteViews Data to all organizations that adhere to the following requests" (attribution clause with link, logo, boilerplate).
- **Automated access:** not verified. The pages say the data is "made publicly available for download" and license it under CC BY 4.0, but no page checked makes a statement about unattended polling, mirroring or request rates. Access works without credentials.
- **Update cadence:** From https://www.routeviews.org/routeviews/archive/: "RIBS are snapshots and are collected every 2 hours. UPDATES are ongoing files that are rotated every 15 minutes." The intervals "begin when the daemon is started, not from some specific time". The live listing for route-views2 showed RIB files at 16:00, 18:00 and 20:00 UTC.
- **How NetPulse uses it:** Not read by a discovery connector. The routing observatory (`backend/internal/routing`, see `docs/architecture/routing.md` section 4) reads the UPDATES files of the collectors listed in the operations center or in `NETPULSE_ROUTEVIEWS_COLLECTORS` (for example `route-views2,route-views.linx`; the list is read again before every poll): one directory listing per collector and interval (`NETPULSE_ROUTEVIEWS_INTERVAL`, default 5 minutes), then each new 15 minute file once (the last file read per collector is stored in `routing_archive_positions`, so after a restart the reader catches up at most `NETPULSE_ROUTEVIEWS_CATCH_UP_FILES`, default 24, oldest first), through the address guard, with a download cap of 64 MiB and a cap of 1 GiB decompressed. The MRT parser is part of NetPulse (pure Go, no new dependency). Events of watched prefixes go into `routing_events` with `source = 'routeviews'` and feed the detectors as additional vantage points. The row `routeviews` in `external_sources` carries the licence and this attribution: "This product utilizes data provided by RouteViews (www.routeviews.org). Use of this data is subject to the CC BY 4.0 license." **Default: off** (no collectors configured). The two license statements (CC BY 4.0 and the link to BY-SA) should still be cleared with RouteViews before the data is redistributed commercially; the logo and boilerplate of the commercial terms are not shown by NetPulse today.
- **Checked:** 2026-12-03
- **Notes:**
  - Inconsistency on the home page: the text says "CC BY 4.0", but the hyperlink behind it points to https://creativecommons.org/licenses/by-sa/4.0/ (BY-SA). The licenses page and the page footer both link to https://creativecommons.org/licenses/by/4.0/. The written license name is CC BY 4.0 everywhere. Worth a question to help@routeviews.org before relying on it commercially.
  - RIB files are large (about 75 MB each for route-views2, bzip2). Updates are separate files in an `UPDATES` directory (directory name not verified in a listing).
  - The site reported "Degraded service: archive.routeviews.org" (news item dated 2026-11-28). Downloads worked on the check date.
  - Real-time access named in the FAQ: BMP stream via CAIDA `bgpreader -p routeviews-stream`.
  - MRT files need the same parsers as RIS. The RouteViews home page says the project works with RIPE RIS "with the objective of creating data redundancy, resiliency, and maximizing visibility of the Internet’s global routing table".

## RPKI VRP export (recommended: Cloudflare rpki.json, fallback console.rpki-client.org)

- **Provides:** Validated ROA Payloads (ASN, prefix, max length) from all five RIR trust anchors as one machine-readable file. Three candidates were checked:
  1. Cloudflare `rpki.json`: rpki-client JSON output with all five trust anchors in one file.
  2. rpki-client console: the same JSON format, plus CSV and CCR, published by the rpki-client project instance (contact on the page: job@bsd.nl).
  3. RIPE NCC RPKI repository archive: one directory per trust anchor and day with `roas.csv.xz`, `output.json.xz`, `repo.tar.xz` and checksums, produced with Routinator.
- **API or download URL:**
  1. https://rpki.cloudflare.com/rpki.json (JSON, about 109 MB uncompressed).
  2. https://console.rpki-client.org/rpki.json (also served as https://console.rpki-client.org/vrps.json with identical size), https://console.rpki-client.org/rpki.csv, https://console.rpki-client.org/rpki.ccr.
  3. `https://ftp.ripe.net/rpki/<tal>/YYYY/MM/DD/roas.csv.xz` with `<tal>` one of `afrinic.tal`, `apnic.tal`, `arin.tal`, `lacnic.tal`, `ripencc.tal`. Dataset description: https://github.com/RIPE-NCC/internet-dataset-descriptions/blob/main/rpki-repo-archive.md
- **Authentication:** None for all three.
- **Documented rate limits:** none documented for any of the three. Cloudflare answers with `Cache-Control: public, max-age=14400` (4 hours), which is a practical lower bound for a useful polling interval.
- **License and terms:**
  1. Cloudflare: not verified. https://rpki.cloudflare.com/ is a JavaScript application and showed no terms or license text for the JSON file.
  2. rpki-client console: not verified. The page states no license and no terms of use.
  3. RIPE NCC archive: no license in the README. As a public RIPE NCC service without specific terms it falls under the RIPE NCC Terms of Service (https://www.ripe.net/about-us/legal/terms-of-service/), which forbid advertising and marketing use (3.4). Whether the RIPE NCC Certification Repository Terms and Conditions (https://www.ripe.net/manage-ips-and-asns/resource-management/rpki/legal/ripe-ncc-certification-repository-terms-and-conditions/) also govern the archive copy is not verified.
  - Underlying RIR terms: the RIPE NCC repository terms allow use "only in order to validate Certificates, CRLs and RPKI-signed objects, or for scientific research purposes" and forbid "any other commercial purpose, for example selling the data or services based on the data". The ARIN Resource Certification Relying Party Agreement dated 13 February 2023 (https://www.arin.net/resources/manage/rpki/rpa.pdf, linked from https://www.arin.net/resources/manage/rpki/tal/) takes effect by use, permits passing on the information "solely for informational purposes, namely reporting, educational, research, summary or statistical purposes" and prohibits redistribution "for network routing purposes, or for any purpose that is reliant on, or has an expectation of, ongoing or uninterrupted availability of the ORCP Services". Terms of APNIC, LACNIC and AFRINIC: not verified (not checked).
- **Required attribution:** none specified by any of the three export pages.
- **Commercial use:** `unknown`. Neither JSON export publishes terms, and the RIPE NCC repository terms forbid commercial purposes for RIPE-region ROA data ("strictly forbidden"), while the ARIN RPA limits onward disclosure to informational purposes. A commercial feature built on VRPs needs clarification with the RIRs first, the RIPE NCC above all.
- **Automated access:** not verified. All three are plain public files that are fetched by scripts in practice and need no credentials, but none of the pages states that unattended polling is permitted or at which rate.
- **Update cadence:**
  1. Cloudflare: not documented. Observed: `metadata.buildtime` 2026-12-03T21:49:59Z on a fetch at 21:53 UTC, so the file was minutes old. Cache lifetime 4 hours.
  2. rpki-client console: not documented. Observed: `metadata.buildtime` 2026-12-03T21:53:00Z on a fetch at 21:55 UTC. The HTML index page was generated at 20:47 UTC.
  3. RIPE NCC archive: one directory per day. The files of 2026-12-03 carry timestamps between 05:03 and 05:38 UTC.
- **How NetPulse uses it:** Not imported by discovery. For the routing observatory the recommended export is Cloudflare `rpki.json` with `console.rpki-client.org` as fallback. Because the terms are `unknown` and the RIR repository terms differ, the source has to stay off until the operator has decided, and RPKI validity must be labeled with its source.
- **Checked:** 2026-12-03
- **Notes:**
  - Recommendation: sync from the Cloudflare file and keep console.rpki-client.org as a fallback. Both serve the same rpki-client JSON, so one parser covers both. Reasons: one file for all five trust anchors, a `ta` and an `expires` field per record, and data that is minutes old instead of one day. The RIPE NCC archive is the better documented source (dataset description, changelog, checksums) and is the choice when a daily cadence is enough or history is needed. The license situation is equally open for all three.
  - If commercial features are planned, the cleaner path is to run a relying party validator (rpki-client or Routinator) in house and to clarify the RIR terms directly. That removes the dependency on a third-party export without published terms. It does not remove the RIPE NCC and ARIN restrictions quoted above.
  - rpki-client JSON shape (verified on both hosts): top-level `metadata` object (`buildtime`, `vrps`, `uniquevrps`, `roas`, `talfiles`, ...) and a `roas` array of `{ "asn": 13335, "prefix": "1.0.0.0/24", "maxLength": 24, "ta": "apnic", "expires": 1796825845 }`. `asn` is a number, `expires` is Unix seconds. Both files listed five TALs (afrinic, apnic, arin, lacnic, ripe).
  - Check `metadata.buildtime` and the VRP count on every sync and refuse a file that is stale or far smaller than the previous one. About 1,058,000 VRPs on the check date.
  - The file is large. Use `If-Modified-Since` or `ETag` (Cloudflare sends both `ETag` and `Last-Modified`) and stream the JSON instead of loading it whole.
  - RIPE NCC CSV header (verified): `URI,ASN,IP Prefix,Max Length,Not Before,Not After`. `ASN` has the form `AS12975`. One file per trust anchor, so a full set is five downloads. `.md5` and `.sha256` files sit next to each archive. Known gaps exist (for example no archives for 2023-06-24 and 2023-07-14 to 2023-07-17).
  - Not checked: other exports such as an NLnet Labs hosted Routinator instance or rpkiviews.org (linked from the rpki-client console as an archive of full copies).

## IODA (Internet Outage Detection and Analysis, Georgia Tech)

- **Provides:** Outage alerts, outage events and outage summaries per entity, plus raw time-series signals (BGP, active probing, Google Transparency Report, network telescope and others). Entity types in the API spec: `continent`, `country`, `region`, `geoasn`, `asn`. Also entity metadata, data source descriptions and topographic data.
- **API or download URL:** `https://api.ioda.inetintel.cc.gatech.edu/v2/` (Swagger UI with an embedded OpenAPI 3.0 spec, title "IODA HTTP API", version 2.0.0). Confirmed paths: `GET /v2/outages/alerts`, `GET /v2/outages/events`, `GET /v2/outages/summary`, `GET /v2/signals/raw/{entityType}/{entityCode}`, `GET /v2/signals/events/{entityType}/{entityCode}`, `GET /v2/entities/query`, `GET /v2/datasources/`, `GET /v2/datasources/{datasource}`, `GET /v2/topo/{entityType}`.
- **Authentication:** None. The spec declares no security scheme. Test requests without credentials returned HTTP 200.
- **Documented rate limits:** None documented. The spec contains no rate limit text and the responses carry no rate limit headers. The events description only says: "we highly recommend that users use the available filter parameters to limit the number of results that are returned by the API."
- **License and terms:** No terms of use, acceptable use policy, data usage policy or data license is published. Checked: the API docs page, the site navigation and footer (Dashboard, API, About, Reports, Help, Resources, Acknowledgements) and the text in the site's JavaScript bundle. The only rights statement is a field in every API response: `"copyright": "This data is Copyright (c) 2021-2025 Georgia Tech Research Corporation. All Rights Reserved."` The About page calls IODA "a valuable open-data source for the technical research community", which is a description and not a license. The API server software (https://github.com/InetIntel/ioda-api, file `LICENSE`) is under a University of California academic-use license that sends non-academic use to a permission request. That license covers the software, not the data.
- **Required attribution:** None specified. No citation or acknowledgment text is published. Contact named on the site: ioda-info@cc.gatech.edu.
- **Commercial use:** `unknown`. No terms exist, and the payload says "All Rights Reserved". Ask ioda-info@cc.gatech.edu for written permission before building a connector that a commercial feature depends on.
- **Automated access:** Not verified. The API is public, documented and unauthenticated, and the docs describe third-party queries. No published text grants or forbids unattended polling.
- **Update cadence:** From the data source descriptions in the spec: BGP visibility is computed every 5 minutes, active probing covers about 4.2M /24 blocks at least once every 10 minutes, Google Transparency Report data is half-hourly with a lag of about 2 to 3 hours. No cadence is stated for alerts or events.
- **How NetPulse uses it:** Connector `ioda` (`backend/internal/discovery/ioda.go`). Per run and entity type (config `entity_types`, default `country` and `asn`; `region` possible) it pages through `GET /v2/outages/events?from&until&entityType&format=codf&limit&page` over the last `lookback_hours` (24). Every event becomes a row in `external_signals` (migration 0019): scope (country, ASN or region), data source, method, score, start, end, the IODA dashboard link, the request as `source_ref`, and licence and attribution of the source. An event that reaches the end of the query window is stored as ongoing (no end). An ongoing row that IODA no longer lists is ended at the time of observation and marked `ended_inferred`, but only when the listing was complete (not cut off by `max_pages`). Ended rows are deleted after `retention_days` (90). `min_score` drops weak events. The connector itself creates no anomaly and no incident. The intelligence engine reads the rows of enabled sources as supporting evidence (`architecture/intelligence.md`, kind `external_signal`): an informational anomaly for a network with nodes or monitored targets, or a country with nodes, that the incident correlation attaches to incidents of the same network or country (`architecture/incidents.md`). A signal never opens an incident and is never a confirmed cause. Incident pages show a linked signal only with its attribution and licence, and the public page leaves out signals of a source that was switched off. **Default: disabled.** Reason: no published terms, and the API responses say "All Rights Reserved". Enable it only with written permission from Georgia Tech.
- **Checked:** 2026-12-03, behaviour of the events endpoint again on 2026-12-04
- **Notes:**
  - Parameters of `/v2/outages/events`: `from` and `until` (required, Unix seconds), `entityType`, `entityCode` (comma separated list allowed), `relatedTo` (`entityType[/entityCode]`), `limit`, `page`, `includeAlerts` (`true`/`false`), `format` (`codf` default, or `ioda`), `orderBy` (`attr[/asc|desc]`), `overall` (`true` merges events across data sources), `ignoreMethods` (for example `bgp.median,gtr.*,*.sarima`), `extendWindow` (seconds, default 1209600, which is 14 days).
  - Parameters of `/v2/outages/alerts`: `from`, `until` (required), `entityType`, `entityCode`, `datasource` (`bgp`, `ping-slash24`, `gtr`, `merit-nt`), `limit`, `page`, `relatedTo`, `ignoreMethods`, `extendWindow` (default 0).
  - Response envelope (live sample): `{"type": "outages.events", "metadata": {"requestTime", "responseTime"}, "requestParameters": {...}, "error": null, "perf": null, "data": [...], "copyright": "..."}`.
  - Event item (format `codf`, live sample): `location` (for example `"country/TJ"`), `start` (Unix seconds), `duration` (seconds), `uncertainty`, `method` (`median`, `sarima`), `datasource`, `status`, `fraction`, `score`, `location_name`, `overlaps_window`.
  - Alert item (live sample): `datasource`, `entity` (`code`, `name`, `subnames`, `type`, `attrs.fqid`), `time` (Unix seconds), `level` (seen: `normal`, `critical`), `condition` (for example `"< 0.99"`), `value`, `historyValue`, `method`.
  - Because of the 14 day default `extendWindow`, a 24 hour query returned events that started 13 days before `from`. Set `extendWindow` explicitly and deduplicate on `location` + `start` + `datasource`. No event ID exists in the `codf` format.
  - The spec declares `format` as a path parameter although the path has no placeholder. The live response echoes it under `requestParameters`. Passing it as a query parameter was not tested.
  - The sample events request took about 4 seconds on the server side. Response header: `Cache-Control: no-cache, private`.
  - The response schemas are not described in the OpenAPI spec (only "Return an array of outage events generated by IODA"). The field lists above come from one live request per endpoint.
  - Observed 2026-12-04: events that began before `from` are returned with their real `start` (not clipped), so location, data source, method and start identify an event across runs. An event still going on ends exactly at `until` and has `overlaps_window: true`. `page` counts from 0 and pages by `limit`. Without `entityType` the answer mixes `country/`, `region/`, `asn/` and `geoasn/<asn>-<region>` locations. 48 hours of `asn` events were 1,590 entries (373 KB); `country` events were 53.

## Cloudflare Radar API

- **Provides:** Aggregated Internet traffic, routing, attack and quality data from Cloudflare's network. For NetPulse the relevant part is the Cloudflare Radar Outage Center: curated outage annotations with location, ASN, type, scope, cause, start and end time.
- **API or download URL:** Base path `https://api.cloudflare.com/client/v4/radar/`. Outages: `GET https://api.cloudflare.com/client/v4/radar/annotations/outages`. Docs: https://developers.cloudflare.com/radar/ and https://developers.cloudflare.com/api/resources/radar/subresources/annotations/subresources/outages/methods/get/
- **Authentication:** API token required, sent as `Authorization: Bearer <API_TOKEN>`. The docs state "Radar's API is free". A Cloudflare account is needed to create the token. The get-started page says: "Create a Custom Token, with Account > Radar in the Permissions group, and select Read as the access level." The API reference page for the outages endpoint lists the accepted permissions as `User Details Read` or `User Details Write`. The two pages disagree. Not verified which permission is enforced.
- **Documented rate limits:** No Radar-specific limit is documented. The general Cloudflare API limit applies (https://developers.cloudflare.com/fundamentals/api/reference/limits/): "1,200 requests per five minute period per user", counted across dashboard, API keys and API tokens, plus 200 requests per second per IP. When exceeded, "all API calls for the next five minutes will be blocked" with HTTP 429. Response headers: `Ratelimit`, `Ratelimit-Policy`, and `retry-after` on a 429.
- **License and terms:** CC BY-NC 4.0 (https://developers.cloudflare.com/radar/). Exact wording: "Data available via Radar API endpoints is made available under the CC BY-NC 4.0 license." This confirms the claim. The license permits sharing and adapting with credit and forbids commercial use. The page https://radar.cloudflare.com/about returned HTTP 403 to every fetch and could not be read directly.
- **Required attribution:** None specified in the developer docs. CC BY-NC 4.0 itself requires credit to the licensor. Not verified: search engine snippets of https://radar.cloudflare.com/about indicate that Cloudflare names radar@cloudflare.com for questions on how to cite or display the data and for exception requests, and that charts and images are under CC BY 4.0. The page itself was not readable.
- **Commercial use:** `forbidden`. The data is under CC BY-NC 4.0 ("Data available via Radar API endpoints is made available under the CC BY-NC 4.0 license"), which excludes commercial use unless Cloudflare grants an exception in writing.
- **Automated access:** No for credential-free access, a token is mandatory. Automated polling with a token is the intended use of the API, within the general rate limit and the non-commercial license.
- **Update cadence:** Not verified. The docs state no update frequency for outage annotations. The entries are curated ("a likely cause based on publicly available information").
- **How NetPulse uses it:** Connector `cloudflare_radar` (`backend/internal/discovery/radar.go`), stored as `forbidden`. It reads `GET /radar/annotations/outages` and, unless `traffic_anomalies` is false, `GET /radar/traffic_anomalies`, both with `dateRange` (`date_range_days`, default 14), `limit` and `offset`, with the token from the operations center or `NETPULSE_CLOUDFLARE_RADAR_TOKEN` as a Bearer token. The token is stored only sealed, when it was set in the operations center, and never logged. An annotation becomes one row in `external_signals` per location and per ASN (scope `country`, `region` for `REGIONAL` outages, or `asn`), with description, cause, outage type, start and end; a missing `endDate` means ongoing. Traffic anomalies are kept only when Radar verified them (`TP` or `VERIFIED`) unless `include_unverified` is set. Every row carries licence and attribution ("Source: Cloudflare Radar (CC BY-NC 4.0)") and the request. Absence ends a row as `ended_inferred`, ended rows are deleted after `retention_days` (90). The intelligence engine reads the rows of enabled sources as supporting evidence (`architecture/intelligence.md`, kind `external_signal`): an informational anomaly for a network with nodes or monitored targets, or a country with nodes, that the incident correlation attaches to incidents of the same network or country (`architecture/incidents.md`). A signal never opens an incident and is never a confirmed cause. Incident pages show a linked signal only with its attribution and licence, and the public page leaves out signals of a source that was switched off. **Default: disabled.** Without the token the runner does not start the source even when it is enabled: health stays `unknown`, `last_error` says "not configured: NETPULSE_CLOUDFLARE_RADAR_TOKEN is not set", and no data is produced. Saving the token in the operations center starts a sync of the enabled source at once. Reason for the default: CC BY-NC 4.0 does not allow commercial use, so only a non-commercial installation may turn it on.
- **Checked:** 2026-12-03
- **Notes:**
  - Query parameters confirmed in the API reference: `limit` (greater than 0), `offset` (minimum 0), `dateRange` (relative, `<n>d` up to `364d` or `<n>w` up to `52w`, mutually exclusive with `dateStart`/`dateEnd`), `dateStart` and `dateEnd` (date-time, inclusive), `asn` (single integer), `location` (alpha-2 code), `origin`, `format` (`JSON` or `CSV`). The reference also lists filters `outageCause`, `outageType`, `geoId`, `query` and `tags`. No default or maximum for `limit` is documented.
  - Response shape: `{"success": true, "result": {"annotations": [...]}}`. Annotation fields: `id` (string), `asns` (numbers), `asnsDetails[]` (`asn`, `name`, `location.code`, `location.name`), `locations` (alpha-2 strings), `locationsDetails[]` (`code`, `name`), `origins`, `originsDetails[]`, `eventType` (example `"OUTAGE"`), `outage.outageCause` (example `"CABLE_CUT"`), `outage.outageType` (example `"NATIONWIDE"`), `scope`, `startDate`, `endDate` (date-time), `description`, `linkedUrl`, `dataSource`, plus `entities`, `geoIds`, `tags`.
  - `outageType` values listed: `NATIONWIDE`, `REGIONAL`, `NETWORK`, `PLATFORM`. `outageCause` values listed include `CABLE_CUT`, `GOVERNMENT_DIRECTED`, `POWER_OUTAGE`, `WEATHER`, `NATURAL_DISASTER`, `MAINTENANCE`, `UNKNOWN`.
  - The general envelope of other Radar endpoints also has `errors` and `result.meta`.
  - No live request was made, because that needs a token. The response shape comes from the API reference only, and the test fixtures are built from it (`testdata/radar/`, marked as such).
  - Paging is `limit` + `offset`. Not verified: whether ongoing outages omit `endDate`; the connector treats a missing or null `endDate` as ongoing.
  - Traffic anomalies (`/radar/traffic_anomalies`, checked 2026-12-04 in the API reference): `uuid`, `status` (`UNVERIFIED`, `TP` verified by Radar, `VERIFIED` verified by Radar and a third party), `type` (`LOCATION`, `AS`, `ORIGIN`), `startDate`, `endDate`, `outageId`, `asnDetails` (`asn` as a string, `name`, `location`), `locationDetails`, `originDetails`, `visibleInDataSources`.

## TeleGeography Submarine Cable Map

- **Provides:** Submarine cable systems (name, length, landing points, and route geometry) and landing stations, as shown on the interactive map.
- **API or download URL:** Undocumented JSON files used by the site itself under `https://www.submarinecablemap.com/api/v3/`. Confirmed: `cable/all.json` (list of `id`, `name`), `cable/<id>.json`, `config.json` (`creation_time`). Referenced in the site code: `cable/cable-geo.json`, `landing-point/landing-point-geo.json`, `search.json`. No API documentation is published. The official data product is a paid "JSON API" delivered through Amazon S3 (https://www2.telegeography.com/license-geocoded-map-data).
- **Authentication:** None on the public files. The licensed data product is delivered to the buyer.
- **Documented rate limits:** None documented. The files are served with `Cache-Control: max-age=7200`. `robots.txt` disallows nothing.
- **License and terms:** Site "About" panel of https://www.submarinecablemap.com/ and https://www2.telegeography.com/license-telegeography-map . Wording on the site: "Any reference to TeleGeography's Submarine Cable Map, URL, or any screencapture of the map is made available under the Creative Commons License: Attribution-ShareAlike 4.0 International (CC BY-SA 4.0)." and "If you wish to license our data for commercial purposes, fill out of the form on this page." The license page adds: "Access to the underlying databases remains restricted to paying subscribers." and "If you'd like to access the underlying data for a project, you may license our map data." The CC BY-SA 4.0 grant covers references, the URL and screenshots. It does not cover the data. No general terms of use page was found (https://www2.telegeography.com/terms-of-use returns 404).
- **Required attribution:** For screenshots and references: "TeleGeography must be properly credited". No exact credit text is specified. For data: not applicable, no free data license exists.
- **Commercial use:** `forbidden` without a paid license. Reuse of the data for commercial purposes: no ("If you wish to license our data for commercial purposes, fill out of the form"). Reuse of the data for non-commercial purposes: not clearly allowed, no page grants it, and the license page says access to the underlying databases is "restricted to paying subscribers". Press and academics are sent to press@telegeography.com.
- **Automated access:** No. Nothing permits automated retrieval of the `/api/v3/` files. They are an internal interface of the web app.
- **Update cadence:** "regularly updated" (site description). On the check date `config.json` reported `creation_time` 2026-11-17 and the files had `Last-Modified` 2026-11-18. The paid product is an annual license with automatic updates to the buyer's S3 bucket.
- **How NetPulse uses it:** Not used. NetPulse has no submarine cable data: the only complete public data set needs a paid license for this use and the former public repository is gone. No connector and no stub exist for it.
- **Checked:** 2026-12-03
- **Notes:**
  - The GitHub repository `github.com/telegeography/www.submarinecablemap.com` no longer exists. The web URL and the GitHub API both return 404. The account `telegeography` exists and has 0 public repositories.
  - The site states: "We no longer maintain and update a repository on GitHub for our data or our source code."
  - The earlier README wording "Creative Commons Attribution-NonCommercial-ShareAlike" could not be verified, because the repository is gone. Do not rely on it. Old forks or mirrors carry stale data and a license that TeleGeography no longer offers.
  - Recommendation for NetPulse: do not ingest this data without a signed license. A link to the map or a credited screenshot is covered by CC BY-SA 4.0.
  - Shape of `cable/<id>.json` (live sample): `id`, `name`, `length` (string, for example `"45,000 km"`), `landing_points[]` (`id`, `name`, `country`, `is_tbd`), and further fields that were not inspected.

## Atlassian Statuspage public status API

- **Provides:** Current status, components, incidents and scheduled maintenances of one Statuspage-hosted status page. Each page has its own endpoints and its own API page at `https://<page-domain>/api`.
- **API or download URL:** `https://<page-domain>/api/v2/` with these documented files (verified on https://www.githubstatus.com/api): `summary.json`, `status.json`, `components.json`, `incidents/unresolved.json`, `incidents.json`, `scheduled-maintenances/upcoming.json`, `scheduled-maintenances/active.json`, `scheduled-maintenances.json`.
- **Authentication:** None for public pages. For private and trial pages the API key must be sent as an `Authorization` header (https://support.atlassian.com/statuspage/docs/what-are-the-different-apis-under-statuspage/).
- **Documented rate limits:** "The Status API is not rate limited." (same Atlassian support page). The separate authenticated Manage API is limited to 60 requests per minute ("1 request / second as measured on a 60 second rolling window", errors 420 or 429, https://developer.statuspage.io/). Caching hint from a live response: `Cache-Control: max-age=10, public, s-maxage=10, stale-while-revalidate=20, stale-if-error=3600`, with an `ETag`.
- **License and terms:** No license statement exists for Status API data, neither in the Atlassian docs nor on the per-page API page. The content belongs to each page owner, and the terms of that owner apply (the GitHub status page, for example, only links to GitHub's own terms). https://developer.statuspage.io/ has a code of conduct line for the Manage API: "Please don't abuse the API".
- **Required attribution:** None specified.
- **Commercial use:** `unknown`. No license or terms cover the data. Each page owner holds the rights to its incident texts. Linking to the incident (`shortlink`) and storing facts such as times and status is lower risk than republishing update texts. That is an assessment, not a documented permission.
- **Automated access:** Yes on the technical level: the endpoints are documented as public, unauthenticated, CORS-open (`Access-Control-Allow-Origin: *`) and not rate limited. Not verified as a legal permission, because no terms exist.
- **Update cadence:** Real time. The CDN caches for 10 seconds. Polling faster than that returns cached data.
- **How NetPulse uses it:** Connector `status_pages`. For every provider whose `status_api_kind` is `statuspage_io` and that has a status URL, it sends one conditional request per run to `/api/v2/incidents/unresolved.json`. One more request to `/api/v2/incidents.json` follows only when an incident that was open is no longer listed, to read its final state. Stored in `external_status_events`: title, status, impact, start, end, the link to the incident and the names of the affected components. The text of the updates is not stored, it belongs to the page owner. NetPulse shows the event with a link to the original page. The URLs come from the providers table, so every request passes the address guard (https, public addresses only). **Default: enabled**, every 5 minutes: no credentials, the Status API is documented as public and not rate limited, and only pages an administrator configured are polled. The same connector reads the other formats of the next section.
- **Checked:** 2026-12-03
- **Notes:**
  - `incidents.json` returns the 50 most recent incidents including resolved ones. `scheduled-maintenances.json` returns the 50 most recent maintenances. No paging is documented.
  - Top level of `incidents.json` (live sample): `page` (`id`, `name`, `url`, `time_zone`, `updated_at`) and `incidents[]`.
  - Incident fields (live sample): `id`, `name`, `status`, `impact`, `shortlink`, `created_at`, `updated_at`, `started_at`, `monitoring_at`, `resolved_at`, `page_id`, `incident_updates[]`, `components[]`, `reminder_intervals`.
  - `incident_updates[]`: `id`, `incident_id`, `status`, `body`, `created_at`, `updated_at`, `display_at`, `affected_components`, `deliver_notifications`, `custom_tweet`, `tweet_id`.
  - `components[]` inside an incident: `id`, `name`, `status`, `description`, `position`, `group`, `group_id`, `page_id`, `showcase`, `start_date`, `only_show_if_degraded`, `created_at`, `updated_at`.
  - Documented values. Incident status: investigating, identified, monitoring, resolved, postmortem. Impact: none, minor, major, critical. Status indicator: none, minor, major, critical. Component status: `operational`, `degraded_performance`, `partial_outage`, `major_outage`. Maintenance status: scheduled, in progress, verifying, completed. The live sample used lowercase (`resolved`, `critical`). The exact JSON spelling of the maintenance values was not checked in a live sample.
  - `started_at` and `components` are present in live data but missing from the example on the per-page API page. Treat every field except `id`, `name`, `status`, `impact`, `created_at` as optional. Timestamps are ISO 8601 with milliseconds. Expect null in `resolved_at` and `monitoring_at` for open incidents (the live sample contained a resolved incident only).
  - Use conditional requests (`If-None-Match`) and a poll interval of 60 seconds or more per page.
  - Other status formats:
    - **Instatus:** `https://<page-domain>/summary.json`, JSON, officially documented (https://instatus.com/help/api/public-data). Fields: `page` (`name`, `url`, `status`), `activeIncidents[]` (`id`, `name`, `started`, `status`, `impact`, `url`, `updatedAt`), `activeMaintenances[]`, `generalNotices[]`. Page status: `UP`, `HASISSUES`, `UNDERMAINTENANCE`. Incident status: `INVESTIGATING`, `IDENTIFIED`, `MONITORING`, `RESOLVED`. Only active incidents are included. `/v2/components.json` and other paths are not mentioned on that page: not verified. No rate limit or terms stated.
    - **Google Cloud:** `https://status.cloud.google.com/incidents.json`, JSON, officially linked in the page footer as "JSON History" with a published JSON Schema at `https://status.cloud.google.com/incidents.schema.json` (draft-07). Fields: `id` (stable), `number` (deprecated), `begin`, `created`, `end`, `modified` (RFC 3339), `external_desc`, `updates[]`, `most_recent_update` (`created`, `modified`, `text`, `when`, `status`), `status_impact`, `severity`, `affected_products[]`, `currently_affected_locations[]`, `previously_affected_locations[]`, `uri`, `service_key` and `service_name` (deprecated). Also `products.json` with `products.schema.json`, and an Atom feed at `https://status.cloud.google.com/en/feed.atom`. The file is about 290 KB and is sent with `Cache-Control: no-cache, must-revalidate` and `Last-Modified`.
    - **AWS:** No official public machine-readable JSON feed is documented. The AWS docs (https://docs.aws.amazon.com/health/latest/ug/aws-health-dashboard-status.html) say: "Although an RSS feed is available for health events, the format is subject to changes. So, scraping the RSS feed might not provide all the relevant data." AWS recommends EventBridge, which needs an AWS account. The AWS Health API needs a paid support plan (Business Support+, Enterprise Support or Unified Operations), otherwise it returns `SubscriptionRequiredException`. The RSS URL is not named in the docs. `https://status.aws.amazon.com/rss/all.rss` returned 404 on 2026-12-03 and an RSS document with 38 items on 2026-12-04; per-service feeds such as `rss/ec2-us-east-1.rss` answered too. Not verified: any JSON endpoint behind `https://health.aws.amazon.com/health/status`.
    - **Azure:** RSS only. The status page https://azure.status.microsoft/en-us/status links one feed: `https://rssfeed.azure.status.microsoft/en-us/status/feed/`. No public JSON is linked. Account-specific data is in Azure Service Health and needs an Azure login.

## Other status page formats

Read by the connector `status_pages` (`backend/internal/discovery/statusformats.go`) for every provider whose `status_api_kind` names the format. The format is configured per provider (admin or catalog) and never guessed from a response; a document that does not have the shape of its format fails that provider with a warning. Common rules: one conditional request per page and run; an open incident is inserted; a listed resolved incident only updates a row that is still open (no history import); an open row that is no longer listed is resolved at the time of observation and marked `resolved_inferred` (generic feeds wait first, see below). Title, status, impact, times, link and component names are stored with the format and the requested URL in `raw`; update texts are not. Feed items (RSS, Atom, AWS) older than `max_age_days` (config of `status_pages`, default 14) are ignored. No page states a license for its content; it belongs to the page owner and is shown with a link to the page. Commercial use: `unknown`.

| `status_api_kind` | Document | Open incidents | End | Checked |
| --- | --- | --- | --- | --- |
| `incident_io` | `<page>/api/v1/summary` (widget API, https://docs.incident.io/status-pages/api.md) | `ongoing_incidents[]`: `id`, `name`, `status`, `url`, `current_worst_impact`, `last_update_at`, `affected_components[]`. No start time: the first observation stands in (`started_inferred`). | not listed any more (inferred) | live 2026-12-04, empty answer only |
| `instatus` | `<page>/summary.json` (https://instatus.com/help/api/public-data) | `activeIncidents[]`: `id`, `name`, `started`, `status`, `impact`, `url`, `updatedAt` | `recentlyResolvedIncidents[]` with `resolved` | live 2026-12-04 (resolved incident and maintenance only) |
| `betterstack` | `<page>/index.json` (JSON:API) | `included[]` of type `status_report`, not `maintenance`: `title`, `starts_at`, `aggregate_state`. Link `<page>/incident/<id>`. | `aggregate_state = resolved`; end is `ends_at` or the newest `status_update.published_at` | live 2026-12-04, resolved reports only |
| `status_io` | `https://api.status.io/1.0/status/<page id>` (https://kb.status.io/developers/public-status-api/); the page id is in the page's RSS URL | `result.incidents[]`: `_id`, `name`, `datetime_open`, newest of `messages[]` (`state` 100 to 400, `status` 100 to 600) | state 400 or not listed any more | live 2026-12-04, no incident |
| `google_cloud` | `https://status.cloud.google.com/incidents.json` (full history) | entries without `end` | `end` | live 2026-12-04, eight ended incidents |
| `aws_health_rss` | an AWS Health Dashboard RSS feed, for example `https://status.aws.amazon.com/rss/all.rss` | updates grouped by the guid key `#<event>_<unix time>`; a new incident starts after a resolution | title `[RESOLVED]`, "Service is operating normally" or "Informational message: [RESOLVED]" | live 2026-12-04, items up to September 2026 |
| `azure_rss` | `https://rssfeed.azure.status.microsoft/en-us/status/feed/` (active issues only) | every item | not listed any more (inferred) | live 2026-12-04, empty feed |
| `rss`, `atom` | any RSS 2.0 or Atom feed | items grouped into one incident per thread (below); open until an item resolves it | a resolving item, or not listed any more for `feed_vanish_minutes` | fixtures only |
| `cachet` | Cachet 2.x: `<page>/api/v1/incidents?sort=id&order=desc&per_page=50` (the newest 50) | `data[]` with state 1 to 3: `id`, `name`, `latest_status` (else `status`), `occurred_at` (else `created_at`), `updated_at`, `permalink`. State 0 is maintenance and ignored. Components are ids only and not stored. | state 4 (fixed), end is the newest `updates[].created_at` or `updated_at`; or not listed any more | live 2026-12-04 (ix.br, fixed incidents only) |
| `cachet_v3` | Cachet 3.x: `<page>/api/incidents?sort=-id&per_page=50&include=components` (JSON:API, source `cachethq/core`) | `data[]` of type `incidents`: `attributes.name`, `status.value` (null counts as reported), `occurred.string` (else `created.string`), `updated.string`, components from `included[]`. Link `<page>/incidents/<guid>`, which assumes Cachet at the root of the host. | `status.value = 4`; or not listed any more | live 2026-12-04 (v3.cachethq.io demo) |
| `custom` | none | not read | | |

Cachet publishes its times as `2026-11-26 04:08:42`, in the time zone of the installation and without an offset. Such a time is used only when the configured URL names the zone in its fragment, `#tz=<IANA zone>` (never sent to the page). Without it the start is the first observation (`started_inferred`) and the end the time the fix was seen. ix.br runs Cachet 2 on Brasilia time: on 2026-12-04 the `duration` field of its newest incident matched `occurred_at` read as UTC-3, so the catalog sets `#tz=America/Sao_Paulo`. Cachet does not document a public rate limit for version 2; version 3 limits the API to 300 requests per minute by default (`cachet.api_rate_limit`).

**Generic feeds (`rss`, `atom`, `backend/internal/discovery/statusfeeds.go`).** Some feeds post one item per update ("Investigating: ...", "Update: ...", "Resolved: ..."), others one item per incident whose text lists the updates newest first (the `history.rss` of Statuspage). The connector groups the items of one thread into one incident:

1. a guid with an update suffix (`<incident>#<update>` or `<incident>_<unix time>`) names the thread;
2. else a link to one incident: not the start page, and not shared by items of three or more different titles (then it is an index page);
3. else the categories of the item (the components) and the title stem: the title without status words before (`Resolved:`, `Update -`, `[Investigating]`, `RESOLVED:`, `Service is operating normally:`) or after it (`(Resolved)`, `- Monitoring`), in lower case.

The items of a thread are read in time order (without times, in reverse feed order). An item ends the incident when its title starts or ends with a resolving word (resolved, completed, closed, fixed, recovered, postmortem), when its text starts with one, also after a date as in Statuspage feeds ("Dec 3, 12:40 UTC Resolved - ..."), or when its text has no status word at its start and says within 300 characters that the incident or issue has been resolved. A later item of the same thread opens a new incident. The status is the status word of the newest item (investigating, identified, monitoring, update, ...), else `open`; the title is the title stem of the first item. The id is the thread and the unix time of the first item (`link:https://.../incidents/42@1796296800`, `title:Network|packet loss in fsn1@...`). When the first item drops out of the feed, the open row of the same thread keeps its id and start. A row from before the grouping, with the guid or link of one item as id, is taken over by the incident that contains that item. `raw.thread` holds the thread and `raw.updates` up to 50 items (guid, title, link, time, status word); the text of an item is only read for its status word and never stored. An open incident that is no longer listed gets `raw.missing_since` and is resolved (inferred) only when it stays missing for `feed_vanish_minutes` (config of `status_pages`, default 60), also while the feed answers 304; listed again, the mark is removed.

Limits: the grouping relies on the words and links a feed uses; an update whose title changes and that has neither a thread guid nor an incident link starts a new incident. The AWS feed is documented as "subject to changes". Fixtures: real answers where a page had data, otherwise built from the documentation and marked as such (`backend/internal/discovery/testdata/statusformats/SOURCE.txt`).

## UN/LOCODE (UNECE)

- **Provides:** The United Nations Code for Trade and Transport Locations: five-character codes for ports, airports, cities and other trade locations, with name, subdivision, function, status, IATA code and coordinates.
- **API or download URL:** New official site https://unlocode.unece.org/ with downloads at https://unlocode.unece.org/publications . Latest production release there: "UN/LOCODE 2025-1" (labelled January 2025), download `https://opensource.unicc.org/un/unece/uncefact/vocab-locode/-/jobs/artifacts/2025-1/download?job=package-release`. Continuously updated pre-release: `https://unlocode.unece.org/downloads/unlocode-latest.zip` (HTTP 200, `application/zip`, about 13 MB, `Last-Modified` 2026-11-05). SKOS vocabulary (alpha): `https://unlocode.unece.org/downloads/unlocode-skos-latest.zip`. Source repository (UNICC GitLab, public): https://opensource.unicc.org/un/unece/uncefact/vocab-locode with the live per-country CSVs in `locodes/`. No query API is documented.
- **Authentication:** None.
- **Documented rate limits:** None documented. The download is served with `Cache-Control: max-age=600` and an `ETag`.
- **License and terms:** Two statements on the same site that contradict each other. (1) Footer of every page of https://unlocode.unece.org/ : "All UN/CEFACT standards are free to use under CC By 4.0 license", and the footer lists LOCODE among the UN/CEFACT standards. (2) Terms and Conditions (https://unlocode.unece.org/terms/): "The United Nations grants permission to Users to visit the Site and to download and copy the information, documents and materials (collectively, "Materials") from the Site for the User's personal, non-commercial use, without any right to resell or redistribute them or to compile or create derivative works therefrom, subject to the terms and conditions outlined below, and also subject to more specific restrictions that may apply to specific Material within this Site." In addition the GitLab repository carries a `LICENSE` file with the GNU GPL version 3 (GitLab detects "GNU General Public License v3.0 or later"). The README does not say whether that covers the data or only the tooling.
- **Required attribution:** None specified. No attribution wording is given. If CC BY 4.0 applies, credit to UNECE is required by the license. Copyright line on the site: "© 2026 United Nations Economic Commission for Europe".
- **Commercial use:** `unknown`. The footer says "free to use under CC By 4.0 license", the terms on the same site limit use to "personal, non-commercial use, without any right to resell or redistribute". The site does not say which statement wins for the code list. Get a written confirmation from UNECE (mailing list named on the site: unlocode@gaggle.email) before a commercial feature depends on it.
- **Automated access:** Not verified. The terms do not mention automated access. A stable "latest" URL exists, which suggests scripted downloads are expected, but no text says so.
- **Update cadence:** Official releases are described as biannual ("Official biannual UN/LOCODE publication"). In practice the newest production release on the check date was 2025-1, and its Git tag was created in May 2026 (tag 2024-2 in February 2026). The pre-release is updated continuously, last on 2026-11-05.
- **How NetPulse uses it:** Not used. The statements about its license contradict each other, so nothing is imported or bundled. Location codes in node names do not come from this list.
- **Checked:** 2026-12-03
- **Notes:**
  - Not verified: https://unece.org/trade/uncefact/unlocode and the legacy directory https://service.unece.org/trade/locode/ returned HTTP 403 (bot protection). It is unknown whether the old `loc<yy><n>csv.zip` files are still published there. The general UN terms page https://www.un.org/en/about-us/terms-of-use also returned 403. The text on unlocode.unece.org/terms appears to be the standard UN wording.
  - File formats named in the docs (https://unlocode.unece.org/docs/data-attributes): CSV in three parts, TXT, MS Access, SKOS. The content of the ZIP files was not downloaded and not inspected. File names, encoding and delimiter are not documented: not verified.
  - Columns of the publication files, in order: `Change`, `Country`, `Location`, `Name`, `NameWoDiacritics`, `SubDiv`, `Function`, `Status`, `Date` (YYMM), `IATA`, `Coordinates`, `Remarks`. The LOCODE is `Country` + `Location`.
  - Coordinates use `ddmmN dddmmE` (degrees and minutes, no seconds), for example `4230N 00131E`. The resolution is one minute of arc. Whether every row has coordinates was not checked.
  - Pin a release tag for reproducible syncs. The "latest" ZIP is a pre-release that "may be used prior to the biannual release".
  - Send `If-None-Match` or `If-Modified-Since`. A daily or weekly check is enough.

## IANA (root zone data, root servers, special-purpose registries)

- **Provides:** (a) The Root Zone Database (TLD registry: TLD, type, manager) plus machine-readable files: the list of delegated TLDs, a JSON TLD registry and the full root zone file. (b) The 13 root server names with IPv4 and IPv6 addresses and operators, and the root hints file. (c) The special-purpose registries: IPv4 Special-Purpose Address Space, IPv6 Special-Purpose Address Space, Special-Purpose AS Numbers. Related but not IANA: root-servers.org publishes the list of root server instances (sites, status, IPv4/IPv6 flags) per root letter.
- **API or download URL:**
  - Root Zone Database (HTML): https://www.iana.org/domains/root/db
  - File index page: https://www.iana.org/domains/root/files
  - TLD list (ASCII): https://data.iana.org/TLD/tlds-alpha-by-domain.txt
  - TLD registry (JSON): https://data.iana.org/TLD/v1/tlds.json (listed on the file index page, not opened)
  - Root zone file: https://www.internic.net/domain/root.zone (about 2.2 MB)
  - Root hints: https://www.internic.net/domain/named.root (about 3.3 KB)
  - Root servers (HTML): https://www.iana.org/domains/root/servers
  - IPv4 special registry CSV: https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry-1.csv
  - IPv6 special registry CSV: https://www.iana.org/assignments/iana-ipv6-special-registry/iana-ipv6-special-registry-1.csv
  - Special-purpose AS numbers CSV: https://www.iana.org/assignments/iana-as-numbers-special-registry/special-purpose-as-numbers.csv
  - Each registry also exists as `.xml`, `.txt` and `.xhtml` under the same directory (for example `iana-ipv4-special-registry.xml`).
  - root-servers.org per letter: `https://root-servers.org/root/<LETTER>/json/` and `https://root-servers.org/root/<LETTER>/yaml/` (A to M), archive at https://root-servers.org/archives/
- **Authentication:** None. All files answered HTTP 200 without credentials.
- **Documented rate limits:** None documented. The IANA file index page, the registry pages and root-servers.org state no polling limit and no request about polling frequency. Observed cache headers only: `Cache-Control: max-age=600` on the TLD list, `max-age=420` on the InterNIC files, `max-age=3600` on the registry CSVs.
- **License and terms:**
  - Special-purpose registries (c): "Licensing Terms", Joint Statement of IANA and IETF dated 10 November 2021 (https://www.iana.org/help/licensing-terms). Quote: "IANA and IETF intend that the Protocol Registries may be freely used by any party for any purpose." and "any applicable rights that they may have in the Protocol Registries are subject to the Creative Commons CC0 1.0 dedication". Scope: "the technical protocol registry data directly linked at either https://www.iana.org/protocols or https://www.ietf.org/assignments/; it does not include any other material on or linked from those pages". All three special registries are listed on https://www.iana.org/protocols.
  - Root zone data (a) and root hints (b): not verified. The CC0 statement is limited to the Protocol Registries and does not name the Root Zone Database, the TLD list, `root.zone` or `named.root`. The file index page states no license. The only linked terms are the ICANN Terms of Service (https://www.icann.org/privacy/tos, last updated 12 June 2020), which say: "Your use of the Platform grants you no right or license to reproduce or otherwise use any intellectual property belonging to our organization or other third parties." These terms mention neither iana.org nor internic.net by name and say nothing on automated access.
  - root-servers.org: not verified. The home page and the FAQ contain no license, copyright or terms statement.
- **Required attribution:** none specified (CC0 for the registries, nothing stated for the root zone files or for root-servers.org).
- **Commercial use:** `allowed` for the special-purpose registries, based on "may be freely used by any party for any purpose" and CC0 1.0. `unknown` for the Root Zone Database, TLD list, root zone file and root hints, because no license statement covers them. `unknown` for root-servers.org, because it publishes no terms.
- **Automated access:** not verified. No IANA or root-servers.org page states a policy for unattended polling. Technically all URLs work without credentials. The named.root header says the file is "made available by InterNIC under anonymous FTP".
- **Update cadence:** Not documented on the official pages. Observed on 2026-12-03: TLD list header `# Version 2026120300, Last Updated Thu Dec  3 07:07:01 2026 UTC` (regenerated daily). `root.zone` Last-Modified 2026-12-03 18:47 GMT. `named.root` content "last update: November 12, 2026, related version of root zone: 2026111201" (content changes rarely, the file timestamp changes with the zone). IPv4 and IPv6 special registries "Last Updated 2025-10-09". Special-purpose AS numbers "Last Updated 2015-08-07". Registries change only when an RFC changes them (registration procedure: IETF Review).
- **How NetPulse uses it:** Connector `iana_root`. It reads `named.root` (the 13 root servers with their addresses, as `dns_root` entities) and `root.zone` (one `dns_tld` entity per delegated TLD with its name servers and whether it has a DS record). Two conditional requests per run. It reports changed root server addresses and added, removed and redelegated TLDs in the details of the run. It proposes no targets. **Default: disabled**, although no credentials are needed: no license statement was found for the root zone files and no statement about automated retrieval. An administrator who accepts that can enable it, every 24 hours. The special-purpose address registries (CC0) are not fetched: the ranges are written into the address guard (`backend/internal/notify/safedial`) by hand.
- **Checked:** 2026-12-03
- **Notes:**
  - TLD list: first line is a `#` comment with version and timestamp, then one upper-case TLD per line.
  - Registry CSV header: `Address Block,Name,RFC,Allocation Date,Termination Date,Source,Destination,Forwardable,Globally Reachable,Reserved-by-Protocol`. Fields contain quoted commas and doubled quotes (for example `"""This network"""`, `"[RFC 791, Section 3.2]"`), so use a real CSV parser. AS CSV header: `AS Number,Reason for Reservation,Reference`.
  - The file name of the IPv4 and IPv6 CSV ends in `-1.csv`. The XML form holds the whole registry in one file.
  - Send `If-Modified-Since` or `If-None-Match`. All files return `Last-Modified` and `ETag`.
  - root-servers.org JSON has keys such as `ASN`, `IPv4`, `IPv6`, `Operator`, `Sites`. It answers with `Cache-Control: no-store`. There is no single combined file, fetch 13 documents.
  - The IANA root servers page links to root-servers.org for instance locations. IANA itself lists only the 13 names and addresses.

## RIR delegation statistics (RIPE NCC, ARIN, APNIC, LACNIC, AFRINIC, NRO)

- **Provides:** One pipe-separated text file per registry with every IPv4 block, IPv6 block and AS number the registry holds, with country code, date, status (allocated, assigned, available, reserved) and an opaque holder id. The NRO file combines all five registries plus IANA.
- **API or download URL:** See the tables below. Format reference: "RIR Statistics Exchange Format", https://ftp.ripe.net/pub/stats/ripencc/RIR-Statistics-Exchange-Format.txt (copies at https://ftp.lacnic.net/pub/stats/lacnic/RIR-Statistics-Exchange-Format.txt and https://ftp.afrinic.net/pub/stats/afrinic/RIR-Statistics-Exchange-Format.txt). Overview page: https://www.nro.net/about/rirs/statistics/
- **Authentication:** None. The format document says: "Data will be publicly visible and will not require access control (world-readable)."
- **Documented rate limits:** None documented by any of the five RIRs or the NRO.
- **License and terms:** No common license. Each registry sets its own conditions, see the tables. The format document itself contains no conditions of use. The NRO overview page states no terms for the files.
- **Required attribution:** none specified by APNIC, LACNIC, AFRINIC, ARIN or the NRO. RIPE NCC: its general copyright statement requires that materials "are properly identified as RIPE NCC documents" (see table).
- **Commercial use:** Differs per registry. `allowed` for APNIC, LACNIC and AFRINIC. `unknown` for ARIN, RIPE NCC and the NRO combined file. Reasons in the tables.
- **Automated access:** yes with conditions. The format document says the `-latest` name exists "to permit automatic fetching of the current data via a persistent URL, in systems jobs, or in browser bookmarks or other stored form." That is a format rule, not a usage license. No registry states a polling limit. One download per file per day matches the publication cycle.
- **Update cadence:** Daily. Format document: "This file is to be produced daily. The last time of any record for the file is 23:59:59 in the local time zone of the producing RIR." and "Data will be lodged within 3 business days (locally for each RIR) of the date of the file". NRO page: "contains a daily updated report of the distribution of Internet number resources".
- **How NetPulse uses it:** Connector `rir_stats`. It downloads the combined NRO file with one conditional request, checks it (record count against the header, share of malformed lines) and writes for every assigned or allocated AS number the country and the registry into `autonomous_systems`. IP address blocks are not imported. **Default: enabled**, every 24 hours: no credentials, and the format specification says the `-latest` files exist "to permit automatic fetching". The row is stored as `unknown`, because ARIN, the RIPE NCC and the NRO publish no terms for the file. An operator with a commercial deployment decides whether that is enough.
- **Checked:** 2026-12-03
- **Notes:**
  - Record format (extended): `registry|cc|type|start|value|date|status|opaque-id[|extensions...]`. For `ipv4` the value is "the count of hosts for this range. This count does not have to represent a CIDR range." For `ipv6` it is the CIDR prefix length. For `asn` it is the count of AS numbers from the start value.
  - The format document warns: "The opaque-id is not guaranteed to be constant between versions of the file." Do not store it as a stable key.
  - The format document on `cc`: "This value can therefore not be reliably used to map IP addresses to countries." It also lists the non-ISO codes `AP`, `EU`, `UK`.
  - Header: one version line `2|registry|serial|records|startdate|enddate|UTCoffset`, then one summary line per type (`registry|*|type|*|count|summary`). Lines starting with `#` are comments. Blank lines are allowed.
  - Observed quirks: the RIPE NCC serial is a Unix timestamp and its start date is `19700101`. Dates can be `00000000` (stated in the format document). The NRO file uses `ZZ` as country code for IANA reserved records and carries a ninth field (for example `e-stats`, `iana`).
  - Every registry publishes a `.md5` next to the file. APNIC and AFRINIC also publish `.asc` signatures. The NRO directory has `.md5` and `.sha256`.
  - All READMEs warn that the country code shows where a resource was first allocated or assigned. APNIC: "It is not intended that these reports be considered as an authoritative statement of the location in which any specific resource may currently be in use."
  - The readme the NRO page links to (https://www.nro.net/wp-content/uploads/nro-extended-stats-readme5.txt) returned HTTP 404 on 2026-12-03.
  - Listing timestamps differ per server and state no time zone. Do not assume a fixed publication hour.

### RIPE NCC

| Item | Value |
| --- | --- |
| URL | https://ftp.ripe.net/pub/stats/ripencc/delegated-ripencc-extended-latest (17 MB, also `.txt` and `.md5`) |
| Terms | No conditions of use in the directory. `_README` points to `_README-ripe-stats.txt` for "the conditions for its use", but that file only describes the layout. General RIPE NCC Copyright Statement (https://www.ripe.net/about-us/legal/copyright-statement/) applies to "any materials contained on any webpages whose domain name include the domain name ripe.net". |
| Commercial use | `unknown`. The copyright statement allows use "for private purposes, for public non-commercial purpose, for research, for educational or demonstration purposes, or if the materials in question specifically state that use of the material is permissible, and provided the RIPE NCC Materials are not modified and are properly identified as RIPE NCC documents." It forbids use "for advertising or marketing purposes" without written authorisation. It does not mention the statistics files. Commercial use is not verified, ask RIPE NCC before a commercial launch. |
| Automated daily download | Not stated in any terms. The format document hosted in the same directory describes automatic fetching of the `-latest` file. `robots.txt` on ftp.ripe.net lists three disallowed paths, none of them under `/pub/stats/`. |
| Observed | Listing timestamp 02-Dec-2026 23:12. |

### ARIN

| Item | Value |
| --- | --- |
| URL | https://ftp.arin.net/pub/stats/arin/delegated-arin-extended-latest (13 MB, `.md5` next to it). Archive: https://ftp.arin.net/pub/stats/arin/archive/ |
| Terms | Not verified. `README`, `README-EXTENDED-STATS-ADVISORY` and `ARIN-STATS-FORMAT-CHANGE.txt` contain no conditions of use. The page https://www.arin.net/reference/research/statistics/nro_stats/ says the files "are available for use via HTTPS" and states no conditions. The ARIN Whois Terms of Use (https://www.arin.net/resources/registry/whois/tou/) cover the Whois service and do not mention the statistics files. The general ARIN Terms of Service page (https://account.arin.net/public/terms-of-service) did not render without JavaScript and was not read. |
| Commercial use | `unknown`. No statement found that grants or restricts commercial use of the statistics file. |
| Automated daily download | Not stated in any terms. ARIN's README contains the format document with the "automatic fetching" sentence. |
| Observed | Listing timestamp 03-Dec-2026 14:00. ARIN publishes only the extended format since 14 August 2013. The README is an older copy of the format document (registry list without afrinic). |

### APNIC

| Item | Value |
| --- | --- |
| URL | https://ftp.apnic.net/stats/apnic/delegated-apnic-extended-latest (9.3 MB, `.md5` and `.asc` next to it) |
| Terms | "Conditions of use" in https://ftp.apnic.net/stats/apnic/README-EXTENDED.TXT (version 2.3, 14 March 2013) and README.TXT: "The files are freely available for download and use on the condition that APNIC will not be held responsible for any loss or damage arising from the use of the information contained in these reports." |
| Commercial use | `allowed`. The only condition on "download and use" is the liability waiver. No restriction by purpose. |
| Automated daily download | Not addressed explicitly. The README describes "daily summary reports" and the `-latest` name. No limit stated. |
| Observed | Listing timestamp 2026-Dec-04 01:15 (server local time). The README link to the format page is marked "BROKEN LINK" by APNIC itself. |

### LACNIC

| Item | Value |
| --- | --- |
| URL | https://ftp.lacnic.net/pub/stats/lacnic/delegated-lacnic-extended-latest (4.4 MB, `.md5` next to it) |
| Terms | https://ftp.lacnic.net/pub/stats/lacnic/disclaimer.txt: "The files are freely available for download and use on the condition that LACNIC will not be held responsible for any loss or damage arising from the use of the information contained in these reports." |
| Commercial use | `allowed`. Same wording as APNIC, the only condition is the liability waiver. |
| Automated daily download | Not addressed explicitly. README: "This directory contains daily summary reports". No limit stated. |
| Observed | Listing timestamp 2026-12-03 00:02. |

### AFRINIC

| Item | Value |
| --- | --- |
| URL | https://ftp.afrinic.net/pub/stats/afrinic/delegated-afrinic-extended-latest (1.0 MB, `.md5` and `.asc` next to it) |
| Terms | "Conditions of use" in https://ftp.afrinic.net/pub/stats/afrinic/README-EXTENDED.txt (version 2.00, September 2012): "The files are freely available for download and use on the condition that AFRINIC will not be held responsible for any loss or damage arising from the use of the information contained in these reports." |
| Commercial use | `allowed`. The only condition is the liability waiver. |
| Automated daily download | Not addressed explicitly. The README describes "daily summary reports" and the `-latest` name. No limit stated. |
| Observed | Listing timestamp 2026-12-03 00:07. |

### NRO combined file

| Item | Value |
| --- | --- |
| URL | https://ftp.ripe.net/pub/stats/ripencc/nro-stats/latest/nro-delegated-stats (55 MB, `.md5` and `.sha256` next to it). Dated copies under https://ftp.ripe.net/pub/stats/ripencc/nro-stats/ |
| Terms | Not verified. https://www.nro.net/about/rirs/statistics/ links the file and states no terms. Footer: "© 2026 The Number Resource Organization." The file is hosted on ftp.ripe.net, so the RIPE NCC copyright statement may apply. |
| Commercial use | `unknown`. No terms published for the combined file. The safest reading is that each record stays under the terms of its source registry. |
| Automated daily download | Not stated. The directory is rebuilt once per day (listing timestamp 03-Dec-2026 12:05). |
| Observed | Version line `2|nro|20261203|777061|19821213|20261203|+0000`. The same directory also holds `delegated-iana`, `combined-stat`, `merged-stat`, `conflicts`, `overclaimed`, `unclaimed`. |

## DB-IP Lite

- **Provides:** Three free IP databases: IP to Country Lite, IP to City Lite, IP to ASN Lite. DB-IP describes them as "subsets of the commercial databases with reduced coverage and accuracy."
- **API or download URL:** Overview https://db-ip.com/db/lite.php . Download pages https://db-ip.com/db/download/ip-to-city-lite and https://db-ip.com/db/download/ip-to-asn-lite (the country page follows the same scheme, not opened). File URL pattern, seen for December 2026: `https://download.db-ip.com/free/dbip-{country|city|asn}-lite-YYYY-MM.{csv|mmdb}.gz`, for example https://download.db-ip.com/free/dbip-city-lite-2026-12.mmdb.gz
- **Authentication:** None. The file URLs answered HTTP 200 to a HEAD request without credentials. The download page shows a checkbox "I agree with the licensing terms" that is enforced only by a script in the page.
- **Documented rate limits:** None documented.
- **License and terms:** Creative Commons Attribution 4.0 International (stated on https://db-ip.com/db/lite.php and on each download page, for example https://db-ip.com/db/download/ip-to-city-lite). Quote: "The free IP to City Lite database by DB-IP is licensed under a Creative Commons Attribution 4.0 International License." and "You are free to use this IP to City Lite database in your application, provided you give attribution to DB-IP.com for the data." CC BY 4.0 allows use, modification and redistribution with attribution.
- **Required attribution:** "In the case of a web application, you must include a link back to DB-IP.com on pages that display or use results from the database." Snippet given by DB-IP: `<a href='https://db-ip.com'>IP Geolocation by DB-IP</a>`
- **Commercial use:** `allowed`. CC BY 4.0 has no non-commercial clause and the page says "You are free to use this IP to City Lite database in your application". The pages do not mention commercial use of the Lite files separately.
- **Automated access:** not verified. No credentials are needed and the license permits copying, but no DB-IP page states that scripted downloads of the free files are welcome or limited.
- **Update cadence:** Monthly. Quote: "Our IP to City Lite database is updated monthly and available in CSV and MMDB formats." The December 2026 files have `Last-Modified: Tue, 01 Dec 2026 06:48 GMT`.
- **How NetPulse uses it:** Not fetched by discovery. IP geolocation is the job of `backend/internal/geoip`, which reads a database file the operator installs. DB-IP Lite is the file to prefer because of its license (CC BY 4.0, no account). Pages that show a location derived from it must carry the attribution link.
- **Checked:** 2026-12-03
- **Notes:**
  - The file name changes every month. Build the URL from the current year and month and fall back to the previous month if the new file is not there yet (the December file appeared at 06:48 GMT on the first).
  - Sizes on 2026-12-03: city MMDB 119.5 MB, city CSV 635.3 MB (7,524,275 records), country MMDB about 4.2 MB gzipped, ASN MMDB about 5.3 MB gzipped. Files are gzip, not tar.
  - The download pages list MD5 and SHA1 checksums per file.
  - The attribution link must be on every page that shows or uses results, not only on an imprint page.

## MaxMind GeoLite2 (now named "GeoLite")

- **Provides:** Free GeoLite Country, GeoLite City and GeoLite ASN databases, plus GeoLite Country and City web services. The EULA says: "Due to rebranding 'GeoLite' may be used with the same meaning as 'GeoLite2'."
- **API or download URL:** Docs https://dev.maxmind.com/geoip/geolite2-free-geolocation-data and https://dev.maxmind.com/geoip/updating-databases . Downloads use per-database permalinks from the account portal ("Download Databases", "Get Permalink(s)"). Documented example for the paid product: `https://download.maxmind.com/geoip/databases/GeoIP2-City-CSV/download?suffix=zip`. The exact GeoLite permalinks (edition IDs such as `GeoLite2-City`) are not verified, they are only visible after login. MaxMind also offers the GeoIP Update program for binary databases.
- **Authentication:** MaxMind account and license key required. Quote: "Provide your account ID and your license key using Basic Authentication to authenticate."
- **Documented rate limits:** "GeoLite users are limited to 30 database downloads per day." Knowledge base: "Every account is limited to 1,000 total direct downloads (30 for GeoLite accounts) in a 24-hour period." and "Requests to check for updated databases do not count against the daily download limit." Web service: "GeoLite web service users are limited to 1000 lookups per day per service."
- **License and terms:** GeoLite End User License Agreement, updated February 12, 2026 (https://www.maxmind.com/en/geolite2/eula, redirects to https://www.maxmind.com/en/geolite/eula). It incorporates the Creative Commons Attribution-ShareAlike 4.0 International License for copyrightable elements and grants "a non-exclusive, non-transferable limited license to access and use the Services for your own internal business purposes." It forbids disclosure to third parties beyond what the Creative Commons license permits without MaxMind's prior written consent, forbids use for FCRA-type eligibility decisions, and forbids use "for the purpose of identifying or locating a specific household, individual, or street address."
- **Required attribution:** "You must provide attribution of your use to MaxMind". Example given in the EULA: "This product includes GeoLite Data created by MaxMind, available from https://www.maxmind.com." The knowledge base asks for it "in all advertising and documentation mentioning features of or use of GeoLite data". An HTML snippet is not verified on the pages read.
- **Commercial use:** `restricted`. The EULA limits the extra license to "your own internal business purposes". The knowledge base (https://support.maxmind.com/knowledge-base/articles/sell-or-display-data-from-geolite-databases-and-web-services) says the EULA also allows "to build applications that are available to users outside your company or organization, or to display that data to users outside your organization, as long as you attribute the data to MaxMind." It continues: "If you would like to sell data from the GeoLite databases or web services, or applications that include them, and you do not want to include an attribution, you will need a GeoLite Commercial License." So a commercial product is possible with attribution, share-alike and the 30-day deletion duty. The docs add that GeoLite City "is not recommended for commercial use cases."
- **Automated access:** no. Unattended downloads are supported and recommended, but only with account ID and license key.
- **Update cadence:** Knowledge base (https://support.maxmind.com/knowledge-base/articles/download-and-update-maxmind-databases): GeoLite ASN "Every weekday (Monday through Friday)", GeoLite City and GeoLite Country "Every Tuesday and Friday". MaxMind advises to check the `Last-Modified` header instead of relying on a schedule.
- **How NetPulse uses it:** Not fetched by discovery and not bundled. An operator can install the file for `backend/internal/geoip` under an own MaxMind account and then has to follow the EULA, including the rule to delete old copies within 30 days.
- **Checked:** 2026-12-03
- **Notes:**
  - Deletion duty, EULA section 6: "You shall cease use of and destroy (i) any old versions of the Services within thirty (30) days following the release of the updated GeoLite Databases; and (ii) all Services immediately upon termination of the license under this Agreement. Upon request, you shall provide MaxMind with written confirmation of such destruction." The docs phrase it as: "you must delete GeoLite databases within 30 days of a new release." The EULA makes no exception for backups or old build artefacts.
  - Redistribution: third parties who receive the data must be bound to "the same or substantially similar contractual duties", including the update and deletion duty. Share-alike applies through CC BY-SA 4.0.
  - Downloads redirect to presigned URLs on `mm-prod-geoip-databases.a2649acb697e2c09b632799562c076f2.r2.cloudflarestorage.com`. The docs say: "You should make sure that your HTTP client follows redirects".
  - Use a HEAD request on the permalink and compare `Last-Modified` before downloading. HEAD does not count against the 30 per day.
  - Formats: binary MMDB (gzip archive) and CSV (zip). "MaxMind does not provide support for our GeoLite databases and web services."
  - MaxMind may change the terms. An amendment becomes binding 30 days after posting or on notice.
  - Not verified: an official HTML attribution snippet, and what happens when the 30 downloads are exceeded.

## IPinfo Lite

- **Provides:** Country-level geolocation and ASN data for IPv4 and IPv6. Database fields: `network`, `country`, `country_code`, `continent`, `continent_code`, `asn`, `as_name`, `as_domain`. No city, no coordinates. Available as database download and as API.
- **API or download URL:** Product page https://ipinfo.io/lite . Database docs https://ipinfo.io/developers/ipinfo-lite-database . Downloads: `https://ipinfo.io/data/ipinfo_lite.mmdb?token=$TOKEN`, `https://ipinfo.io/data/ipinfo_lite.csv.gz?token=$TOKEN`, `https://ipinfo.io/data/ipinfo_lite.json.gz?token=$TOKEN`, `https://ipinfo.io/data/ipinfo_lite.parquet?token=$TOKEN`. API (https://ipinfo.io/developers/lite-api): `https://api.ipinfo.io/lite/<ip>?token=$TOKEN`, `/lite/me` for the caller.
- **Authentication:** API token required for downloads and API calls (every documented URL carries `?token=$TOKEN`). A free account is needed to get a token. The page says "no credit card required".
- **Documented rate limits:** "No monthly fees, no credit card required, and unlimited API requests." API docs: "The API has no daily or monthly limit and provides unlimited access." Bulk endpoint: "can enrich up to 1,000 requests per call." No limit is documented for database downloads.
- **License and terms:** Creative Commons Attribution-ShareAlike 4.0 International (stated on https://ipinfo.io/lite and on https://ipinfo.io/developers/ipinfo-lite-database , license text https://creativecommons.org/licenses/by-sa/4.0/). Quote: "IPinfo Lite is released under the Creative Commons Attribution-ShareAlike 4.0 International License, which allows you to freely use and incorporate the data into commercial and non-commercial applications. The only requirement is that you provide attribution to IPinfo as your data source." Share-alike means that an adapted database you publish must carry the same license. The IPinfo Terms of Service (https://ipinfo.io/terms-of-service) were not read, so extra account terms are not verified.
- **Required attribution:** Docs page: "Simply credit IPinfo as your data source by including a link to our website on your platform." Snippet given there: `<p>IP address data powered by <a href="https://ipinfo.io">IPinfo</a></p>`. Product page wording: "placing a link to IPinfo on your website, application, or documentation mentioning 'IP address data is powered by IPinfo'".
- **Commercial use:** `allowed`. Based on the sentence "allows you to freely use and incorporate the data into commercial and non-commercial applications."
- **Automated access:** no. Automated use is expected ("Data updates every 24 hours", curl examples), but every request needs a token.
- **Update cadence:** Daily. Quotes: "Data updates every 24 hours" and "Our data is refreshed daily". The docs page showed "Last Updated: Dec 3, 2026 | Lines: 4,589,512".
- **How NetPulse uses it:** Not fetched by discovery. It is an alternative file for `backend/internal/geoip`. It needs a token, and CC BY-SA 4.0 applies to data derived from it.
- **Checked:** 2026-12-03
- **Notes:**
  - Sizes on 2026-12-03: MMDB 23.91 MB, CSV 25.71 MB gzipped, JSON 29.74 MB gzipped, Parquet 27.16 MB. The MMDB is not compressed.
  - The token sits in the query string. Keep it out of logs and error messages.
  - The docs page also lists older free files under `https://ipinfo.io/data/free/` (`country_asn`, `country`, `asn`). Use the `ipinfo_lite` files.
  - All schema fields are typed TEXT. `asn` has the form `AS13335`.
  - Sample files without token: `https://ipinfo.io/data/sample/ipinfo_lite.csv`, `.json`, `.mmdb`.

## GeoNames

- **Provides:** A gazetteer of more than eleven million place names with coordinates, population, administrative divisions and alternate names in many languages, plus country information.
- **API or download URL:** Daily dump files at https://download.geonames.org/export/dump/ (layout in `readme.txt` there). NetPulse uses `countryInfo.txt`, `cities5000.zip` ("all cities with a population > 5000 or PPLA (ca 50.000)"), `admin1CodesASCII.txt` ("names in English for admin divisions") and `alternateNamesV2.zip` (alternate names with language codes, 205 MB zipped). Web services at `api.geonames.org` need an account and are not used.
- **Authentication:** None for the dump files.
- **Documented rate limits:** None for the dump files.
- **License and terms:** `readme.txt` of the dump, verbatim: "This work is licensed under a Creative Commons Attribution 4.0 License, see https://creativecommons.org/licenses/by/4.0/ The Data is provided "as is" without warranty or any representation of accuracy, timeliness or completeness."
- **Required attribution:** CC BY 4.0: name GeoNames as the source with a link to https://www.geonames.org and the licence, and say that the data was changed. NetPulse states it in the header of each generated file, in `backend/internal/geo/NOTICE.md` and in this document.
- **Commercial use:** `allowed` under CC BY 4.0 with attribution.
- **Automated access:** Not needed. The files are downloaded by hand once per update of the bundled tables.
- **Update cadence:** The dump is rebuilt daily. The bundled tables change only when someone runs the generators again.
- **How NetPulse uses it:** Two tables compiled into the server, neither fetched at runtime.
  - `backend/internal/geo/countries.csv` (`gen_countries.go`): country name, continent and area for the coverage score, see `coverage-score.md`.
  - `backend/internal/geo/cities.tsv.gz` (`gen_cities.go`, downloaded 2026-12-04, 70156 places, 1.5 MB): GeoNames id, name, ASCII name, country, name of the first-level division, coordinates rounded to four decimals, population, and the German and English alternate names that differ from the name (no historic or colloquial names). It backs `GET /api/admin/v1/geo/cities` and the `city_id` of the node action `set_location` in the Operations Center. The public API does not offer the search. cities5000 instead of cities15000 (34258 places, 0.8 MB): many data center towns, such as Falkenstein (Vogtland) and Gravelines, have fewer than 15000 inhabitants.
- **Checked:** 2026-12-05
- **Notes:**
  - Changes made by the generators: columns dropped, coordinates rounded, alternate names filtered by language, admin1 codes replaced by their names, rows sorted by country and id. These are the changes the CC BY attribution has to mention.
  - The `name` column is the name GeoNames prefers, often the English one (Munich, Vienna) and sometimes the local one (Köln). The search also matches the German and English alternate names, the stored node city is always `name`.

## Natural Earth

- **Provides:** Public domain vector and raster map data at 1:10m, 1:50m and 1:110m: countries, boundaries, coastlines, land, ocean, lakes, rivers, populated places and more.
- **API or download URL:** Download index https://www.naturalearthdata.com/downloads/ . CDN pattern verified for one file: `https://naciscdn.org/naturalearth/{10m|50m|110m}/{cultural|physical}/<theme>.zip`, for example https://naciscdn.org/naturalearth/110m/cultural/ne_110m_admin_0_countries.zip (HTTP 200). Full packages, for example https://naciscdn.org/naturalearth/packages/natural_earth_vector.zip (linked on the download index, not requested).
- **Authentication:** None.
- **Documented rate limits:** None documented.
- **License and terms:** Public domain, "Terms of Use" (https://www.naturalearthdata.com/about/terms-of-use/). Quote: "All versions of Natural Earth raster + vector map data found on this website are in the public domain. You may use the maps in any manner, including modifying the content and design, electronic dissemination, and offset printing." Nothing is forbidden. The authors "are not responsible for any problems relating to accuracy, content, design, and how it is used."
- **Required attribution:** none specified. Quote: "No permission is needed to use Natural Earth. Crediting the authors is unnecessary." Suggested if you wish to cite: short text "Made with Natural Earth." Long text "Made with Natural Earth. Free vector and raster map data @ naturalearthdata.com."
- **Commercial use:** `allowed`. Quote: the authors "renounce all financial claim to the maps and invites you to use them for personal, educational, and commercial purposes."
- **Automated access:** not verified as a stated policy. The terms cover the data and say nothing about scripted downloads from the site or the CDN. No credentials are needed. The data is static, one download per release is enough.
- **Update cadence:** Irregular releases, no schedule published. The 1:110m cultural page shows "version 5.1.1" for most themes and notes: "Version number indicates the update cycle when that theme was last updated." The countries file on the CDN has `Last-Modified: 13 May 2022`. The site offers an announcement list for new versions.
- **How NetPulse uses it:** Not fetched by the controller. It is the data set that may be shipped as a map base layer without conditions. Discovery does not use it.
- **Checked:** 2026-12-03
- **Notes:**
  - Files are zipped shapefiles (`.shp`, `.dbf`, `.prj` and more). Packages also exist as SQLite and GeoPackage.
  - The download links on the theme pages have the form `https://www.naturalearthdata.com/http//www.naturalearthdata.com/download/110m/cultural/ne_110m_admin_0_countries.zip`. A HEAD request to that form returned HTTP 500. Use the naciscdn.org URL.
  - Vendor the files into the build instead of fetching at runtime. Record the version number.
  - The terms page also prints releases from data donors (The Washington Post, European Commission JRC). They grant Natural Earth a license and disclaim warranty. They do not change the public domain statement for users.
  - The 1:110m cultural page describes the country file as showing who controls a territory (de facto) rather than de jure. Check disputed areas before showing borders on a public globe.

## NASA Blue Marble Next Generation and Black Marble imagery

- **Provides:** Blue Marble: Next Generation: twelve monthly cloud-free true-colour images of the Earth for 2004 at up to 500 m per pixel, with variants (base, topography, topography and bathymetry). Black Marble: global night-lights maps for 2012 and 2016 (colour and grayscale) from Suomi NPP VIIRS. Separately, the Black Marble science product suite (VNP46, VJ146, VJ246) provides nightly, monthly and yearly night-light data in HDF-EOS5 through LAADS DAAC.
- **API or download URL:** The Earth Observatory and Visible Earth sites now redirect to science.nasa.gov.
  - Blue Marble collection: https://science.nasa.gov/earth/earth-observatory/collections/blue-marble (redirect target of https://visibleearth.nasa.gov/collection/1484/blue-marble)
  - Blue Marble Next Generation: https://science.nasa.gov/earth/earth-observatory/blue-marble-next-generation/ with download pages `/base-map/`, `/base-topography/`, `/base-topography-bathymetry/`, `/topography-bathymetry-maps/`
  - File pattern (base map): `https://assets.science.nasa.gov/content/dam/science/esd/eo/images/bmng/bmng-base/<month>/world.2004MM.3x5400x2700.jpg` (8 km), `...3x21600x10800.jpg` (2 km), `...3x21600x21600.<A1..D2>.jpg` (500 m, eight tiles). GeoTIFF: same name with `_geo.tif`. Example: https://assets.science.nasa.gov/content/dam/science/esd/eo/images/bmng/bmng-base/january/world.200401.3x5400x2700.jpg
  - Topography and bathymetry variant: folder `bmng-topography-bathymetry`, file `world.topo.bathy.2004MM.3x5400x2700.jpg`
  - Black Marble flat maps: https://science.nasa.gov/earth/earth-observatory/earth-at-night/maps/ . 2016 colour: https://assets.science.nasa.gov/content/dam/science/esd/eo/images/imagerecords/144000/144898/BlackMarble_2016_3km.jpg (13500x6750), `BlackMarble_2016_3km_geo.tif`, `BlackMarble_2016_01deg.jpg` (3600x1800). 2012 colour: `.../144000/144875/BlackMarble_2012_3km.jpg`. Grayscale: `.../144897/BlackMarble_2016_3km_gray.jpg`, `.../144896/BlackMarble_2012_3km_gray.jpg`. 500 m tiles (21600x21600, A1 to D2) are on the same page.
  - Black Marble science products: https://www.earthdata.nasa.gov/data/projects/black-marble (redirect target of https://blackmarble.gsfc.nasa.gov/)
- **Authentication:** None for the Earth Observatory image files. For the VNP46 science products at LAADS DAAC: not verified, the project page does not say whether an Earthdata login is required.
- **Documented rate limits:** None documented.
- **License and terms:** NASA "Images and Media" usage guidelines (https://www.nasa.gov/nasa-brand-center/images-and-media/). Quote: NASA content "generally are not subject to copyright in the United States. You may use this material for educational or informational purposes, including photo collections, textbooks, public exhibits, computer graphical simulations and Internet Web pages." and "NASA content used in a factual manner that does not imply endorsement may be used without needing explicit permission. NASA should be acknowledged as the source of the material." The NASA insignia and logotype are not in the public domain and must not be used. Third-party material marked as copyrighted is excluded. The former Earth Observatory and Visible Earth image use policy pages (https://earthobservatory.nasa.gov/image-use-policy, https://earthobservatory.nasa.gov/ImageUse, https://visibleearth.nasa.gov/image-use-policy) now redirect to the Earth Observatory home page, which shows no policy text and links only to the NASA brand guidelines. Their former wording is not verified. For the science data, the Earthdata data use guidance (https://www.earthdata.nasa.gov/engage/open-data-services-software-policies/data-use-guidance) says: "Unless the content is marked with a use restriction or license, data provided from a NASA-led mission are licensed as Creative Commons Zero (CC0). While there are no restrictions on the use of these data, data users are very strongly urged to cite the data used in their work products."
- **Required attribution:**
  - Blue Marble Next Generation: "Anyone using or republishing Blue Marble: Next Generation please credit “NASA Earth Observatory.”" The page adds that the data set "was produced by Reto Stöckli, NASA Earth Observatory (NASA Goddard Space Flight Center)."
  - Black Marble: the flat maps page and the Earth at Night page state no credit line. The 2017 feature story (https://science.nasa.gov/earth/earth-observatory/night-light-maps-open-up-new-applications-90008/) credits: "NASA Earth Observatory images by Joshua Stevens, using Suomi NPP VIIRS data from Miguel Román, NASA GSFC." A mandatory wording for the maps is not verified. The general rule applies: "NASA should be acknowledged as the source of the material."
- **Commercial use:** `allowed`, with a no-endorsement condition. Quote: "If the NASA material is to be used for commercial purposes, including advertisements, it must not explicitly or implicitly convey NASA's endorsement of commercial goods or services." Merchandise with NASA images falls under separate merchandise guidelines.
- **Automated access:** not verified as a stated policy. The image files need no credentials and no page states a rule on scripted downloads. The imagery is static, download once and host it yourself.
- **Update cadence:** None. Blue Marble Next Generation is a fixed 2004 data set. The Black Marble maps are fixed 2012 and 2016 composites. Only the VNP46 science products are produced continuously (daily, monthly, yearly). VNP and VJ1 are in Collection 2, "Collection 1 processing has been terminated."
- **How NetPulse uses it:** Not fetched by the controller. It may be used as globe texture with the credit line and without any hint of endorsement. Discovery does not use it.
- **Checked:** 2026-12-03
- **Notes:**
  - The `earthobservatory.nasa.gov` and `visibleearth.nasa.gov` URLs tested answer with HTTP 301 to `science.nasa.gov`. The image files now live on `assets.science.nasa.gov`.
  - Use the `/content/dam/` asset URLs for downloads. URLs under `/dynamicimage/` with `?w=` parameters are resized previews.
  - Blue Marble formats: JPEG and GeoTIFF only. Sizes: 5400x2700, 21600x10800, and 500 m as eight 21600x21600 tiles per month. The 2:1 aspect ratio indicates an equirectangular grid. The projection was not read from the page, check the GeoTIFF metadata.
  - Black Marble formats: JPEG and GeoTIFF at 0.1 degree (3600x1800) and 3 km (13500x6750), plus 500 m tiles. One 750 m GeoTIFF exists for the original 2012 processing (54000x27000).
  - The Blue Marble page lists known limits of the data set, such as noise over open water and an unblended deep-ocean colour.
  - Do not show the NASA logo next to the globe. A text credit is enough and the insignia is protected.

## Cloud regions

Cloud regions are imported as reference entities (`kind='cloud_region'`). All URLs in the following sections were fetched on
2026-12-03 without credentials, each large file once. JSON examples are real responses, trimmed.

The finding that shapes the connector: no provider publishes one public file, readable without credentials, that has region
code, name, city, country and coordinates together. Hetzner has all of it in an API that needs a token. For AWS and Google
Cloud the connector therefore combines two files per provider and takes the position from a table of cities that is kept by
hand in `backend/internal/discovery/cloudgeo.go`. The position is the city the provider names for the region, not a data
center, and entities built from it carry an accuracy of 100 km. A region that is missing in the table is imported without
position.

### Cloud regions: AWS

- **Provides:** Three public files that complement each other. `ip-ranges.json` gives the live set of region codes. botocore `endpoints.json` gives region code plus display name per partition. `geo-ip-feed.csv` gives country, ISO subdivision and city per IP prefix. No file has coordinates.
- **API or download URL:**
  - `https://ip-ranges.amazonaws.com/ip-ranges.json` (documented at https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html, syntax at https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-syntax.html)
  - `https://raw.githubusercontent.com/boto/botocore/develop/botocore/data/endpoints.json` (repository https://github.com/boto/botocore)
  - `https://ip-ranges.amazonaws.com/geo-ip-feed.csv` (documented on the same VPC page, format RFC 8805)
  - Rejected: `https://api.regional-table.region-services.aws.a2z.com/index.json`. It answers 200 without credentials, but its own metadata says: "This file is intended for use only on aws.amazon.com. We do not guarantee its availability or accuracy."
- **Authentication:** None for the three files (HTTP 200 on the check date). The EC2 `DescribeRegions` API and the Systems Manager public parameters need AWS credentials (not tested, taken from the docs context).
- **Documented rate limits:** None documented for the files.
- **License and terms:**
  - botocore: Apache License 2.0 (https://github.com/boto/botocore/blob/develop/LICENSE.txt), with a NOTICE file (https://github.com/boto/botocore/blob/develop/NOTICE).
  - `ip-ranges.json` and `geo-ip-feed.csv`: no license statement in the files or on the documentation page. General terms are the AWS Site Terms (https://aws.amazon.com/terms/, last updated June 4, 2025): "AWS grants you a limited license to access and make personal use of the AWS Site and not to download (other than page caching) or modify it, or any portion of it, except with express written consent of AWS. This license does not include any resale or commercial use of the AWS Site or its contents; [...] or any use of data mining, robots, or similar data gathering and extraction tools." The same terms say documentation on docs.aws.amazon.com is licensed CC-BY-SA-4.0. Whether `ip-ranges.amazonaws.com` counts as "AWS Site" is not stated.
- **Required attribution:** botocore: keep the Apache-2.0 license and NOTICE when the file or substantial parts are redistributed. `ip-ranges.json`: none stated. Recommended: name AWS and the URL as source.
- **Commercial use:** `allowed` for botocore `endpoints.json` (Apache-2.0 permits commercial use). `unknown` for `ip-ranges.json` and `geo-ip-feed.csv`: AWS documents programmatic download for customers, but no license grants reuse and the Site Terms exclude commercial use of site contents.
- **Automated access:** yes. The docs describe programmatic download: "If you access this file programmatically, it is your responsibility to ensure that the application downloads the file only after successfully verifying the TLS certificate presented by the server." And on the notifications page: "Notifications are subject to the availability of the endpoint. Therefore, you might want to check the JSON file periodically to ensure that you've got the latest ranges."
- **Update cadence:** No fixed cadence documented. Change detection: "check the publication time in the current file and compare it to the publication time in the last file that you saved" (`syncToken` is Unix epoch, `createDate` is UTC `YYYY-MM-DD-hh-mm-ss`). Change notifications go to the SNS topic `arn:aws:sns:us-east-1:806199016981:AmazonIpSpaceChanged` (https://docs.aws.amazon.com/vpc/latest/userguide/subscribe-notifications.html); subscribing needs an AWS account. On the check date the file had `createDate` 2026-12-03-16-47-05. botocore cadence: not verified (changes with botocore releases).
- **Coordinates in source:** no
- **Documented public regional endpoints:**
  - Regional service endpoints, syntax `protocol://service-code.region-code.amazonaws.com`, example `https://dynamodb.us-west-2.amazonaws.com`; dual stack syntax `protocol://service-code.region-code.api.aws`, example `https://ec2.us-west-2.api.aws`. Documented at https://docs.aws.amazon.com/general/latest/gr/rande.html. These are API endpoints for signed requests. Only TCP, TLS and HTTP reachability can be measured. Behaviour of unsigned requests was not tested.
  - EC2 reachability test: `http://ec2-reachability.amazonaws.com/` with the data file `http://ec2-reachability.amazonaws.com/prefixes-ipv4.json` (42 region objects on the check date) and an IPv6 page `http://ipv6.ec2-reachability.amazonaws.com/` (linked, not fetched). Documented in the AWS Networking blog of 04 AUG 2026 (https://aws.amazon.com/blogs/networking-and-content-delivery/measuring-network-latency-to-aws-region-before-deployment/): "This page provides IP addresses for Amazon Elastic Compute Cloud (Amazon EC2) instances in supported AWS Region that respond to ICMP ping and TCP reachability checks." and "AWS might apply rate-limiting, so space your tests accordingly and avoid automated high-frequency polling." This is the best fit for target proposals. No terms page for it was found.
- **How NetPulse uses it:** Connector `cloud_regions`, provider `aws`. It reads `ip-ranges.json` only for the list of region codes that exist (address prefixes are not stored) and botocore `endpoints.json` for the name of each region and the host name of its EC2 endpoint. A region becomes a `cloud_region` entity only if both files know it, in the commercial partition. The position is the city AWS names for the region, taken from a table in the code (`cloudgeo.go`), with an accuracy of 100 km. For every region the connector proposes one target, `ec2.<region>.amazonaws.com` on TCP and TLS port 443, with `status='pending_review'`, the basis `operator_documented` and the AWS page that lists the endpoint as source. It never enables a target and never contacts the host. `propose_endpoints: false` in the source configuration turns the proposals off. **Default: enabled**, every 7 days: no credentials, AWS documents the download of `ip-ranges.json` by programs. Stored as `unknown`.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier: `prefixes[].region` and `ipv6_prefixes[].region` in `ip-ranges.json`; `partitions[].regions` keys with `.description` in botocore.
  - `ip-ranges.json` had 42 region codes plus `GLOBAL`. `network_border_group` had 118 values (Local Zones and Wavelength Zones such as `eu-central-1-ham-1`).
  - Mismatch: `me-west-1`, `sa-west-1` and `us-south-1` appear in `ip-ranges.json` but not in botocore and not in the documented list of valid values. Do not create a named entity from the IP file alone. `eusc-de-east-1` is in botocore under partition `aws-eusc` (DNS suffix `amazonaws.eu`). China and GovCloud are separate partitions (`aws-cn`, `aws-us-gov`).
  - City per region is not documented as such. A local join of EC2 prefixes (where `network_border_group` equals `region`) against `geo-ip-feed.csv` gave one dominant city for each of the 42 regions (for example `eu-central-1` Frankfurt DE-HE, `eu-south-2` Zaragoza, `us-west-2` Boardman). This is a derived mapping and needs a majority vote (for `us-east-1` the top two cities were Ashburn with 154 matched prefixes and Atlanta with 2).

```json
{
  "syncToken": "1796316425",
  "createDate": "2026-12-03-16-47-05",
  "prefixes": [
    {
      "ip_prefix": "15.230.15.29/32",
      "region": "eu-central-1",
      "service": "AMAZON",
      "network_border_group": "eu-central-1"
    }
  ],
  "ipv6_prefixes": [
    { "ipv6_prefix": "2406:daba:f000::/40", "region": "ap-southeast-4", "service": "AMAZON", "network_border_group": "ap-southeast-4" }
  ]
}
```

botocore `endpoints.json` (trimmed):

```json
{
  "partitions": [
    {
      "partition": "aws",
      "partitionName": "AWS Standard",
      "dnsSuffix": "amazonaws.com",
      "defaults": { "hostname": "{service}.{region}.{dnsSuffix}", "protocols": ["https"] },
      "regions": {
        "eu-central-1": { "description": "Europe (Frankfurt)" },
        "eu-central-2": { "description": "Europe (Zurich)" }
      }
    }
  ],
  "version": 3
}
```

`geo-ip-feed.csv` line: `1.178.10.0/24,DE,DE-HE,Frankfurt,`

`prefixes-ipv4.json` of the reachability test (trimmed): `[ { "us-east-1": { "3.80.0.0/12": "3.80.0.0", "3.208.0.0/12": "3.208.0.0" } } ]`

### Cloud regions: Google Cloud

- **Provides:** `cloud.json` gives region codes (field `scope`) with the external IP ranges of customer resources. Two Google-owned GitHub files add a location name, one of them also approximate coordinates. The official region table with city and country exists only as HTML.
- **API or download URL:**
  - `https://www.gstatic.com/ipranges/cloud.json` (documented in the Compute Engine FAQ https://docs.cloud.google.com/compute/docs/faq, in https://docs.cloud.google.com/vpc/docs/access-apis-external-ip and in https://knowledge.workspace.google.com/admin/security/obtain-google-ip-address-ranges)
  - `https://raw.githubusercontent.com/GoogleCloudPlatform/region-picker/main/data/regions.json` (also served at `https://cloud.withgoogle.com/region-picker/data/regions.json`; the tool is linked from https://cloud.google.com/about/locations)
  - `https://raw.githubusercontent.com/GoogleCloudPlatform/region-carbon-info/main/data/yearly/2025.csv` (columns `Google Cloud Region,Location,...`)
  - HTML only: https://docs.cloud.google.com/compute/docs/regions-zones (zone, city, country) and https://cloud.google.com/about/locations
- **Authentication:** None for the files above. The Compute API (`https://compute.googleapis.com/compute/v1/projects/{project}/regions`) and Cloud Location Finder (`https://cloudlocationfinder.googleapis.com/v1/projects/{project}/locations/global/cloudLocations`) both returned 401 "Request is missing required authentication credential" without a token.
- **Documented rate limits:** None documented for `cloud.json` or the GitHub raw files.
- **License and terms:**
  - `cloud.json`: no license statement. Google Terms of Service (https://policies.google.com/terms, effective July 30, 2026) apply in general. They prohibit "using automated means to access content from any of our services in violation of the machine-readable instructions on our web pages". `https://www.gstatic.com/robots.txt` has `Disallow: /` for all agents and no `Allow` rule for `/ipranges/`. Google's own docs still tell users to fetch the file by script (see Automated access).
  - region-picker and region-carbon-info: Apache License 2.0 (https://github.com/GoogleCloudPlatform/region-picker, https://github.com/GoogleCloudPlatform/region-carbon-info).
  - Docs pages: "the content of this page is licensed under the Creative Commons Attribution 4.0 License, and code samples are licensed under the Apache 2.0 License" (footer of https://docs.cloud.google.com/compute/docs/regions-zones).
- **Required attribution:** Apache-2.0 notice for the GitHub files when redistributed. CC BY 4.0 attribution if the docs table is used. None stated for `cloud.json`.
- **Commercial use:** `unknown` for `cloud.json` (no license; documented purpose is firewall and allowlist automation). `allowed` for the two GitHub files (Apache-2.0) and for the docs table (CC BY 4.0, with attribution).
- **Automated access:** yes with conditions. Google documents scripted retrieval: "These lists are updated frequently." and "To maintain an accurate list, set up automation to run the script every day." (https://docs.cloud.google.com/vpc/docs/access-apis-external-ip; the script downloads `goog.json` and `cloud.json`). The FAQ says: "Update your scripts or software libraries so that they read from the cloud.json file instead." Condition: the robots.txt of gstatic.com disallows crawling, so keep it to the documented daily fetch.
- **Update cadence:** "updated frequently", no number documented. Suggested by Google: once per day. The file carries `syncToken` and `creationTime`; their meaning is not described on any of the three documentation pages (not verified beyond the field names). On the check date `creationTime` was 2026-12-03T12:04:44.762777. region-picker last push 2026-09-17, region-carbon-info last push 2026-09-16 (yearly data).
- **Coordinates in source:** no for `cloud.json`. yes for region-picker `regions.json`, but hand-maintained (its UPDATING.md says "Use Google Search to find the coordinates") and it contains errors: `africa-south1` (Johannesburg) has `"latitude": 26.2056` without the minus sign.
- **Documented public regional endpoints:** Regional service endpoints in the format `SERVICE.REGION.rep.googleapis.com`, example `spanner.me-central2.rep.googleapis.com`, `storage.us-east1.rep.googleapis.com`. Documented at https://docs.cloud.google.com/docs/security/compliance/access-public-regional-endpoints ("You can access regional and multi-regional endpoints publicly over the internet") with the per-service table at https://docs.cloud.google.com/docs/security/compliance/regional-service-endpoints. Not every service exists in every region, so hostnames must come from the table, not from a pattern. They are API endpoints that expect credentials; only TCP, TLS and HTTP reachability can be measured. No official speed test or looking glass was found (not searched exhaustively).
- **How NetPulse uses it:** Connector `cloud_regions`, provider `gcp`. It reads `cloud.json` for the region codes (address prefixes are not stored) and the `regions.json` of the Apache-2.0 region picker for the names. A region is imported only if both know it; the others are listed in the run details (7 regions on 2026-12-04). The position comes from the table in the code, not from the region picker, whose latitude for Johannesburg has the wrong sign. No targets are proposed. Same default as AWS.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier: `prefixes[].scope`. Each prefix object has either `ipv4Prefix` or `ipv6Prefix`. `service` was always "Google Cloud".
  - `cloud.json` had 48 scope values: `global` plus 47 region codes. The locations page states "43 Regions" (last updated March 27, 2026). The file includes codes that are not on the public list (for example `us-central2`, `us-east7`, `us-west8`). Filter against a named list before creating entities.
  - region-picker `regions.json` had 40 regions, so it lags behind `cloud.json`.

```json
{
  "syncToken": "1796328284762",
  "creationTime": "2026-12-03T12:04:44.762777",
  "prefixes": [{
    "ipv4Prefix": "34.1.208.0/20",
    "service": "Google Cloud",
    "scope": "africa-south1"
  }, {
    "ipv6Prefix": "2600:1900:8000::/44",
    "service": "Google Cloud",
    "scope": "africa-south1"
  }]
}
```

region-picker `regions.json` (trimmed):

```json
{
   "asia-northeast1":{
      "name":"Tokyo, Japan",
      "flag": "https://upload.wikimedia.org/wikipedia/en/9/9e/Flag_of_Japan.svg",
      "latitude": 35.6762,
      "longitude": 139.6503
   }
}
```

region-carbon-info `2025.csv` line: `asia-northeast1,Tokyo,0.23,449.23`

### Cloud regions: Microsoft Azure

- **Provides:** The weekly file "Azure IP Ranges and Service Tags - Public Cloud" carries region identifiers in every service tag. Region display name, physical location and geography exist only as an HTML table. Coordinates exist in the ARM locations API (needs a subscription and token) and in an undocumented JSON behind the Microsoft datacenter globe.
- **API or download URL:**
  - Download page: https://www.microsoft.com/en-us/download/details.aspx?id=56519
  - Direct file on the check date: `https://download.microsoft.com/download/7/1/d/71d86715-5596-4529-9b13-da13a5de5b63/ServiceTags_Public_20261123.json` (4,926,273 bytes, shown as 4.7 MB on the page, version 2026.11.23, published 11/24/2026). The file name contains the publication date, so the URL changes with every publication. No stable alias is documented. A connector has to read the link from the download page HTML. Whether the GUID path stays the same between weeks: not verified.
  - HTML only: https://learn.microsoft.com/en-us/azure/reliability/regions-list (columns Region, Availability zones, Paired region, Physical location, Geography, Programmatic name)
  - Undocumented: `https://datacenters.microsoft.com/globe/data/geo/regions.json` (200, JSON, 57 entries with `id`, `displayName`, `location`, `latitude`, `longitude`, `isOpen`). No documentation or terms for this file were found. Do not use it without clarification.
- **Authentication:** None for the download. The ARM API `GET https://management.azure.com/subscriptions/{subscriptionId}/locations?api-version=2022-12-01` is documented with "Azure Active Directory OAuth2 Flow" (https://learn.microsoft.com/en-us/rest/api/resources/subscriptions/list-locations). An anonymous call with a made-up subscription ID returned 404 `SubscriptionNotFound`, so it is unusable without a real subscription. The Service Tag Discovery API: "You must be authenticated and have a role with read permissions for your current subscription."
- **Documented rate limits:** None documented for the download.
- **License and terms:** Microsoft Terms of Use (https://www.microsoft.com/en-us/legal/terms-of-use, last updated February 7, 2022). The download page shows no license of its own. The terms say: "Unless otherwise specified, the Services are for your personal and non-commercial use. You may not modify, copy, distribute, transmit, display, perform, reproduce, publish, license, create derivative works from, transfer, or sell any information, software, products or services obtained from the Services."
- **Required attribution:** None stated. Recommended: name Microsoft and the download page as source.
- **Commercial use:** `restricted`, because the only applicable terms limit use to personal and non-commercial purposes unless specified otherwise, and nothing on the download page specifies otherwise. The documented purpose (firewall configuration) is narrower than building a reference dataset. Ask Microsoft or store only the region identifiers as facts.
- **Automated access:** yes with conditions. The docs say: "You should obtain the information programmatically or via a JSON file download" (https://learn.microsoft.com/en-us/azure/virtual-network/service-tags-overview). The programmatic path is the authenticated API. Unattended reading of the download page HTML to find the weekly link is not addressed.
- **Update cadence:** Weekly. "These lists are updated and published weekly." (service tags overview) and "This file is updated weekly." (download page). Change detection: "You can detect updates from one publication to the next by noting increased changeNumber values in the JSON file." Also: "When new IP addresses are added to service tags, they aren't used in Azure for at least one week." HTTP `Cache-Control: public, max-age=900` on the file.
- **Coordinates in source:** no (Service Tags file and regions-list page). yes in the ARM API (`metadata.latitude`, `metadata.longitude`, per the documented sample) and in the undocumented globe JSON.
- **Documented public regional endpoints:** Weak candidates only. Azure Speech documents per-region hostnames such as `https://westeurope.tts.speech.microsoft.com/cognitiveservices/v1` (table of regions and endpoints) and `https://<region>.api.cognitive.microsoft.com/sts/v1.0/issueToken` at https://learn.microsoft.com/en-us/azure/ai-services/speech-service/rest-text-to-speech. "Each request requires an authorization header", so only TCP and TLS reachability can be measured, and the service exists in a subset of regions. No official Microsoft speed test or looking glass for Azure regions was found (one search; Tech Community posts mention an "Azure Speed Test" without a URL, not verified as official).
- **How NetPulse uses it:** Not imported. The download URL changes every week and can only be found by reading an HTML page, and the terms restrict the use.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier: `values[].properties.region` (string) and `values[].properties.regionId` (number). An empty `region` marks a global tag. The cleanest list comes from tags named `AzureCloud.<region>`: 79 regional tags on the check date.
  - Names in the file differ from the programmatic names for some regions. The docs list the exceptions: `centralfrance` (FranceCentral), `southfrance` (FranceSouth), `germanywc` (GermanyWestCentral), `germanyn` (GermanyNorth), `norwaye`, `norwayw`, `switzerlandn`, `switzerlandw`, `usstagee`, `usstagec`, `brazilse`. The file also had `chilec` (Chile Central), which is not in that list.
  - The file contains identifiers that are not on the public regions page (for example `centraluseuap`, `eastus2euap`, `eastus3`, `northeastus5`, `southeastus3`, `usstagec`). Filter against the regions list before creating entities.
  - Sovereign clouds have separate files (download IDs 57063 US Government, 57062 21Vianet, 57064 Germany), not checked.

```json
{
  "changeNumber": 428,
  "cloud": "Public",
  "values": [
    {
      "name": "AzureCloud.westeurope",
      "id": "AzureCloud.westeurope",
      "properties": {
        "changeNumber": 207,
        "region": "westeurope",
        "regionId": 18,
        "platform": "Azure",
        "systemService": "",
        "addressPrefixes": ["4.175.0.0/16", "4.180.0.0/16"],
        "networkFeatures": ["API", "NSG"]
      }
    }
  ]
}
```

### Cloud regions: Cloudflare

- **Provides:** Cloudflare has no regions in the IaaS sense. The public status API lists every data center as a component named "City, Country - (IATA)", grouped by continent. The IP list API has no location data.
- **API or download URL:**
  - `https://www.cloudflarestatus.com/api/v2/components.json` (documented at https://www.cloudflarestatus.com/api)
  - `https://api.cloudflare.com/client/v4/ips` (documented at https://developers.cloudflare.com/api/resources/ips/methods/list/; IP ranges only, no location)
  - HTML only: https://www.cloudflare.com/network/ (lists 348 cities, no link to a machine-readable list)
  - Not usable: `https://speed.cloudflare.com/locations` returned 403 with an empty JSON object to a plain request. Contents not verified. No documentation for it was found.
- **Authentication:** None. The status API page says: "All endpoints are public and need no authentication." `/client/v4/ips` returned 200 without a token.
- **Documented rate limits:** No numbers. Status API: "Send an identifiable User-Agent with a contact URL or email, for example ExampleMonitor/1.0 (+https://example.com/contact). Requests without one are subject to more aggressive rate limiting." and "Automated HTML requests may be rate limited or blocked." None documented for `/client/v4/ips`.
- **License and terms:** Cloudflare Website and Online Services Terms of Use (https://www.cloudflare.com/website-terms/, effective August 1, 2025). They cover "www.cloudflare.com, as well as the other websites that Cloudflare operates and that link to these Terms". Section 6: "Except as expressly authorized by Cloudflare you may not make use of the Materials." Section 7 forbids exceeding "limitations on the Websites or Online Services, including on any API calls". Section 8 restricts bots only for AI training purposes. Whether cloudflarestatus.com links to these terms was not verified. No license for reuse of the status data is stated.
- **Required attribution:** None stated. Recommended: name Cloudflare Status as source.
- **Commercial use:** `unknown`, because polling the status API is explicitly invited but no license covers storing and redistributing the component list, and the general terms reserve all rights.
- **Automated access:** yes with conditions. "Use the API for polling; do not scrape the HTML status pages." Condition: send an identifying User-Agent with contact details.
- **Update cadence:** Live status data, no cadence documented for the list of data centers. `page.updated_at` and per-component `updated_at` are present. For `/client/v4/ips` the field `result.etag` is "A digest of the IP data. Useful for determining if the data has changed."
- **Coordinates in source:** no
- **Documented public regional endpoints:** none documented. The network is anycast, so a hostname cannot be pinned to one data center. The only related documented item is `https://<YOUR_DOMAIN>/cdn-cgi/trace` to "Identify the Cloudflare data center serving your request" (https://developers.cloudflare.com/fundamentals/reference/cdn-cgi-endpoint/). A request to `https://www.cloudflare.com/cdn-cgi/trace` returned `colo=FRA`. That reports which data center answered, it does not select one.
- **How NetPulse uses it:** Not imported. The list of locations is only available as components of the status page, without coordinates and without terms that cover this use. Cloudflare incidents can still be followed through the `status_pages` connector if an administrator configures the status page on the provider.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier: `components[].name`, parse with the pattern `^(.+), (.+) - \(([A-Z]{3})\)$`. Use only components whose `group_id` points to one of the seven continent groups (`group: true`, names "North America", "Europe", "Latin America & the Caribbean", "Asia", "Africa", "Middle East", "Oceania"). On the check date: 485 components, 345 data centers in those groups, all matching the pattern.
  - The IATA code is a location code, not an official region ID. Several data centers in one city share one component. Coordinates need an external airport table.
  - Components carry a status (`operational`, `degraded_performance`, `partial_outage`, `major_outage`, `under_maintenance`), which is not needed for the entity import.

```json
{
  "page": { "id": "yh6f0r4529hb", "name": "Cloudflare Status", "url": "https://www.cloudflarestatus.com", "time_zone": "Etc/UTC", "updated_at": "2026-12-03T21:34:40.438Z" },
  "components": [
    {
      "id": "57ctn3f2qsyj",
      "name": "Amsterdam, Netherlands - (AMS)",
      "status": "degraded_performance",
      "updated_at": "2026-12-03T18:25:29.023Z",
      "group_id": "zqxhg7y54vy8",
      "group": false
    }
  ]
}
```

### Cloud regions: Hetzner

- **Provides:** The Cloud API lists locations with name, description, country, city, latitude, longitude and network zone, but only with an API token. Without credentials there is only an HTML docs page with six locations.
- **API or download URL:**
  - `GET https://api.hetzner.cloud/v1/locations` (token needed; reference https://docs.hetzner.cloud/reference/cloud, OpenAPI file `https://docs.hetzner.cloud/cloud.spec.json`)
  - `GET https://api.hetzner.cloud/v1/datacenters`: removed. The OpenAPI file says: "This endpoint was deprecated on 01 June 2026 and removed on 01 October 2026. It now returns `410 Gone`."
  - HTML only: https://docs.hetzner.com/cloud/general/locations/ ("four network zones and six locations": `fsn1` Falkenstein DE, `nbg1` Nuremberg DE, `hel1` Helsinki FI in `eu-central`; `ash` Ashburn, VA in `us-east`; `hil` Hillsboro, OR in `us-west`; `sin` Singapore in `ap-southeast`)
  - Without credentials: none that is machine-readable.
- **Authentication:** Bearer token required. Both endpoints returned 401 `{"error":{"code":"unauthorized","message":"token is required"}}` without a token. The spec says: "All requests to the Hetzner Cloud API must be authenticated via a API token." A read-only token of an empty project would be enough (not tested).
- **Documented rate limits:** "The default limit is 3600 requests per hour and per Project." Headers `RateLimit-Limit`, `RateLimit-Remaining`, `RateLimit-Reset`. "All requests, whether they are authenticated or not, are subject to rate limiting."
- **License and terms:** No license on the docs ("© 2026. Hetzner Online GmbH. All Rights Reserved." in the footer of docs.hetzner.com). General Terms and Conditions (https://www.hetzner.com/legal/terms-and-conditions/, version 2.0.1, last updated 17 November 2026) say nothing about reuse of location data, scraping or the test files. The OpenAPI file states no license and no terms of service.
- **Required attribution:** None stated.
- **Commercial use:** `unknown`, because no license or term addresses reuse of the location list; the six location codes and cities are plain facts published in the docs.
- **Automated access:** yes with conditions for the API (token, rate limit). not verified for unattended reading of the docs HTML page.
- **Update cadence:** Not documented. The location list changes rarely (six entries).
- **Coordinates in source:** yes in the API response (`latitude`, `longitude`, described as "Latitude of the city closest to the Location"); no in the public docs page.
- **Documented public regional endpoints:**
  - Test file host `https://fsn1-speed.hetzner.com/` is documented: "We host test files at fsn1-speed.hetzner.com." with the example `curl -4 [...] https://fsn1-speed.hetzner.com/100MB.bin -o 100MB.bin` (https://docs.hetzner.com/storage/object-storage/troubleshooting/bandwidth-latency-issues/). Files: `100MB.bin`, `1GB.bin`, `10GB.bin`.
  - `nbg1-speed.hetzner.com`, `hel1-speed.hetzner.com`, `ash-speed.hetzner.com`, `hil-speed.hetzner.com`, `sin-speed.hetzner.com` all answered HTTP 200 on the check date, and `ash-speed` shows the same page ("Test-Files Region: ASH"). No official docs page that lists these five was found, so they count as existing but not documented.
  - Object Storage endpoints `fsn1.your-objectstorage.com`, `nbg1.your-objectstorage.com`, `hel1.your-objectstorage.com` are listed under "Available endpoints" at https://docs.hetzner.com/storage/object-storage/overview/. They are S3 API endpoints; only reachability can be measured.
  - Use only small requests against the speed hosts (HEAD or a short ranged GET). No usage terms for them were found.
- **How NetPulse uses it:** Connector `cloud_regions`, provider `hetzner`, only when a Hetzner Cloud API token is set (operations center or `NETPULSE_HETZNER_API_TOKEN`, read only is enough). Without the token this part is skipped and the run says so. With it, the locations of the Cloud API become `cloud_region` entities with the coordinates the API gives (accuracy 25 km). One target is proposed for review: `fsn1-speed.hetzner.com`, the only test host Hetzner documents. The token is read at run time; it is stored only sealed, when it was set in the operations center.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier with token: `locations[].name` (for example `fsn1`), plus `description`, `country` (ISO 3166-1 alpha-2), `city`, `latitude`, `longitude`, `network_zone`.
  - No live response could be fetched without a token. The example below is built from the field examples in the official OpenAPI file, not from a live call.

```json
{
  "locations": [
    {
      "id": 42,
      "name": "fsn1",
      "description": "Falkenstein DC Park 1",
      "country": "DE",
      "city": "Falkenstein",
      "latitude": 50.47612,
      "longitude": 12.370071,
      "network_zone": "eu-central"
    }
  ]
}
```

### Cloud regions: OVHcloud

- **Provides:** No credential-free endpoint lists regions with names. Two unauthenticated API endpoints expose codes only: data center codes of dedicated servers and Public Cloud region codes inside the order catalog. The speed test page lists 13 test servers with region code, city and hostname, as HTML.
- **API or download URL:**
  - `GET https://eu.api.ovh.com/v1/dedicated/server/datacenter/availabilities` (flag `noAuthentication` in the API description `https://eu.api.ovh.com/v1/dedicated/server.json`; console https://eu.api.ovh.com/console/). Use a filter such as `?datacenters=gra`; the unfiltered answer is large (1 MB for one data center).
  - `GET https://eu.api.ovh.com/v1/order/catalog/public/cloud?ovhSubsidiary=DE` (200 without credentials, 8 MB). Region codes sit in `addons[].configurations[]` where `name` is `region`.
  - HTML only: https://www.ovhcloud.com/en/public-cloud/regions-availability/ (code and city, for example SBG Strasbourg, GRA Gravelines, RBX Roubaix, WAW Warsaw, BHS Montreal) and https://proof.ovh.net/
- **Authentication:** None for the two endpoints above. `/v1/cloud/project` returned 401 "You must login first". In the `cloud` API description no operation is flagged `noAuthentication`, so `/cloud/project/{serviceName}/region` needs credentials.
- **Documented rate limits:** Not verified. None found in the API description or on the pages fetched.
- **License and terms:** "Website terms and conditions of use" on https://www.ovhcloud.com/en/terms-and-conditions/ prohibit "Any partial or full reproduction or representation of the website or its components by any process whatsoever" without consent of OVH. No terms specific to the API or to the speed test hosts were found (not verified).
- **Required attribution:** None stated.
- **Commercial use:** `unknown` for the API responses (no license found). `restricted` for the HTML pages (reproduction of the website needs consent).
- **Automated access:** not verified. The endpoints are open by design (`noAuthentication`), but no page states that unattended polling is expected.
- **Update cadence:** Not documented. The order catalog and availability data are live.
- **Coordinates in source:** no
- **Documented public regional endpoints:**
  - Speed test "Proof": https://proof.ovh.net/ and looking glass https://lg.ovh.net/ are listed in the official guide https://docs.ovhcloud.com/en/guides/network/network-tools (last updated June 25, 2025), offered to "customers and prospective customers to test and evaluate their network connectivity". Proof is "a speed test for OVHcloud's network".
  - Per-site hosts as shown on https://proof.ovh.net/ on the check date: `lon1-eri.speedtest.network.ovh.net` (eu-west-eri, Erith), `lil2-gra.speedtest.network.ovh.net` (eu-west-gra, Gravelines), `lil1-rbx.speedtest.network.ovh.net` (eu-west-rbx, Roubaix), `sxb1-sbg.speedtest.network.ovh.net` (eu-west-sbg, Strasbourg), `par3-cch.speedtest.network.ovh.net`, `par3-ieb.speedtest.network.ovh.net`, `par3-mr9.speedtest.network.ovh.net` (eu-west-par-a, -b, -c, Paris), `ymq1-bhs.speedtest.network.ovh.net` (ca-east-bhs, Beauharnois), `pdx1-hil.speedtest.network.ovh.net` (us-west-hil, Hillsboro), `was1-vin.speedtest.network.ovh.net` (us-east-vin, Vint Hill), `bom1-ynm1.speedtest.network.ovh.net` (ap-south-mum), `sin1-sgp.speedtest.network.ovh.net` (ap-southeast-sgp), `syd1-sy2.speedtest.network.ovh.net` (ap-southeast-syd). IPv4-only names use the prefix `ipv4-`.
  - Old names redirect: `https://gra.proof.ovh.net/` answered 301 to `https://lil2-gra.speedtest.network.ovh.net/`, `sbg.proof.ovh.net` 301 to `sxb1-sbg.speedtest.network.ovh.net`. `bhs.proof.ovh.net` did not resolve (the page data names `bhs.proof.ovh.ca` and `hil.proof.ovh.us` instead).
  - Test files are under `/files/` on each host; the page also mentions `iperf3`. File names were not fetched (not verified).
  - `https://lg.ovh.net/`: listed in the guide, but both fetch attempts failed with a TLS error. Not verified as reachable.
- **How NetPulse uses it:** Not imported. There is no public list of regions with names, and the test hosts are only named in HTML pages.
- **Checked:** 2026-12-03
- **Notes:**
  - Region identifier: `[].datacenters[].datacenter` in the availability endpoint. The enum `dedicated.AvailabilityDatacenterEnum` in the API description mixes old codes (`gra`, `rbx`, `sbg`, `bhs`, `fra`, `lon`, `waw`, `sgp`, `syd`, `hil`, `vin`, `ynm`), new zone codes (`eu-west-gra-a`, `eu-west-par-a`, `eu-south-mil-a`, `ca-east-tor-a`, `ap-south-mum-a`) and country codes (`fr`, `de`, `gb`). It needs a hand-kept mapping to city and country.
  - The Public Cloud catalog for subsidiary DE gave 15 region codes: BHS1, BHS3, BHS5, DE1, GRA1, GRA3, GRA5, GRA7, SBG1, SBG3, SBG5, SGP1, SYD1, UK1, WAW1. Newer 3-AZ regions (Paris, Milan) did not appear there.
  - The speed test page embeds its server list in HTML (`data-` attributes), no JSON file was found.

```json
[
  {
    "fqn": "23scaleamd01-v3.ram-1024g-ecc-4800.noraid-0.softraid-2x960nvme-system",
    "memory": "ram-1024g-ecc-4800",
    "planCode": "23scaleamd01-v3",
    "server": "23scaleamd01",
    "storage": "noraid-0",
    "systemStorage": "softraid-2x960nvme-system",
    "datacenters": [ { "availability": "unavailable", "datacenter": "gra" } ]
  }
]
```

### Cloud regions: DigitalOcean

- **Provides:** The API lists regions only with a token. Without credentials there are three partial sources: the docs page as Markdown (data center, city and country, slug), the public status API (region slugs as component names) and the OpenAPI repository (slug enum, outdated).
- **API or download URL:**
  - `GET https://api.digitalocean.com/v2/regions` (token needed)
  - `https://docs.digitalocean.com/platform/regional-availability/index.html.md` (Markdown version of https://docs.digitalocean.com/platform/regional-availability/, `Content-Type: text/markdown`, front matter `last_updated: "2026-10-28"`). The page itself announces Markdown versions "For AI agents".
  - `https://status.digitalocean.com/api/v2/components.json` (documented at https://status.digitalocean.com/api)
  - `https://raw.githubusercontent.com/digitalocean/openapi/main/specification/shared/attributes/region_slug.yml` (repository https://github.com/digitalocean/openapi)
- **Authentication:** `/v2/regions` returned 401 `{"id": "Unauthorized", "message": "Unable to authenticate you"}` without a token. The other three sources need none.
- **Documented rate limits:** None documented for the docs page or the status API. API limits apply only with a token (not checked).
- **License and terms:**
  - OpenAPI repository: Apache License 2.0 (https://github.com/digitalocean/openapi).
  - Docs and status pages: DigitalOcean Terms of Service Agreement (https://www.digitalocean.com/legal/terms-of-service-agreement, last updated August 22, 2026): "You may only use the Websites and Services as expressly authorized by us and as set forth in this TOS" and "No part of DigitalOcean's Website may be reproduced, modified, or distributed in any form or manner". The terms do not mention scraping or automated access. No separate license was found on the docs page.
- **Required attribution:** Apache-2.0 notice for the OpenAPI file when redistributed. None stated for the docs page.
- **Commercial use:** `allowed` for the OpenAPI enum (Apache-2.0). `restricted` for the docs page and status data (terms forbid reproduction of website content without authorization; slugs and city names are facts, but the table is not licensed for reuse).
- **Automated access:** yes with conditions for the docs Markdown (DigitalOcean points automated agents to it; polling frequency is not addressed). yes for the status API (public Statuspage API with documented endpoints). 
- **Update cadence:** Not documented. Docs page "Last verified 28 Oct 2026". OpenAPI repository last push 2026-12-03, but the slug enum is behind the docs.
- **Coordinates in source:** no
- **Documented public regional endpoints:**
  - Spaces API endpoints: "Endpoint of the request, either `${REGION}.digitaloceanspaces.com` or `${BUCKET}.${REGION}.digitaloceanspaces.com`." (https://docs.digitalocean.com/reference/api/spaces/). Spaces exist only in some regions (per https://docs.digitalocean.com/products/spaces/details/availability/: NYC3, AMS3, SFO2, SFO3, SGP1, LON1, FRA1, TOR1, BLR1, SYD1, ATL1, RIC1, MKC1). S3 API endpoints; only reachability can be measured.
  - Speed test hosts: none documented. `speedtest-nyc1`, `-nyc3`, `-ams3`, `-fra1`, `-sgp1`, `-lon1`, `-sfo3.digitalocean.com` all returned NXDOMAIN on the check date. No current official page mentions them. Do not propose them.
- **How NetPulse uses it:** Not imported. The regions API needs a token and the public pages restrict reuse.
- **Checked:** 2026-12-03
- **Notes:**
  - Docs Markdown: one table `| Datacenter | Region | Slug |` with 16 rows (NYC1, NYC2, NYC3, AMS3, SFO2, SFO3, SGP1, LON1, FRA1, TOR1, BLR1, SYD1, ATL1, RIC1, MKC1, MEM1). Text below the table names four more data centers without new resources: AMS2, SFO1, AMS1, AMS4.
  - Status API: region slugs are component names (`components[].name`, for example `FRA1`) repeated under each product group (Droplets, Kubernetes, Spaces and others). Deduplicate by name and keep only names matching `^[A-Z]{3}[0-9]$`. Seen: AMS2, AMS3, ATL1, BLR1, FRA1, LON1, MEM1, MKC1, NYC1, NYC2, NYC3, RIC1, SFO1, SFO2, SFO3, SGP1, SYD1, TOR1. No city or country in this source.
  - OpenAPI enum: `ams1, ams2, ams3, blr1, fra1, lon1, nyc1, nyc2, nyc3, sfo1, sfo2, sfo3, sgp1, tor1, syd1`. It lacks `atl1`, `ric1`, `mkc1`, `mem1`, so it is not a complete source.
  - With a token, `/v2/regions` would be the clean source (fields not verified, no token used).

Status API component (real, trimmed):

```json
{
  "id": "sk01cyydqy7b",
  "name": "FRA1",
  "status": "operational",
  "created_at": "2023-02-21T16:23:53.241Z",
  "updated_at": "2025-10-02T14:21:33.845Z",
  "group_id": "nmb3bbtqfgsj",
  "page_id": "w4cz49tckxhp",
  "group": false
}
```

Docs Markdown rows (real):

```
| Datacenter | Region | Slug |
|---|---|---|
| FRA1 | Frankfurt, Germany | `fra1` |
| ATL1 | Atlanta, United States | `atl1` |
```

### Open items for the cloud sources (not verified)

- AWS: whether the AWS Site Terms cover `ip-ranges.amazonaws.com`; terms and rate limits of `ec2-reachability.amazonaws.com`; response of regional service endpoints to unsigned requests; botocore update cadence; the IPv6 reachability page (linked, not fetched).
- Google Cloud: documented meaning of `syncToken` and `creationTime` in `cloud.json`; why `cloud.json` has 47 region scopes while the locations page states 43 regions; existence of an official speed test.
- Azure: whether the GUID path of the download URL is stable between weeks; license status of `datacenters.microsoft.com/globe/data/geo/regions.json`; an official Azure speed test (none found); ARM API not tested with a real subscription.
- Cloudflare: whether cloudflarestatus.com is covered by the website terms; contents of `speed.cloudflare.com/locations` (403).
- Hetzner: official documentation for the five speed hosts other than `fsn1-speed`; live fields of `/v1/locations` (no token used); usage terms of the speed hosts.
- OVHcloud: API rate limits and API terms; reachability of `lg.ovh.net` (TLS error on fetch); file names under `/files/` on the speed test hosts; a complete list of Public Cloud regions without credentials.
- DigitalOcean: fields of `/v2/regions` (no token used); license of docs content beyond the Terms of Service; rate limits of the status API.

## Summary

Default is the state of the `external_sources` row that the controller creates at its first start. "n/a" means that no connector exists.

| Source | License or terms | Commercial use | Credentials | Use in NetPulse | Default |
| --- | --- | --- | --- | --- | --- |
| PeeringDB | PeeringDB AUP | `restricted` | optional API key | connector `peeringdb` | enabled |
| RIPEstat Data API | RIPEstat Service Terms | `restricted` | none | connector `ripestat` | enabled |
| RIPE RIS, RIS Live | RIPE NCC terms for RIS data | `allowed` | none | not read by discovery (routing observatory) | n/a |
| RIPE Atlas | RIPE Atlas Service Terms | `restricted` | API key, credits | not used | n/a |
| RouteViews | CC BY 4.0 (inconsistent link to BY-SA) | `allowed` | none | routing observatory, archive reader (row `routeviews`) | off until collectors are configured |
| RPKI VRP export | none published | `unknown` | none | not imported by discovery | n/a |
| IODA | none published, "All Rights Reserved" | `unknown` | none | connector `ioda`, `external_signals`, supporting evidence for incidents | disabled |
| Cloudflare Radar | CC BY-NC 4.0 | `forbidden` | API token | connector `cloudflare_radar`, `external_signals`, supporting evidence for incidents | disabled, "not configured" without token |
| TeleGeography Submarine Cable Map | proprietary, paid license | `forbidden` | n/a | not used | n/a |
| Atlassian Statuspage API and the other status formats | none, content belongs to each page owner | `unknown` | none | connector `status_pages` | enabled |
| UN/LOCODE | contradictory statements | `unknown` | none | not used | n/a |
| IANA root hints and root zone | no statement | `unknown` | none | connector `iana_root` | disabled |
| IANA special-purpose registries | CC0 | `allowed` | none | ranges written into the address guard by hand | n/a |
| RIR delegation statistics (NRO file) | per registry, none for the NRO file | `unknown` | none | connector `rir_stats` | enabled |
| DB-IP Lite | CC BY 4.0 | `allowed` | none | operator-installed file for `internal/geoip` | n/a |
| MaxMind GeoLite2 | GeoLite EULA | `restricted` | account and license key | operator-installed file, not bundled | n/a |
| IPinfo Lite | CC BY-SA 4.0 | `allowed` | token | alternative file for `internal/geoip` | n/a |
| GeoNames (countries, cities5000, admin1 names, alternate names) | CC BY 4.0 | `allowed` | none | bundled tables in `internal/geo`: coverage score, gazetteer of the location form | n/a |
| Natural Earth | public domain | `allowed` | none | not fetched by the controller | n/a |
| NASA Blue Marble, Black Marble | NASA media guidelines | `allowed` | none | not fetched by the controller | n/a |
| AWS `ip-ranges.json`, botocore `endpoints.json` | none stated, Apache-2.0 | `unknown` | none | connector `cloud_regions` | enabled |
| Google Cloud `cloud.json`, region picker | none stated, Apache-2.0 | `unknown` | none | connector `cloud_regions` | enabled |
| Microsoft Azure service tags | Microsoft terms | `restricted` | none | not imported | n/a |
| Cloudflare locations | none stated | `unknown` | none | not imported | n/a |
| Hetzner Cloud API locations | none stated | `unknown` | API token | connector `cloud_regions`, only with token | skipped without token |
| OVHcloud regions | none stated | `unknown` | API credentials | not imported | n/a |
| DigitalOcean regions | DigitalOcean terms | `restricted` | API token | not imported | n/a |

Sources that would be useful and are not used because of their terms: the TeleGeography cable map (paid license), UN/LOCODE
(contradictory statements). Implemented but off by default because of their terms: Cloudflare Radar (non-commercial license,
token) and IODA (no terms, all rights reserved). Sources that
are implemented and need a decision by the operator before commercial use: PeeringDB and RIPEstat (`restricted`), the NRO
delegation file, the status pages and the cloud region files (`unknown`).
