# Routing observatory

Package `backend/internal/routing`, role `routing` of `netpulse-server`. It reads BGP updates from
RIPE RIS Live, validates origins against RPKI, keeps the state of watched prefixes in memory and
reports suspicious events. It talks to the rest of the system only through PostgreSQL, ClickHouse
and an optional event publisher.

Everything the detectors report is a suspicion with its evidence. BGP data from route collectors
shows what a few hundred networks see, not why. The texts and the `details` say so.

Sections 1 to 4 are research. Facts were read from the linked pages or observed on the live
services on 2026-12-03 and 2026-12-04, not recalled from memory. Where a statement is my reading
of a legal text, it says so; it is not legal advice.

## 1. RIS Live

Source: <https://ris-live.ripe.net/manual/> (checked 2026-12-03). RIS collectors:
<https://ris.ripe.net/docs/route-collectors/> and the RIPEstat data call `rrc-info` (checked
2026-12-03).

### What the manual says

- WebSocket endpoint `wss://ris-live.ripe.net/v1/ws/`. There is also an HTTP stream ("firehose")
  at `https://ris-live.ripe.net/v1/stream/?format=json` (or `sse`), which by default delivers the
  full stream and is "designed for researchers and other users who want to monitor real-time RIS
  data with as little effort as possible". We use the WebSocket, because it allows changing
  subscriptions on a live connection.
- "RIS Live does not currently require any authentication. This may change at a later stage."
- "Although not required, it is highly recommended to include `?client=<some-meaningful-identifier>`
  in all URLs."
- "If a client is unable to keep up with the incoming data, then a final error message will be
  sent and the connection will be closed."
- The manual states no rate limits and does not discourage unfiltered subscriptions. Problems go
  to `rislive@ripe.net`.
- Client messages: `ris_subscribe`, `ris_unsubscribe` ("The provided keys must exactly match the
  filters given for a previous subscription"), `request_rrc_list`, `ping`.
- Server messages: `ris_message`, `ris_error` (`data.message`), `ris_rrc_list`,
  `ris_subscribe_ok` (only with `socketOptions.acknowledge`), `pong`.
- Filters of `ris_subscribe`: `host` (collector), `type` (`UPDATE`, `OPEN`, `NOTIFICATION`,
  `KEEPALIVE`, `RIS_PEER_STATE`), `require` (`announcements` or `withdrawals`), `peer`, `path`
  (an ASN or a pattern with `^`, `$`, `!`; not a regular expression), `prefix` (one CIDR or an
  array; each prefix is its own subscription), `moreSpecific` (default true), `lessSpecific`
  (default false), `socketOptions` (`includeRaw` default false, `acknowledge` default false; they
  apply to the whole socket).
- Fields of a `ris_message`: `timestamp`, `peer`, `peer_asn` (a string), `id`, `host`, `type`. An
  `UPDATE` adds `path` (integers, an AS_SET is a nested array), `community` (`[[asn, value]]`),
  `origin`, `med`, `aggregator`, `announcements` (`[{next_hop, prefixes}]`), `withdrawals`.
  `RIS_PEER_STATE` has `state` (`connected`, `up`, `down`), `NOTIFICATION` has
  `notification{code, subcode, data}`, `OPEN` has `direction`, `asn`, `hold_time`, `router_id`.
- WebSocket ping and pong frames work in addition to the application-level `ping`.

### What the live service does (observed, 2026-12-03)

These points are not in the manual or differ from it. The parser and the client rely on them, and
the captured samples in `testdata/ris_live_samples.jsonl` show each one.

- `host` in a message is the full name (`rrc00.ripe.net`); the filter takes the short name
  (`rrc00`). We store the short name.
- `origin` is upper case (`IGP`, `EGP`, `INCOMPLETE`).
- Withdrawn IPv6 prefixes arrive uncompressed (`2a12:ca42:0:0:0:0:0:0/32`). We store the
  canonical form.
- `next_hop` can hold two addresses, global and link-local, separated by a comma.
- A withdrawal-only message has `"path": []` and `"community": []`.
- For peers behind a route server `peer_asn` is not the first AS of the path.
- **A prefix subscription delivers the whole UPDATE**, including prefixes outside the filter (in
  one capture 747 of 15,844 messages carried 2,174 such prefixes). The client must filter. We
  count these as `Events.Unmatched` and discard them.
- A message that matches several subscriptions is delivered once (0 duplicate ids in a capture
  with overlapping subscriptions).
- `ris_subscribe_ok` echoes the filter with `moreSpecific` and `lessSpecific` filled in, one
  acknowledgement per prefix.
- `ris_error` examples: `Unable to parse the specified 'prefix'`, `Unknown command type`,
  `Can't parse message`. The connection stays open after them.
- `ping` is answered with `{"type":"pong","data":null}`.
- No WebSocket compression is negotiated (`permessage-deflate` is not offered).
- A narrow subscription can be silent for minutes. Silence alone therefore says nothing about the
  connection; the client sends an application-level `ping` when idle.
- In ten minutes of subscribing to session messages of all collectors there were 108
  `NOTIFICATION` and 237 `OPEN` messages and no `RIS_PEER_STATE`. Session resets are therefore
  derived from all three types.

### Collectors

23 collectors were active (`rrc00` to `rrc26` without 02, 08, 09 and 17; the documentation lists
`rrc02`, `rrc08` and `rrc09` as historic). Three
are multihop collectors that peer with networks anywhere instead of at one exchange: `rrc00`
(Amsterdam, 103 peers from 58 ASNs, 42 full IPv4 and 30 full IPv6 feeds), `rrc24` (Montevideo,
28 peers, 11 full feeds) and `rrc25` (Amsterdam, 117 peers from 65 ASNs, 44 and 45 full feeds).
Numbers from RIPEstat `rrc-info` on 2026-12-03.

### Terms and attribution

I found no Creative Commons or similar licence for RIS data. Two texts apply (read 2026-12-03):

- RIPE NCC "Website and Publicly Available RIPE NCC Services Terms of Service",
  <https://www.ripe.net/about-us/legal/terms-of-service>: use by automated means is covered; the
  services are best effort; content may not be re-packaged or redistributed unless the service
  permits it.
- "RIS Commercial Use Terms and Conditions",
  <https://ripe.net/analyse/internet-measurements/routing-information-service-ris/commercial-use>:
  using RIS data in paid services, products or derivatives is permitted by default and revocably
  if the user accepts the Terms of Service and acknowledges RIPE NCC and RIPE RIS as the source
  "by including the RIPE NCC logo, a link to <https://www.ripe.net/ris>" and this text:

  > The RIPE Routing Information Service (RIS) is a RIPE NCC service. With the help of network
  > operators all over the world, RIS employs a globally distributed set of Remote Route
  > Collectors (RRCs), typically located at Internet Exchange Points, to collect and store
  > Internet routing data. Volunteers peer with the RRCs using the BGP protocol and RIS stores the
  > update and withdraw messages. RIS data can be accessed via: - RIPEstat, the "one-stop shop"
  > for all available information about Internet number resources. RIPEstat uses individual
  > widgets to display routing and other information; - RIS Live, a real time BGP streaming API
  > allowing server-side filtering of BGP messages by prefix or autonomous system; - RIS Raw
  > Data, available for each route collector, with state dumps and batches of updates made
  > available periodically; - RISwhois, that searches the latest RIS data for details of an IP
  > address using a plaintext "whois"-style interface. It is useful when querying RIS data using
  > scripts.

Could not be read: <https://ris.ripe.net/docs/legal/> renders its text with JavaScript (last
updated 2023-11-28 according to the page); two older URLs for raw data terms return 404.

What follows for NetPulse (my reading):

- Wherever routing data is shown, name the source: "Routing data: RIPE NCC Routing Information
  Service (RIS)" with a link to <https://www.ripe.net/ris>. The `external_sources` row `ris_live`
  carries this as `attribution`.
- If NetPulse is offered as a paid service, the logo, the link and the text above are required.
  `commercial_use` of the row is `restricted` for that reason.
- NetPulse shows findings and aggregates derived from the stream. It should not offer the raw
  stream or raw dumps for download; that would be redistribution.
- The permission can be revoked. `NETPULSE_RIS_URL=off` switches the feed off.

## 2. RPKI data

### Sources compared (checked 2026-12-03, conditional requests 2026-12-04)

| Source | Format | Size | Notes |
|---|---|---|---|
| `https://rpki-validator.ripe.net/json` (also `/api/export.json`), Routinator hosted by the RIPE NCC | Routinator `json`: `{"metadata":{"generated":<unix>,"generatedTime":"..."},"roas":[{"asn":"AS13335","prefix":"1.0.0.0/24","maxLength":24,"ta":"apnic"}]}` | 91.0 MB, 5.4 MB with gzip; 1,043,212 VRPs (803,641 IPv4, 239,571 IPv6, 4,478 with AS0) | The set fetched on 2026-12-04 had been generated 1 min 53 s before the request. RIPE Labs, 10 Sep 2021, <https://labs.ripe.net/author/nathalie-trenaman/a-changing-user-interface-for-rpki-validatorripenet/>: the service is "best-effort", uptime is not guaranteed, "We don't recommend to run any production service against rpki-validator.ripe.net". |
| `https://rpki.cloudflare.com/rpki.json` | rpki-client JSON (`metadata.buildtime`, `roas` with numeric `asn` and `expires`) | about 109 MB | `Cache-Control: public, max-age=14400`. Listed as an online service in Cloudflare's Website and Online Services Terms of Use (effective 2025-08-01, <https://www.cloudflare.com/website-terms/>); I found no explicit grant for automated use. A NANOG thread from September 2024 reported missing IPv4 ROAs longer than /24. |
| `https://console.rpki-client.org/vrps.json` | rpki-client JSON | about 109 MB | Run by the rpki-client developers; no stated terms. Also `rpki.csv`. |
| RIPEstat `rpki-validation` data call | one lookup per request | small | Unsuitable for validating a stream. |
| `https://ftp.ripe.net/rpki/` | daily `roas.csv` per trust anchor | | A daily archive, too old for live validation. |
| Own validator: Routinator (`/json` on its HTTP server) or rpki-client (`-j` writes a JSON file) | as above | | No third party involved, no terms to interpret, data as fresh as you run it. |

The RPKI repositories themselves have terms too. For the RIPE NCC repository: "RIPE NCC
Certification Repository Terms and Conditions" (effective 2025-11-13,
<https://www.ripe.net/manage-ips-and-asns/resource-management/rpki/legal/ripe-ncc-certification-repository-terms-and-conditions/>):
the data may be used to validate certificates, CRLs and RPKI signed objects or for scientific
research; selling it is prohibited; use is at the user's own risk; no attribution is required.

### Decision

Default: `NETPULSE_RPKI_URL=https://rpki-validator.ripe.net/json`, refreshed hourly.

Why this one: it is the smallest download with gzip, it carries its generation time, it is run
by an RIR, and NetPulse uses the result only as an annotation ("RPKI: invalid" next to a finding)
and never to make a routing decision. When the source fails, the annotation becomes `unknown`.
That fits a best-effort service. One request per hour is 5.4 MB.

For production, run your own validator and point NetPulse at it. Both formats are parsed, and a
local file works:

```
# Routinator on the same host or network
NETPULSE_RPKI_URL=http://routinator.internal:8323/json
NETPULSE_RPKI_REFRESH=10m

# rpki-client writing /var/db/rpki-client/json
NETPULSE_RPKI_URL=file:///var/db/rpki-client/json
```

Accepted formats: Routinator `json`, rpki-client and Cloudflare JSON (an object with a `roas`
array), and CSV with the columns ASN, prefix, max length.

Conditional requests: the hosted Routinator sends `ETag` and `Last-Modified`. On 2026-12-04 it
answered a request that sent both back (as the Go client does, weak ETag verbatim) with `200` and
the full body, three times out of three. So against this host conditional requests save nothing
today. The client still sends them, because a validator that honours them saves the download. If
a source keeps answering "not modified" while the set in use grows older than three refresh
intervals, the next request is sent without validators.

### Validation

RFC 6811 route origin validation, `VRPTable.Validate(prefix, origin)`:

- `valid`: a VRP covers the prefix, names the origin AS, and its max length is at least the
  prefix length.
- `invalid`: at least one VRP covers the prefix and none matches. `Reason` tells the cases apart:
  `invalid_asn` (no covering VRP names this AS), `invalid_length` (a VRP names the AS, but the
  prefix is more specific than its max length allows), `no_origin_as` (the path ends in an
  AS_SET, so the route has no origin AS that a VRP could match).
- `not_found`: no VRP covers the prefix.
- `unknown`: no VRP set is loaded, the last download failed and the set in use is older than
  `NETPULSE_RPKI_MAX_AGE`, or RPKI is switched off. **Never a guess.**

AS0 VRPs (RFC 6483) never match an origin, so a prefix covered only by AS0 is `invalid`.

The set is held in two sorted arrays (12 bytes per IPv4 VRP, 24 per IPv6 VRP) with an index per
prefix length: about 15 MB for the 1.04 million VRPs of today (computed from the entry sizes). A
lookup takes about 60 ns on the development machine (`BenchmarkValidate`, full export).

A download is accepted only if it parses, is not larger than `NETPULSE_RPKI_MAX_BYTES`, has at
least `NETPULSE_RPKI_MIN_VRPS` entries, has fewer than 1 % malformed entries and did not shrink by
more than `NETPULSE_RPKI_MAX_SHRINK` against the set in use. `RefreshRPKI(ctx, true)` or
`NETPULSE_RPKI_FORCE=true` accepts a shrunken set. A rejected download leaves the set in use
untouched.

## 3. RIPEstat

Used for two things: the announced prefix that covers an address (`network-info`) and the current
routes of a watched prefix at all collectors (`looking-glass`), which seeds the state after a
start.

Source: <https://stat.ripe.net/docs/02.data-api/> (checked 2026-12-03). There is no hard request
limit. Users with more than 1,000 requests per day are asked to register; at most 8 concurrent
requests per IP; the parameter `sourceapp` should identify the application (letters, digits,
hyphen, underscore). Terms: <https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions>.

The client sends one request at a time with 250 ms between requests, a `User-Agent` and
`sourceapp`. Covering prefixes are cached for 24 hours. One refresh makes at most
`NETPULSE_ROUTING_WATCHLIST_MAX_LOOKUPS` `network-info` requests and at most 100 `looking-glass`
requests. A watched prefix is seeded once per process start and again after a stream
interruption of five minutes or more. An installation with a few hundred watched prefixes stays
well below 1,000 requests per day unless it restarts often; a larger one should register its
`sourceapp` with RIPEstat or set `NETPULSE_ROUTING_SEED=false`.

Measured on 2026-12-04: `looking-glass` for `193.0.0.0/21` returned 343 routes on 23 collectors
from 243 peer networks in about half a second.

## 4. RouteViews

Checked 2026-12-03: <https://www.routeviews.org/routeviews/>.

- Data licence: Creative Commons Attribution 4.0 according to the text of the page (the link on
  the page points to the BY-SA deed, a discrepancy on their side). Attribution is required; the
  dataset DOI is 10.7264/1y7v-2d90. Commercial use has its own conditions (attribution wording,
  logo, text) and is revocable.
- Access: MRT archives at <https://archive.routeviews.org/>, a looking glass, an API at
  <https://api.routeviews.org/>, and a real-time stream as BMP over Kafka (OpenBMP), reachable
  through CAIDA BGPStream (`bgpreader -p routeviews-stream`).
- I found no documented public WebSocket or JSON stream comparable to RIS Live, and no stated
  terms or registration for the Kafka stream.

**Implemented as an archive reader** (2026-12-04), off by default. RouteViews has no public
stream comparable to RIS Live, so the connector reads the UPDATES files of the archive: one
bzip2-compressed MRT file per collector every 15 minutes, published a few minutes after the
period ends. That makes RouteViews a second set of vantage points with a delay of 15 to 25
minutes, not a second live feed.

- **Parser** (`mrt.go`, standard library only, `compress/bzip2`): RFC 6396 `BGP4MP` and
  `BGP4MP_ET` (state changes, UPDATE, OPEN, NOTIFICATION, 2- and 4-byte AS, ADD-PATH subtypes of
  RFC 8050), `TABLE_DUMP_V2` (peer index, IPv4/IPv6 unicast RIB, ADD-PATH RIB). AS_PATH and
  AS4_PATH (merged as in RFC 6793), COMMUNITIES, NEXT_HOP, MP_REACH/MP_UNREACH for unicast.
  Every field is bounds checked; a record longer than 4 MiB ends the file, a malformed record body is counted and skipped. It parses about
  110 MB/s on the development machine (`BenchmarkParseMRT`).
- **Files.** Every `NETPULSE_ROUTEVIEWS_INTERVAL` the reader lists
  `<collector>/bgpdata/<YYYY.MM>/UPDATES/` (and the previous month when needed). A file is ready
  when its 15-minute period plus `NETPULSE_ROUTEVIEWS_SETTLE` is over. A file is downloaded to a
  temporary file with a size cap, then decompressed with a second cap. A file that fails three
  times, is too large or is not valid bzip2 is counted as failed and not fetched again.
- **Position.** The newest file handled per collector (read, failed for good or skipped) is stored
  in `routing_archive_positions` (PostgreSQL, migration 0024, one row per source and collector)
  every time it moves. The stored position only moves forward, so a stale process cannot set it
  back. Every start of the reader (process start, leadership regained) loads it again. Without
  a stored position (first start of a collector) only the newest ready file is read. With one,
  the reader catches up oldest first: the backlog is bounded by
  `NETPULSE_ROUTEVIEWS_CATCH_UP_FILES` (24 files, six hours); older files beyond it are skipped,
  counted in `files_skipped` and logged with their range. Of the rest at most
  `NETPULSE_ROUTEVIEWS_MAX_FILES_PER_POLL` per collector are read per poll, and while a backlog
  remains the next poll follows after one second instead of the interval. The same rule applies
  after a pause of a running process (archive unreachable). Only the listings of the current
  and the previous month are read, so a gap longer than that is skipped without being counted.
  Without PostgreSQL the position is kept in memory only.
- **Network.** Every request goes through `notify/safedial` (`Deps.FetchPolicy`, the zero value is
  the strict policy: HTTPS only, public addresses only, checked again on every redirect, at most
  three redirects), with the routing `User-Agent`.
- **Pipeline.** Events carry `Source = "routeviews"` and the collector directory name
  (`route-views2`, `route-views.linx`). Names of the form `rrcNN` are refused so that RIS and
  RouteViews collectors never collide. Events run through the same classification as RIS Live;
  the reader blocks instead of dropping when the processor is busy. Scope `watched` (default)
  keeps events of watched prefixes only; `all` also counts the other events in
  `routing_stats_1m` (no raw rows). Rows in `routing_events` have `source = 'routeviews'`.
- **Detectors.** Archived events add sightings to the origin change, RPKI-invalid and leak rules
  and update the route state. They do not enter the rules that count events per minute of
  arrival (withdrawal tracker, churn), because a file delivers 15 minutes of history at once,
  and they do not count towards the visibility share, which would otherwise be judged on routes
  that are 20 minutes old.
- **Health.** Row `routeviews` in `external_sources` (licence CC BY 4.0, the attribution text
  RouteViews asks for). `ok` after a file was read, `degraded` after a failed poll, `failing` when
  no file was read since the start and the last poll failed, or when the newest file read is
  older than twice the interval plus one hour. Degraded or failing RouteViews makes the routing
  health `degraded`, never worse.

Not done: the BMP/Kafka stream and seeding the state from RIB files.

## 5. Design

### Tiers

Storing the whole stream is not feasible on a small installation (section 8). There are two
tiers on **one** WebSocket connection:

**Watch tier.** For every prefix in `routing_watchlist` that no other watched prefix covers, one
subscription `{type: UPDATE, prefix, moreSpecific: true, lessSpecific: false}` on all collectors.
Every event of a watched prefix or a more specific is stored completely in `routing_events` with
`watched = 1`, updates the in-memory state and runs through the detectors. While there is a
watched prefix, session messages (`RIS_PEER_STATE`, `OPEN`, `NOTIFICATION`) of all collectors are
subscribed too.

**Global tier.** One unfiltered `UPDATE` subscription per collector in
`NETPULSE_RIS_COLLECTORS`. Default: `rrc00` only. The manual does not discourage more, so the
default is a choice of cost, not of politeness: `rrc00` is a multihop collector with peers from
58 networks, a good sample of the Internet for about a tenth of the full stream. Events are
counted per minute in memory. Raw rows are stored only up to `NETPULSE_RIS_RAW_ROWS_PER_SEC`
(token bucket, default 100); the rest is written as counts. `NETPULSE_RIS_COLLECTORS=off` switches
the tier off.

With an empty watchlist and no global collector, no connection is opened at all.

### Pipeline and backpressure

```
RIS Live ─▶ reader ──▶ watch queue  (8192 UPDATEs) ──▶ processor ──▶ writer ──▶ ClickHouse
            parse,     global queue (2048 UPDATEs) ──▶ state,        buffers
            classify                                    RPKI,         200k + 20k rows
                                                        detectors ──▶ sink ──▶ PostgreSQL,
                                                        budget                ClickHouse, events
```

- The **reader** never blocks on the rest. If it did, RIS Live would close the connection ("unable
  to keep up"). It parses, classifies each prefix (watched, global, or neither) and puts the
  events of one UPDATE into a bounded queue.
- The **processor** is one goroutine that owns the state and the detectors. It always takes
  watched events first.
- The **writer** batches rows to ClickHouse every second or every 20,000 rows.
- What is dropped when something is slow, in this order:
  1. raw rows of the global tier above the budget (normal operation, `Drops.GlobalOverBudget`);
  2. global events when the small global queue is full (`Drops.GlobalQueue`);
  3. raw global rows when ClickHouse is behind (`Drops.GlobalWriter`);
  4. watched rows when ClickHouse is down for long (`Drops.WatchedWriter`, buffer of 200,000 rows);
  5. watched events when the processor is stuck (`Drops.WatchedQueue`, queue of 8,192 UPDATEs).
- **Every dropped event is still counted**: it goes into the per-minute aggregate, so
  `routing_stats_1m` stays exact. An event is either a raw row in `routing_events` (counted by the
  materialized view of migration 0001) or part of a row in `routing_stats_in` (migration 0006),
  never both. A live run confirmed the sum (section 8).
- ClickHouse errors are logged, counted (`Writer.Errors`, `Writer.LastError`) and retried with
  backoff from 1 s to 30 s. Aggregates that cannot be written for an hour are given up and counted
  (`Drops.AggregateLost`). The process never stops because of ClickHouse.
- A failed batch is sent again. If ClickHouse stored it and only the answer was lost, its rows
  exist twice (at-least-once).

### Connection handling

- The client identifies itself with `?client=` and `User-Agent`. The id is `NETPULSE_RIS_CLIENT`
  or, by default, brand name plus host of the site URL (`netpulse-observatory.example.org`), so
  that the RIPE NCC can find the operator of a misbehaving client.
- One connection. Subscription changes are sent as `ris_subscribe` and `ris_unsubscribe` on the
  live connection.
- Reconnect with exponential backoff from 1 s to 5 min and jitter (half fixed, half random). The
  backoff resets after a connection lasted one minute. All subscriptions are sent again.
- Liveness: when nothing arrived for `NETPULSE_RIS_PING_INTERVAL` (30 s) the client sends `ping`;
  when nothing at all (not even the `pong`) arrived for `NETPULSE_RIS_SILENCE_TIMEOUT` (90 s) the
  connection is closed and opened again (`SilentResets`).
- `ris_error` is logged and counted (`RISErrors`); the last one is in `LastError`.
- Messages larger than `NETPULSE_RIS_MAX_MESSAGE_BYTES` end the connection (largest seen in the
  full stream: 18,864 bytes).
- Shutdown: the WebSocket is closed with status 1000, the processor finishes the watched events
  already queued, writer and sink store what they hold with a deadline of 5 s.

### Events

`ParseMessage` turns one UPDATE into one `Event` per prefix, withdrawals first. An event has
collector, peer AS and address, prefix, AS path, origin AS, communities, next hop, IP version and
the timestamp of RIS.

AS_SETs: the path is stored flattened (`as_path`), `as_path_len` counts a set as one hop as BGP
does, and `as_set = 1` marks such a path. If the path ends in a set there is no single origin:
`origin_asn = 0`. The detectors do not compare such announcements (counted as
`Findings.OriginIsASSet`). In two minutes of the full stream 3 of 711,010 messages had an AS_SET.

`rpki` is `valid`, `invalid`, `not_found` or `unknown` for announcements and empty for
withdrawals (a withdrawal has no origin).

### Watchlist

`routing_watchlist` rows with `origin = 'manual'` belong to the operators and are only read. Rows
with `origin = 'auto'` are maintained every `NETPULSE_ROUTING_WATCHLIST_REFRESH` (5 min):

- Node networks: `nodes.prefix_v4` and `nodes.prefix_v6` of nodes that are not revoked or
  retired, with `nodes.asn` as expected origin. `entity_type = 'node'`.
- Targets: for every approved, enabled target the announced prefix that covers its address, with
  the ASes that originate it as expected origins (RIPEstat `network-info`). A target given by
  host name uses the up to `NETPULSE_ROUTING_WATCHLIST_TARGET_IPS` most frequent `resolved_ip`
  values of the last day in `measurements`. `entity_type = 'target'`.
- Not watched automatically: prefixes shorter than /8 (IPv4) or /16 (IPv6), and private,
  documentation and other special-purpose space.
- A manual row with the same prefix is left alone.
- Stale automatic rows are deleted only after a pass that could determine every entry. A failed
  lookup or a ClickHouse error must not empty the watchlist.

After each pass the subscriptions on the live connection are adjusted. Up to
`NETPULSE_RIS_MAX_WATCH_SUBSCRIPTIONS` (1,000) prefixes are subscribed; the rest is logged and
shown as `WatchPrefixesNotSubscribed`.

### State and warm-up

For every watched prefix and each of its more specifics the state holds, per (collector, peer):
origin, path, whether the peer currently carries the prefix, and the times of the last
announcement and withdrawal. Bounds: `NETPULSE_ROUTING_STATE_MAX_PREFIXES` (50,000) and
`NETPULSE_ROUTING_STATE_MAX_ROUTES` (500,000; a route is roughly 200 bytes, an estimate, so the
bound is roughly 100 MB). More specifics that nobody carries make room first; watchlist entries
themselves are never evicted. Rejections are counted.

The state is not persisted. After a start it is rebuilt from two sources:

- **RIB snapshot** (`NETPULSE_ROUTING_SEED`, default on): RIPEstat `looking-glass` for each
  watched prefix. It shows the peers that carry the prefix quietly, which a stream of updates
  never mentions. Routes that the stream already reported are not overwritten.
- **The stream** itself.

**Warm-up**: for `NETPULSE_ROUTING_WARMUP` (10 min) after the first connection, and for
`NETPULSE_ROUTING_RECONNECT_WARMUP` (2 min) after a reconnect, the state is treated as
incomplete. During warm-up loss of visibility and instability are not evaluated, their timers
start afterwards, origins seen for a prefix without expected origins are learned instead of
reported, and open findings are not closed for lack of carriers. An interruption of five minutes
or more voids the routes: the table is emptied, seeded again, and the full warm-up applies.
`Status().State.Warmup` and `WarmupUntil` show it.

Without a snapshot the baseline of a prefix is "the peers the stream mentioned". Loss of
visibility then needs peers on at least two collectors, its severity is capped at `moderate`, and
the text says that the known peers are only those seen in the stream.

## 6. Detectors

All detectors are pure functions over the event sequence and the clock (`engine` in `detect*.go`),
which is how they are tested. Each finding has a `severity`, a one-sentence `summary` with the
numbers, and `details` with `suspected: true`, `confidence`, a `note` and the evidence. A finding
becomes an anomaly in PostgreSQL (deduplicated by `fingerprint`) and a row in `routing_notable`.
Independent perspectives are counted as distinct peer **networks** (peer ASNs), not sessions.

Thresholds are options (section 7) and can be changed at runtime with the `system_settings` key
`routing.detectors`, a JSON object keyed by option name without the `NETPULSE_` prefix in lower
case, for example `{"routing_origin_min_peers": 8, "routing_origin_window": "20m"}`. It is read
with every watchlist refresh.

| Finding | `routing_notable.kind` | `anomalies.kind` | Fingerprint |
|---|---|---|---|
| Origin change | `origin_change` | `bgp_origin_change` | `bgp_origin_change\|<prefix>\|<asn>` |
| Loss of visibility | `visibility_loss` | `bgp_visibility_loss` | `bgp_visibility_loss\|<prefix>` |
| Mass withdrawal | `mass_withdrawal` | `bgp_mass_withdrawal` | `bgp_mass_withdrawal\|asn\|<asn>` or `...\|collector\|<rrc>` |
| Route leak suspicion | `leak_suspected` | `bgp_leak_suspected` | `bgp_leak_suspected\|<prefix>\|<asn>` |
| RPKI-invalid | `rpki_invalid` | `rpki_invalid` | `rpki_invalid\|<prefix>\|<asn>` |
| Instability | `instability` | `bgp_instability` | `bgp_instability\|<prefix>` |

`bgp_visibility_loss` and `bgp_instability` are new values of `anomalies.kind` (the column is
free text; the comment in migration 0001 does not list them).

Every `summary` also exists as a key with params (`Notable.SummaryText`, package `loctext`,
built in `texts.go` and next to each `Sprintf`). It is stored as `summary_text` in
`routing_notable.details` and in the anomaly `details`, and served as `summary_text` of
`RoutingEventSummary`. The keys are `routing.origin_change`, `routing.rpki_invalid`,
`routing.leak_suspected`, `routing.visibility_lost`, `routing.visibility_recovered`,
`routing.instability`, `routing.mass_withdrawal_rate` and `routing.mass_withdrawal_origin`, with
`routing.rpki`, `common.asn` and `common.duration.*` as nested texts. The closing summaries
("Closed: ...") have no key and stay English. `testdata/texts.golden.json` holds the summaries
of the detector tests with their keys (`go test ./internal/routing -update`);
`packages/i18n/src/texts.test.ts` checks the English templates against them.

**Origin change.** A watched prefix or a more specific is announced with an origin that is not
expected. Expected are the `expected_origins` of the watchlist entry; if there are none, the
origins seen in the snapshot, during warm-up, or first. Reported when at least 5 peers on at least
2 collectors from at least 3 peer networks saw it within 15 minutes. One noisy peer, or one
network with many sessions, never suffices. Severity starts at `moderate`; a more specific of the
watched prefix raises it one step, RPKI `invalid` raises it one step, RPKI `valid` lowers it one
step; if old and new origin belong to the same organisation
(`autonomous_systems.org_name`, compared without legal forms) or to a configured sibling group
(`NETPULSE_ROUTING_SIBLINGS`, plus a small built-in list), it is at most `minor`. Closed when no
peer has carried the origin for 30 minutes, when the origin becomes expected, or when the prefix
leaves the watchlist. Example: "AS64500 started originating 203.0.113.0/24, previously AS64496;
seen by 14 peers on 3 collectors; RPKI: invalid (origin not authorised by the covering ROA)".

**Loss of visibility.** The share of known peers that carry a watched prefix is below 50 % for 3
minutes. Needs at least 10 known peers. Recovery uses hysteresis: at least 80 % for 5 minutes.
Loss and recovery both write a `routing_notable` row (`details.phase` is `lost` or `recovered`).
Severity: `major` if no peer carries it, `moderate` below 25 %, else `minor`. Peers whose session
was reset (see below) leave the baseline instead of counting as a loss.

**Mass withdrawal.** Counted are *corroborated* withdrawals: prefixes withdrawn by at least 3
peer networks within the window. A single session that withdraws its whole table therefore never
counts. Two rules:

- by origin: at least 10 corroborated prefixes of one origin AS within 5 minutes, and at least
  50 % of the prefixes known for that AS. Closed when half of them are announced again, or after
  6 hours.
- by rate: the corroborated withdrawals of one collector in one minute are at least 200 and lie 8
  robust standard deviations (median and MAD of the last 60 minutes, at least 20 minutes of
  history) above that collector's baseline. Closed after five quiet minutes.

Session resets are recognised in two ways: explicitly from `RIS_PEER_STATE down`, `OPEN` and
`NOTIFICATION` (except Cease subcodes 5 and 7, which reject a second connection while the first
stays up), and implicitly by the corroboration rule. A peer that withdraws at least 5,000
prefixes in a minute without a mass withdrawal at its collector is counted as
`Findings.PeerResetsFiltered`. This detector works on all events, so it
sees the Internet only through the global tier: with the default, through `rrc00`.

**Route leak suspicion.** A deliberately conservative heuristic for RFC 7908 type 1 leaks: the
path contains `tier 1, X, other tier 1` where X is neither a tier-1 network nor one of a list of
other large transit networks, and no two of the three are siblings. A network that is not one of the
largest should not carry routes between two of them. Reported for watched prefixes when at least
3 peer networks see the pattern within 15 minutes. Severity `minor`, `moderate` from 10 peer
networks; `confidence` is always `low` and the summary says "Possible route leak". The tier-1 list
is embedded (`tier1.go`): AS7018, 3320, 3257, 6830, 3356, 2914, 5511, 3491, 6453, 6762, 1299,
12956, 701, 6461, from the Wikipedia article "Tier 1 network" (last edited 2026-11-26, checked
2026-12-03). Wikipedia is not an authority on peering; the list is a starting point and the note
in `details` names the source. `NETPULSE_ROUTING_LEAK_ENABLED=false` switches the heuristic off.

**RPKI-invalid.** A known origin (expected, or learned as baseline) announces a watched prefix
or a more specific that validates as `invalid`, seen by at least 3 peers. Severity
`informational` if the prefix is more specific than the ROA allows or the path ends in an
AS_SET, `minor` if the ROA names another AS and the origin is in `expected_origins`, `moderate`
if the ROA names another AS and the origin was only learned. Never more than `moderate`. The summary ends with "; not necessarily an attack" and the note explains that a stale
or wrong ROA is the usual cause. An unexpected origin that is RPKI-invalid is an origin change
with raised severity instead, not a second finding.

**Instability.** A watched prefix had at least 200 updates in a 10-minute window, at least 10
times the median of its own previous windows and 8 robust standard deviations above it, from at
least 3 peers, with at least 6 windows of history. Windows that overlap a warm-up are neither
judged nor remembered, and an unstable window does not enter the baseline.

**Restart.** A new process reads the open anomalies of its kinds and adopts them, so that they
are closed by the normal rules instead of staying open forever. The intelligence engine writes
anomalies of the same kinds for monitored networks (`intelligence.md`, routing events). Those
carry `details.family` and are left to that engine; rows of this package have no family. Each
side reads and closes only its own rows.

## 7. Service API and configuration

```go
type Deps struct {
    Postgres   *pgxpool.Pool   // may be nil: no watchlist, no anomalies
    ClickHouse driver.Conn     // may be nil or failing
    Log        *slog.Logger
    Clock      Clock           // interface{ Now() time.Time }, default system clock
    Options    Options
    Publisher  EventPublisher  // optional
    HTTPClient *http.Client    // optional, for the VRP download and RIPEstat
    FetchPolicy safedial.Policy // RouteViews downloads; the zero value is the strict policy
}

type EventPublisher interface {
    Publish(ctx context.Context, subject string, v any) error
}

func New(deps Deps) (*Service, error)
func (s *Service) Run(ctx context.Context) error            // blocks until ctx is cancelled
func (s *Service) Status() Status                           // safe from any goroutine
func (s *Service) RefreshRPKI(ctx context.Context, force bool) error
func (s *Service) RefreshWatchlist(ctx context.Context) error

func DefaultOptions() Options
func OptionsFromEnv(getenv func(string) string, brand, siteURL string) (Options, error)
func DescribeOptions() []OptionInfo                         // every variable with its default
func DeriveClientID(brand, siteURL string) string
func ParseMessage(raw []byte) (Message, error)
func ParseVRPs(r io.Reader, maxBytes int64) (*VRPTable, VRPStats, error)
func (t *VRPTable) Validate(prefix netip.Prefix, origin uint32) Validation
```

Wiring in `netpulse-server`:

```go
opt, err := routing.OptionsFromEnv(os.Getenv, cfg.BrandName, cfg.PublicURL)
svc, err := routing.New(routing.Deps{Postgres: pool, ClickHouse: ch, Log: log, Options: opt, Publisher: nats})
go svc.Run(ctx)
```

The zero value of `Options` switches every external connection off. Start from `DefaultOptions`
or `OptionsFromEnv`.

**Published events.** Subject `np.events.routing` (`routing.SubjectRoutingEvents`), payload
`routing.RoutingEvent`: the fields of `RoutingEventSummary` in `packages/api-client` (`at`,
`kind`, `prefix`, `origin_asn`, `origin_name`, `previous_origin_asn`, `summary`, `severity`,
`suspected` always true, `rpki`, `country` always null, `peers_seen`) plus `anomaly_kind`,
`fingerprint`, `resolved` and `escalated`. Published for every finding that gets a row in
`routing_notable`.
A failed publish is logged and counted, not repeated.

**Status** reports the connection state, time of the last message, messages and events per
second (average of the last minute), subscriptions, every drop counter of section 5, writer and
sink counters with their last errors, the RPKI set (`State`, `VRPs`, `DataTime`, `DataAge`, last
attempt, last error), the warm-up state, the watchlist maintenance and the RouteViews reader
(files read, failed and skipped, newest file, records, events, last error).

**Source health.** Every `NETPULSE_ROUTING_HEALTH_INTERVAL` the rows `ris_live` and `rpki` of
`external_sources` get `health`, `last_sync_at`, `last_success_at` and `last_error`. The rows are
created if missing, with name, licence and attribution; afterwards only those four columns and
`updated_at` are written. `ris_live` is `ok` while connected and something arrived within the
silence timeout, `degraded` shortly after a disconnect, `failing` after two minutes without a
message, `unknown` when there is nothing to subscribe to, `disabled` when switched off. `rpki` is
`ok`, `degraded` (last refresh failed, the set in use is still young enough), `failing` (no set,
or older than the maximum age), `unknown` before the first download, or `disabled`.
The row `routeviews` follows the states of section 4.
**The `enabled` column is not read.** Whether the feeds run is decided by `NETPULSE_RIS_URL`,
`NETPULSE_RPKI_URL` and `NETPULSE_ROUTEVIEWS_COLLECTORS`.

### Options

Every option is an environment variable. Durations use Go syntax (`90s`, `5m`); a bare number is
seconds. Lists are comma separated. `off` disables a URL or a list. The list below is printed by
`go test ./internal/routing -run TestDescribeOptions -v`.

| Variable | Default | Meaning |
|---|---|---|
| `NETPULSE_RIS_URL` | `wss://ris-live.ripe.net/v1/ws/` | RIS Live WebSocket. `off` disables the feed. |
| `NETPULSE_RIS_CLIENT` | derived from brand and site URL | Client id sent as `?client=`, `User-Agent` and RIPEstat `sourceapp`. |
| `NETPULSE_RIS_COLLECTORS` | `rrc00` | Collectors of the global tier. `off` for none. |
| `NETPULSE_RIS_RAW_ROWS_PER_SEC` | `100` | Budget of raw global rows. `0`: counts only. |
| `NETPULSE_RIS_PEER_STATE` | `true` | Subscribe to session messages while prefixes are watched. |
| `NETPULSE_RIS_MAX_WATCH_SUBSCRIPTIONS` | `1000` | Upper bound of prefix subscriptions. |
| `NETPULSE_RIS_MAX_MESSAGE_BYTES` | `4194304` | Read limit per message. |
| `NETPULSE_RIS_SILENCE_TIMEOUT` | `1m30s` | Reconnect after this long without any message. |
| `NETPULSE_RIS_PING_INTERVAL` | `30s` | Send `ping` after this long without a message. |
| `NETPULSE_RIS_DIAL_TIMEOUT` | `20s` | Connect and handshake. |
| `NETPULSE_RIS_BACKOFF_MIN` / `_MAX` / `_RESET` | `1s` / `5m` / `1m` | Reconnect backoff bounds; reset after a connection lasted this long. |
| `NETPULSE_ROUTING_QUEUE_WATCHED` / `_GLOBAL` | `8192` / `2048` | Queues between reader and processor, in UPDATEs. |
| `NETPULSE_ROUTING_WRITER_WATCHED_ROWS` / `_GLOBAL_ROWS` | `200000` / `20000` | Rows the writer buffers while ClickHouse is slow or down. |
| `NETPULSE_ROUTING_WRITE_BATCH_ROWS` | `20000` | Rows per insert. |
| `NETPULSE_ROUTING_WRITE_INTERVAL` | `1s` | Longest wait before an insert. |
| `NETPULSE_ROUTING_AGG_FLUSH_INTERVAL` | `1m` | How often closed minutes of counts are written. |
| `NETPULSE_ROUTING_AGG_MAX_TUPLES` | `500000` | Bound of the in-memory counts. |
| `NETPULSE_ROUTING_STATE_MAX_PREFIXES` / `_MAX_ROUTES` | `50000` / `500000` | Bounds of the state. |
| `NETPULSE_ROUTING_WARMUP` / `_RECONNECT_WARMUP` | `10m` / `2m` | Warm-up after start and after a reconnect. |
| `NETPULSE_ROUTING_SEED` | `true` | Seed the state from RIPEstat `looking-glass`. |
| `NETPULSE_ROUTING_WATCHLIST_REFRESH` | `5m` | Watchlist maintenance interval. |
| `NETPULSE_ROUTING_WATCHLIST_AUTO` | `true` | Maintain the automatic entries. |
| `NETPULSE_ROUTING_WATCHLIST_TARGET_IPS` | `4` | Addresses per host-name target. |
| `NETPULSE_ROUTING_WATCHLIST_MAX_LOOKUPS` | `200` | `network-info` requests per refresh. |
| `NETPULSE_RIPESTAT_URL` | `https://stat.ripe.net` | `off` disables lookups and seeding. |
| `NETPULSE_RPKI_URL` | `https://rpki-validator.ripe.net/json` | VRP export, `http(s)://` or `file://`. `off`: every status is `unknown`. |
| `NETPULSE_RPKI_REFRESH` | `1h` | Download interval. After a failure: retry after about 1 min, doubling up to 30 min, never later than the interval. |
| `NETPULSE_RPKI_MAX_AGE` | `24h` | Older sets are not used. |
| `NETPULSE_RPKI_TIMEOUT` | `2m` | Download and parse. |
| `NETPULSE_RPKI_MAX_BYTES` | `536870912` | Largest accepted export, uncompressed. |
| `NETPULSE_RPKI_MIN_VRPS` | `100000` | Smallest plausible set. |
| `NETPULSE_RPKI_MAX_SHRINK` | `0.2` | Largest accepted shrink against the set in use. |
| `NETPULSE_RPKI_FORCE` | `false` | Accept a shrunken set, skip conditional requests. |
| `NETPULSE_ROUTING_HEALTH_INTERVAL` | `30s` | Update of `external_sources`. |
| `NETPULSE_ROUTEVIEWS_COLLECTORS` | empty | RouteViews collectors (archive directory names, for example `route-views2,route-views.linx`). Empty or `off`: the archive reader is off. A list saved in the operations center (Discovery, Credentials, source `routeviews`) wins over the variable. The reader asks for the list before every poll, so a change needs no restart |
| `NETPULSE_ROUTEVIEWS_URL` | `https://archive.routeviews.org` | Archive base URL. `off` disables the reader. |
| `NETPULSE_ROUTEVIEWS_INTERVAL` | `5m` | Listing interval, at least `1m`. |
| `NETPULSE_ROUTEVIEWS_SETTLE` | `3m` | Wait after the end of a 15-minute period before its file counts as complete. |
| `NETPULSE_ROUTEVIEWS_SCOPE` | `watched` | `watched`: only events of watched prefixes. `all`: other events are counted in `routing_stats_1m`. |
| `NETPULSE_ROUTEVIEWS_MAX_FILE_BYTES` | `67108864` | Largest download (compressed). |
| `NETPULSE_ROUTEVIEWS_MAX_MRT_BYTES` | `1073741824` | Largest decompressed file. |
| `NETPULSE_ROUTEVIEWS_MAX_FILES_PER_POLL` | `4` | Files per collector and poll when catching up. |
| `NETPULSE_ROUTEVIEWS_CATCH_UP_FILES` | `24` | Longest backlog per collector after a restart or a pause; older files are skipped and counted. At least `NETPULSE_ROUTEVIEWS_MAX_FILES_PER_POLL`. |
| `NETPULSE_ROUTEVIEWS_TIMEOUT` | `5m` | Download and read of one file. |
| `NETPULSE_ROUTING_ORIGIN_MIN_PEERS` / `_MIN_COLLECTORS` / `_MIN_PEER_ASNS` | `5` / `2` / `3` | Evidence needed for an origin change. |
| `NETPULSE_ROUTING_ORIGIN_WINDOW` / `_CLEAR_AFTER` | `15m` / `30m` | Window of the sightings; close after this long without a carrier. |
| `NETPULSE_ROUTING_SIBLINGS` | empty | Sibling groups, `701+702+703,3356+3549`. |
| `NETPULSE_ROUTING_VISIBILITY_LOSS_SHARE` / `_RECOVER_SHARE` | `0.5` / `0.8` | Hysteresis thresholds. |
| `NETPULSE_ROUTING_VISIBILITY_LOSS_AFTER` / `_RECOVER_AFTER` | `3m` / `5m` | How long a threshold must hold. |
| `NETPULSE_ROUTING_VISIBILITY_MIN_PEERS` | `10` | Known peers needed to judge. |
| `NETPULSE_ROUTING_VISIBILITY_FORGET_AFTER` | `24h` | A peer that withdrew this long ago leaves the baseline. |
| `NETPULSE_ROUTING_WITHDRAWAL_WINDOW` | `5m` | Window of the by-origin rule. |
| `NETPULSE_ROUTING_WITHDRAWAL_MIN_PEER_ASNS` | `3` | Peer networks that corroborate a withdrawal. |
| `NETPULSE_ROUTING_WITHDRAWAL_MIN_PREFIXES` / `_MIN_SHARE` | `10` / `0.5` | By-origin rule. |
| `NETPULSE_ROUTING_WITHDRAWAL_RATE_Z` / `_RATE_MIN` | `8` / `200` | By-rate rule. |
| `NETPULSE_ROUTING_WITHDRAWAL_BASELINE_MINUTES` / `_BASELINE_MIN` | `60` / `20` | Baseline length and minimum. |
| `NETPULSE_ROUTING_WITHDRAWAL_RESET_MIN` | `5000` | Withdrawals of one peer in a minute, without a finding at its collector, that are counted as a recognised reset. |
| `NETPULSE_ROUTING_WITHDRAWAL_MAX_AGE` | `6h` | Longest life of a by-origin finding. |
| `NETPULSE_ROUTING_WITHDRAWAL_MAX_TRACKED` / `NETPULSE_ROUTING_ORIGIN_CACHE_SIZE` | `300000` / `500000` | Memory bounds of the withdrawal tracker. |
| `NETPULSE_ROUTING_LEAK_ENABLED` | `true` | Route leak heuristic. |
| `NETPULSE_ROUTING_LEAK_MIN_PEER_ASNS` / `_WINDOW` / `_CLEAR_AFTER` | `3` / `15m` / `30m` | Evidence, window, close. |
| `NETPULSE_ROUTING_RPKI_INVALID_MIN_PEERS` / `_CLEAR_AFTER` | `3` / `30m` | RPKI-invalid finding. |
| `NETPULSE_ROUTING_CHURN_WINDOW` | `10m` | Window of the instability detector. |
| `NETPULSE_ROUTING_CHURN_MIN_UPDATES` / `_FACTOR` / `_Z` | `200` / `10` / `8` | All three must hold. |
| `NETPULSE_ROUTING_CHURN_BASELINE_WINDOWS` / `_BASELINE_MIN` | `36` / `6` | History kept and needed. |

### Schema

Migration `backend/migrations/clickhouse/0006_routing.sql`, additive:

- `routing_events.as_set UInt8 DEFAULT 0`.
- `routing_stats_in`, engine `Null`: input for pre-aggregated counts (`bucket`, `collector`,
  `ip_version`, `prefix`, `origin_asn`, `peer_asn`, `announcements`, `withdrawals`).
- `routing_stats_1m_in_mv`: materialized view from `routing_stats_in` into `routing_stats_1m`.

No PostgreSQL migration. Used as they are: `routing_watchlist`, `anomalies`, `external_sources`,
`autonomous_systems`, `nodes`, `targets`, `system_settings`, and ClickHouse `measurements`
(read only).

`routing_stats_1m` holds, per minute, collector and IP version, all events of that collector that
this installation received. For a collector of the global tier that is everything; for the
others it is the watched prefixes only. `origins` counts origin 0 for withdrawals as one value,
as the view of migration 0001 does.

Anomalies: `asns_affected` holds the number of peer networks that saw the event, `details` holds
the evidence plus `summary`, `prefix`, `origin_asn`, `collectors`, `peers_seen`, `rpki_status`
and `watch` (the watchlist entry with `label`, `entity_type`, `entity_id`). The index on open
fingerprints is not unique, so the upsert takes `pg_advisory_xact_lock(hashtext(fingerprint))`. A
repeated finding updates the open anomaly; a row in `routing_notable` is written for a new
anomaly, for a higher severity, and for the recovery of visibility.

## 8. Volume and retention

All numbers were measured on the live service. Rates change with the time of day and with events
on the Internet; treat them as the order of magnitude.

### Stream (2026-12-03, about 21:50 to 22:00 UTC, capture tool)

| Subscription | Messages/s | kB/s | Events/s | Peers |
|---|---|---|---|---|
| All collectors, `UPDATE` (120 s) | 5,925 | 2,605 | 15,491 (14,995 announced + 496 withdrawn prefixes) | 818 |
| `rrc00`, `UPDATE` (30 s) | 613 | 261 | 1,323 | 86 |
| Session messages, all collectors (600 s) | 0.6 | | | 29 |

In the full stream `rrc25` alone had 2,196 messages/s and `rrc00` 672. The largest message was
18,864 bytes.

### Service (2026-12-04, about 03:30 UTC, `TestLiveRISLive`)

| Run | Messages/s | Events/s | Rows written | Bytes per row (compressed) |
|---|---|---|---|---|
| Default configuration: global tier `rrc00`, five watched prefixes, 60 s | 480 | 969 global, 0 watched | 100.0/s raw (the budget); 869/s counted only | 39.1 (200 uncompressed) |
| Watch tier only, watching `193.0.0.0/8` and `2a00::/16`, 30 s | 112 | 217 watched; 298/s prefixes outside the filter discarded | 216.5/s | 24.8 (186 uncompressed) |
| Same, earlier run without ClickHouse, 30 s | 48 | 86 watched; 211/s discarded | | |

In the default run the five watched prefixes (`193.0.0.0/21`, `2001:67c:2e8::/48`, `1.1.1.0/24`,
`8.8.8.0/24`, `9.9.9.0/24`) produced no event in 60 seconds. That is the normal state of a
stable prefix and the reason the watch tier is cheap. The second run watches far more address
space than a real watchlist would, to have something to measure.

`routing_stats_1m` matched the events received exactly in both runs (58,139 of 58,139 and 6,494
of 6,494), with 52,136 of the 58,139 arriving through `routing_stats_in`.

### What that means for storage

Arithmetic on the measured numbers, 7-day TTL of `routing_events`:

| Case | Rows/day | Per day | Steady state (7 days) |
|---|---|---|---|
| Global tier, default budget 100 rows/s | 8.6 million | 0.34 GB | 2.4 GB |
| `rrc00` without a budget (969 to 1,323 events/s) | 84 to 114 million | 3.3 to 4.5 GB | 23 to 31 GB |
| Full stream without a budget (15,491 events/s) | 1.3 billion | 52 GB | 366 GB |
| Watch tier, a real watchlist | near zero when quiet | | |
| Watch tier at the 217 events/s of the test run | 18.7 million | 0.46 GB | 3.2 GB |

The bytes per row come from 6,003 and 6,494 rows after `OPTIMIZE FINAL`. Larger parts usually
compress better; that is an expectation, not a measurement.

**`routing_stats_1m` is not small.** In the default run its 4 rows (2 minutes, IPv4 and IPv6)
took 49,437 bytes: 12.4 kB per row, because each row holds `uniq` states of thousands of
prefixes. For one global collector that is about 25 kB per minute, 36 MB per day and, with the
730-day TTL of migration 0001, about 26 GB. This is a property of the table from 0001, which this
package does not own. Options if that is too much: a shorter TTL, an hourly roll-up for old data,
or a smaller sketch such as `uniqCombined(12)`. Rows of collectors outside the global tier are
small (218 bytes in the watch-tier run).

### Memory

All bounds are options. Worst case, when everything is full:

- queues: 8,192 + 2,048 UPDATEs;
- writer: 200,000 + 20,000 events (about 200 bytes each plus shared paths, an estimate);
- counts: 500,000 tuples. The default run counted about 870 events per second this way, so a
  minute holds at most about 52,000 tuples;
- state: 500,000 routes, roughly 100 MB (estimate). 691 prefixes with 3,652 routes after 30 s of
  watching a /8 and a /16;
- withdrawal tracker: 300,000 tracked prefixes and 500,000 cached origins;
- VRPs: about 15 MB, twice that for a moment during a refresh.

CPU: parsing takes 13.6 µs per message on the development machine (`BenchmarkParseMessage` over
the captured samples). At the 5,925 messages per second of the full stream that is about 8 % of
one core.

## 9. Tests

`go test ./internal/routing/...`. No test sleeps to wait for a detector; the detectors take the
time as an argument.

- **Parser** against real messages (`testdata/ris_live_samples.jsonl`, 33 lines): announcements,
  withdrawals, IPv6, AS_SETs, communities, a large UPDATE, `ris_error`, `ris_subscribe_ok`,
  `pong`, `OPEN`, `NOTIFICATION`.
- **Client** against a fake RIS Live WebSocket server on a random port: subscriptions, change of
  subscriptions without reconnect, reconnect and resubscribe, retry while the server is down,
  silent connection, message size limit, orderly shutdown.
- **RPKI**: RFC 6811 table (valid, invalid AS, invalid length, not found, AS0, overlapping ROAs,
  AS_SET origin), loaders for the three formats with fixtures, download validation (size, parse,
  minimum, shrink, force), conditional requests, `file://`.
- **Detectors** as event sequences: hijack-like origin seen by many peers, same organisation,
  sibling, more specific, RPKI weighting, single noisy peer and four other "no alarm" cases,
  warm-up learning, visibility loss and recovery with hysteresis, short dip, session reset, mass
  withdrawal by origin and by rate versus a single-peer reset, churn, leak pattern, adoption after
  a restart, bounds of the state table.
- **Service** against the fake server: runs with an empty watchlist and with ClickHouse down,
  backpressure order and exact drop accounting, bounded writer buffers, subscriptions following
  the watchlist, warm-up after start and reconnect, RPKI annotation and "unknown when stale".
- **Integration** with `testdb` (throwaway PostgreSQL and ClickHouse databases): automatic
  watchlist from a node, an IP target and a host-name target; events into `routing_events`;
  `routing_stats_1m` counting every event once through both materialized views; one anomaly and
  one `routing_notable` row for a hijack-like change; deduplication and escalation; published
  event; `external_sources`; a second process closing the adopted anomaly. Skipped when the
  databases are not reachable.
- **MRT** (`mrt_test.go`): real RouteViews excerpts (two UPDATES files, IPv4 and IPv6, two RIB
  files), the same excerpt through bzip2, 17 synthetic cases (AS4_PATH merge, AS_SET, ADD-PATH,
  MP_REACH/UNREACH, extended length, state changes, NOTIFICATION, truncated and lying lengths),
  a malformed record in the middle of a file, framing errors, and `FuzzParseMRT` with the
  excerpts and the synthetic records as seed corpus (`go test -run XXX -fuzz FuzzParseMRT
  ./internal/routing`; several minutes, about 700,000 inputs, no failure).
- **RouteViews** (`routeviews_test.go`) against a fake archive on a random port: listing parser,
  only the newest ready file after a start, the next file once, previous month, watched events
  with source `routeviews`, broken bzip2, size limits, retries, catching up oldest first within
  the bound (`TestSelectRouteViewsFiles` for the selection), the strict policy
  refusing a private address before any connection, health rows, and the detector rules
  (archived sightings count for an origin change, not for visibility, mass withdrawal or churn).
  `routeviews_db_test.go` (throwaway database, skipped without one): the position survives a new
  reader, the backlog after the restart is cut to the bound and read oldest first, a stale
  writer cannot move the position back, and a second run of the reader loads it again.
- **Live**, only with `NETPULSE_TEST_INTERNET=1`: `TestLiveRISLive` (30 s, watch tier only by
  default; asserts that every event is well formed, that nothing was dropped and that there were
  no parse errors), `TestLiveRPKISource` (one download, validates five well-known routes),
  `TestLiveRIPEstat` (two requests). `NETPULSE_TEST_RIS_COLLECTORS=rrc00`,
  `NETPULSE_TEST_RIS_WATCH`, `NETPULSE_TEST_RIS_SECONDS` and `NETPULSE_TEST_RIS_CLICKHOUSE=1`
  turn the first one into the measurement of section 8.

Test data:

- `ris_live_samples.jsonl`: captured from RIS Live on 2026-12-03, unmodified lines.
- `vrps_routinator.json`, `vrps_rpkiclient.json`, `vrps.csv`: 196 VRPs taken from the export of
  `rpki-validator.ripe.net` generated 2026-12-03T21:49:28Z, written in the three formats. The
  rpki-client file is that extract re-encoded in rpki-client's layout, not a download from an
  rpki-client instance.
- `ripestat_looking_glass.json`: response for `193.0.0.0/21` from 2026-12-03, reduced to three
  collectors with four peers each and without `community_info`.
- `ripestat_network_info.json`: response for `193.0.0.1` from 2026-12-04, unmodified.
- `mrt/`: excerpts of RouteViews archive files from 2026-12-04, cut at record boundaries, byte
  for byte. CC BY 4.0, attribution and origin in `mrt/SOURCE.txt`.

## 10. Limitations

- **Vantage points.** Everything is what RIS peers see, plus RouteViews peers 15 to 25 minutes
  late when the archive reader is on. A hijack that stays regional and reaches
  no RIS peer is invisible; a problem of one collector's peers can look bigger than it is.
- **The global tier is a sample.** With the default, mass withdrawals are judged from `rrc00`
  alone, and the by-origin rule knows only the prefixes it has seen announced since the start.
- **Stream-only baseline.** Without a RIB snapshot (seeding off, RIPEstat down, or more than
  1,000 requests per day unwanted) the state knows only peers that sent an update. Visibility is
  then judged more cautiously, and an unexpected origin that was already in place at the start is
  not seen until it is announced again. After a restart, an adopted origin finding is closed
  30 minutes after the warm-up if nothing shows that origin, even if a silent peer still has it.
- **Snapshot age.** A snapshot is a few minutes old. A withdrawal between the snapshot and the
  start of the stream is missed until the peer sends something for that prefix again.
- **Session resets.** They depend on RIS reporting them. In ten minutes of observation there were
  `OPEN` and `NOTIFICATION` messages but no `RIS_PEER_STATE`. A session that dies silently leaves
  its routes in the state until the visibility rule or the 24-hour forgetting removes them.
- **Route leaks.** One pattern, a fixed list, low confidence. It misses most leaks and can flag
  legitimate transit between two large networks through a third.
- **Same organisation.** Compared by name from `autonomous_systems`. Different spellings are
  missed; an empty table means every change counts as unrelated.
- **RPKI.** Origin validation only, no ASPA, no BGPsec. The annotation is as fresh as the last
  successful download, at most `NETPULSE_RPKI_MAX_AGE` old.
- **Duplicates.** A ClickHouse insert that failed after the server stored it is sent again.
- **Lost at shutdown.** Global events still in the queue when the process stops are not
  processed.
- **Clock.** Detector windows use the time of arrival, `routing_events.at` the timestamp of RIS.
  After a reconnect the two differ only by the delay of the stream.
- **One connection per process.** Two processes with the role `routing` would both connect and
  both write. Run the role once.
- **Node networks are visible in findings.** A finding about a node's prefix names that prefix,
  not an address. The watchlist entry in `details.watch` has `entity_type = 'node'`, so the public
  API can leave such findings out or hide the prefix.
