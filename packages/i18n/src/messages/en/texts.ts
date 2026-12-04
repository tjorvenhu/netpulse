/**
 * Generated sentences of the server: incident titles, summaries, observations and hypotheses,
 * summaries of routing events.
 *
 * The server sends each sentence in English and, next to it, as a key with params
 * (`title_text`, `summary_text`, `observations_text`, `hypotheses_text`). The keys are the paths
 * below (`incident.title.elevated` is `texts.incident.title.elevated`). renderText() in
 * ../texts.ts fills them in; a key that is missing here falls back to the English sentence.
 *
 * The English templates say exactly what the English sentences of the server say. texts.test.ts
 * renders the samples in backend/internal/{incidents,routing}/testdata/texts.golden.json and
 * compares them.
 *
 * Param conventions: times arrive as RFC 3339 and are shown as UTC clock times; nested texts and
 * lists of nested texts arrive rendered; booleans arrive as "true" or "false" for select.
 */
export const texts = {
  common: {
    asn: 'AS{asn}',
    duration: {
      hours: '{count, plural, one {# hour} other {# hours}}',
      minutes: '{count, plural, one {# minute} other {# minutes}}',
      min_sec: '{min} min {sec} s',
      seconds: '{count, plural, one {# second} other {# seconds}}',
    },
  },
  incident: {
    measurements:
      '{ip, select, 4 {IPv4 } 6 {IPv6 } other {}}{type, select, dns {DNS queries} http {HTTP requests} tls {TLS handshakes} tcp {TCP connections} ping {pings} quic {QUIC handshakes} ntp {NTP queries} traceroute {traceroutes} other {measurements}}',
    label: {
      platform: 'Measurement platform',
      monitored_targets: '{count, plural, one {# monitored target} other {# monitored targets}}',
      provider_targets: '{name} ({count, plural, one {# target} other {# targets}})',
      target_id: 'target {id}',
      the_target: 'the target',
    },
    platform_reason:
      '{reason, select, ingest_lag {ingest lag} ingest_stalled {ingest stalled} mass_offline {many nodes offline at once} volume_collapse {measurement volume collapsed} other {{reason}}}',
    title: {
      platform: 'Measurement platform: {reasons}',
      platform_degraded: 'Measurement platform: degraded',
      widespread: 'Widespread failures across {label}',
      resolver_failing: 'DNS resolver {label}: queries failing',
      resolver_elevated: 'DNS resolver {label}: elevated failure rate',
      dns_failing: 'DNS {label}: queries failing',
      dns_elevated: 'DNS {label}: elevated failure rate',
      latency_inside: '{label}: elevated latency from inside the network',
      latency: '{label}: elevated latency',
      loss_inside: '{label}: packet loss from inside the network',
      loss: '{label}: packet loss',
      ipv6: '{label}: failing over IPv6',
      ipv4: '{label}: failing over IPv4',
      tls: '{label}: TLS handshakes failing',
      routing_change: '{label}: problems with a concurrent routing change',
      origin_change: '{label}: problems with a concurrent origin change on a related prefix',
      nodes_offline: '{label}: nodes went offline together',
      regional: '{label}: connectivity problems across several networks',
      isp_inside: '{label}: connectivity problems seen from inside the network',
      unreachable: '{label}: not reachable from several networks',
      elevated: '{label}: elevated failure rate',
    },
    observation: {
      availability:
        '{what} to {label} failed for {share, number} % of {total, plural, one {# measurement} other {# measurements}} between {from} and {to} UTC.{observing, plural, =0 {} other { At the peak, {affected, number} of {observing, plural, one {# node} other {# nodes}} in {networks, plural, one {# network} other {# networks}} saw failures.}}',
      availability_from:
        'From {label}, {what} to {target} failed for {share, number} % of {total, plural, one {# measurement} other {# measurements}} between {from} and {to} UTC.',
      availability_nodes:
        'Nodes in {label} failed {share, number} % of {total, plural, one {# measurement} other {# measurements}}{targets, plural, =0 {} other { to {targets, plural, one {# target} other {# targets}}{target_networks, plural, =0 {} one { in # network} other { in # networks}}}} between {from} and {to} UTC.{observing, plural, =0 {} other { At the peak, {affected, number} of {observing, plural, one {# node} other {# nodes}} there were affected.}}',
      divergence_both:
        'IPv{bad} {what} to {label} failed for {bad_share, number} % of {bad_total, plural, one {# measurement} other {# measurements}}, while IPv{good} failed for {good_share, number} % of {good_total, number}, between {from} and {to} UTC.',
      divergence:
        'IPv{bad} {what} to {label} failed for {share, number} % of {total, plural, one {# measurement} other {# measurements}} between {from} and {to} UTC, while IPv{good} kept working.',
      latency_to:
        'Median latency to {label} rose from {before_ms, number} ms to {after_ms, number} ms (+{change, number} %){observing, plural, =0 {} other {, seen from {affected, number} of {observing, plural, one {# node} other {# nodes}} in {networks, plural, one {# network} other {# networks}}}} since {since} UTC.',
      latency_from:
        'Median latency from {label} rose from {before_ms, number} ms to {after_ms, number} ms (+{change, number} %){observing, plural, =0 {} other {, seen from {affected, number} of {observing, plural, one {# node} other {# nodes}} in {networks, plural, one {# network} other {# networks}}}} since {since} UTC.',
      latency_above: 'Latency to {label} is above its baseline since {since} UTC.',
      loss_rose:
        'Packet loss to {label} rose from {before, number} % to {after, number} %{observing, plural, =0 {} other {, seen from {affected, number} of {observing, plural, one {# node} other {# nodes}} in {networks, plural, one {# network} other {# networks}}}} since {since} UTC.',
      loss_above:
        'Packet loss to {label} is above its baseline{observing, plural, =0 {} other {, seen from {affected, number} of {observing, plural, one {# node} other {# nodes}} in {networks, plural, one {# network} other {# networks}}}} since {since} UTC.',
      dropout_within:
        '{offline, number} of {total, plural, one {# node} other {# nodes}} in {label} went offline within {window}.',
      dropout:
        '{offline, number} of {total, plural, one {# node} other {# nodes}} in {label} went offline together.',
      routing_unknown: 'A routing event was observed on a related prefix.',
      routing_event: 'A routing event was observed for prefix {prefix}: {event}.',
      routing_event_details:
        'A routing event was observed for prefix {prefix}: {event} ({details}).',
      routing_prefix: 'A routing event was observed for prefix {prefix}.',
      routing_prefix_details: 'A routing event was observed for prefix {prefix} ({details}).',
      external_unknown: '{label} reports a problem on its status page.',
      external: '{name} reports on its status page: "{title}".',
      external_status: '{name} reports on its status page: "{title}" (status: {status}).',
      external_signal:
        '{name} reports {type, select, traffic_anomaly {a traffic anomaly} other {an outage}} for {label} since {since} UTC.',
      external_signal_ended:
        '{name} reported {type, select, traffic_anomaly {a traffic anomaly} other {an outage}} for {label} between {from} and {to} UTC.',
      path_to:
        '{changed, number} of {observed, plural, one {# measured path} other {# measured paths}} to {label} changed to an AS path not seen in the previous {days, plural, one {# day} other {# days}}.',
      path_from:
        '{changed, number} of {observed, plural, one {# measured path} other {# measured paths}} from {label} changed to an AS path not seen in the previous {days, plural, one {# day} other {# days}}.',
      path_several: 'Several traceroute paths to {label} changed.',
      platform_unknown: 'The measurement platform reports a problem.',
      platform: 'Measurement platform: {details}. Conclusions about the Internet are paused.',
      error_classes: 'Most common failure types in the last window: {classes}.',
      further:
        '{count, plural, one {# further anomaly is} other {# further anomalies are}} linked as evidence.',
    },
    routing_kind:
      '{kind, select, origin_change {origin change} mass_withdrawal {mass withdrawal} leak_suspected {leak suspected} rpki_invalid {rpki invalid} visibility_loss {visibility loss} instability {instability} new_prefix {new prefix} path_change {path change} other {{kind}}}',
    routing_detail: {
      origin: 'origin AS{asn}',
      previously: 'previously AS{asn}',
      seen_by: 'seen by {peers, plural, one {# peer} other {# peers}}',
    },
    platform_detail: {
      ingest_lag: 'the newest measurement is {seconds} s old',
      mass_offline:
        '{offline, number} of {total, plural, one {# node} other {# nodes}} went offline at once',
      volume: 'measurement volume is at {share, number} % of the expected volume',
    },
    error_class:
      '{class, select, timeout {timeouts} dns_timeout {DNS timeouts} dns_servfail {SERVFAIL answers} dns_nxdomain {NXDOMAIN answers} dns_refused {refused DNS queries} connection_refused {refused connections} connection_reset {connection resets} tls_handshake {failed TLS handshakes} tls_cert_expired {expired certificates} tls_cert_invalid {invalid certificates} http_status {HTTP error statuses} packet_loss {lost pings} no_icmp_reply {lost pings} network_unreachable {unreachable networks} host_unreachable {unreachable networks} no_route {unreachable networks} other {{class}}} ({count, number})',
    comparison:
      '{kind, select, dns_resolvers {other DNS resolvers} cdns {other CDNs} cloud_regions {other cloud regions} other {comparable targets}}',
    hypothesis: {
      limited_to_asn:
        'The pattern is limited to nodes in {label}, which suggests a problem in or near that network.',
      limited_to_country_networks:
        'The pattern is limited to nodes in {label}, across {networks, number} networks, which suggests a regional problem.',
      limited_to_country:
        'The pattern is limited to nodes in {label}, which suggests a regional problem.',
      seen_from_many_networks_global:
        'The problem is seen from {networks, plural, one {# independent network} other {# independent networks}} in {countries, plural, one {# country} other {# countries}} and affects {label}, which suggests a widespread problem rather than a problem at a single service.',
      partial_global:
        'Only {affected, number} of {observing, number} observing networks see the failures of {label}, which suggests a regional problem rather than a global one.',
      seen_from_many_networks:
        'The problem is seen from {networks, plural, one {# independent network} other {# independent networks}} in {countries, plural, one {# country} other {# countries}}, which suggests a problem at {label} or close to it rather than in the access networks.',
      partial:
        'Only {affected, number} of {observing, number} observing networks are affected, which suggests a partial or regional problem rather than one that affects all users of {label}.',
      dropout_only:
        'Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.',
      ipv6_only:
        'IPv4 works while IPv6 fails, which suggests a problem on the IPv6 path or at the IPv6 address of the service.',
      ipv4_only:
        'IPv6 works while IPv4 fails, which suggests a problem on the IPv4 path or at the IPv4 address of the service.',
      latency_without_loss:
        'Latency is elevated without additional failures or packet loss, which suggests congestion or a longer path rather than an outage.',
      provider_wide_of:
        '{affected, number} of {total, number} monitored targets of {name} are affected at the same time, which suggests a problem at the provider rather than at a single service.',
      provider_wide:
        '{affected, plural, one {# monitored target of {name} is} other {# monitored targets of {name} are}} affected at the same time, which suggests a problem at the provider rather than at a single service.',
      dns_timeouts:
        'Most failed DNS queries are timeouts, which suggests the resolver is not reachable or not answering.',
      dns_servfail:
        'Most failed DNS queries are SERVFAIL answers, which suggests the resolver is reachable but cannot resolve names.',
      origin_changed:
        'The origin of {prefix} changed from AS{previous} to AS{origin} at about the same time. This can be a hijack or a legitimate change. It is not confirmed.',
      origin_new:
        'A new origin AS{origin} was seen for {prefix} at about the same time. This can be a hijack or a legitimate change. It is not confirmed.',
      rpki_invalid:
        'An announcement of {prefix} by AS{origin} is RPKI invalid. This can be a hijack or a misconfiguration. It is not confirmed.',
      routing_change:
        'A routing change on a related prefix ({prefix}) was observed at about the same time. It may be related. This is not confirmed.',
    },
    diagnosis: {
      tcp_ok_tls_fails:
        'TCP connections to {label} succeed while TLS or HTTP requests fail, which points at the TLS or application layer rather than at basic reachability.',
      ipv4_ok_ipv6_fails:
        'Diagnostic measurements work over IPv4 and fail over IPv6, which points at the IPv6 path or the IPv6 address of the service.',
      ipv6_ok_ipv4_fails:
        'Diagnostic measurements work over IPv6 and fail over IPv4, which points at the IPv4 path or the IPv4 address of the service.',
      alternatives_ok:
        '{alternatives} work from the affected area, which points at {label} rather than at the access networks.',
      alternatives_fail:
        '{alternatives} also fail from the affected area, which points at the affected networks rather than at {label}.',
      inside_fails_outside_ok:
        'Diagnostic measurements fail inside the affected area and work outside, which suggests the problem is limited to that area.',
      path_changed:
        'The route to {label} changed at AS hop {hop}. The change may be related. This is not confirmed.',
    },
    summary: '{observation} {state}',
    state: {
      not_confirmed: 'Not confirmed yet.',
      confirmed: 'Confirmed.',
      confirmed_at: 'Confirmed at {at} UTC.',
      monitoring: 'No further signals. The recovery is being watched.',
      monitoring_since: 'No further signals since {since} UTC. The recovery is being watched.',
      resolved: 'Resolved.',
      resolved_at: 'Resolved at {at} UTC.',
      false_positive: 'Closed as a false positive.',
    },
  },
  routing: {
    rpki: '{status, select, valid {valid} invalid {{reason, select, invalid_asn {invalid (origin not authorised by the covering ROA)} invalid_length {invalid (more specific than the ROA allows)} no_origin_as {invalid (path ends in an AS_SET)} other {invalid}}} not_found {not found} other {unknown}}',
    origin_change:
      'AS{origin} started originating {prefix}{more_specific, select, true {, a more specific of watched {watched}} other {}}{history, select, previous {, previously AS{previous}} expected {, expected {expected}} other {}}; seen by {peers, plural, one {# peer} other {# peers}} on {collectors, plural, one {# collector} other {# collectors}}; RPKI: {rpki}{relation, select, same_org {; both ASes belong to {org}} sibling {; both ASes are configured as siblings} other {}}',
    rpki_invalid:
      'RPKI-invalid announcement of {prefix} by {origin, select, 0 {an AS_SET origin} other {AS{origin}}} ({reason, select, invalid_length {the prefix is more specific than the ROA allows} no_origin_as {the path ends in an AS_SET} other {the covering ROA names {covering}{more, select, true { and others} other {}}}}), seen by {peers, plural, one {# peer} other {# peers}} on {collectors, plural, one {# collector} other {# collectors}}; not necessarily an attack',
    leak_suspected:
      'Possible route leak for {prefix}: AS{leaker} appears between AS{upstream} and AS{learned_from} in paths from {peer_asns, plural, one {# peer network} other {# peer networks}} on {collectors, plural, one {# collector} other {# collectors}}; low confidence',
    instability:
      '{prefix} had {updates, plural, one {# update} other {# updates}} from {peers, plural, one {# peer} other {# peers}} in {window}, baseline {baseline, number} per window',
    visibility_recovered:
      '{prefix} is visible again at {carrying, number} of {known, plural, one {# known peer} other {# known peers}} ({share}%) after {lost_for}',
    visibility_lost:
      '{prefix} is visible at {carrying, number} of {known, plural, one {# known peer} other {# known peers}} ({share}%), below {threshold}% for {duration}{stream, select, true {; known peers are only those seen in the live stream} other {}}',
    mass_withdrawal_rate:
      '{collector} saw {prefixes, plural, one {# prefix} other {# prefixes}} withdrawn by at least {min_peer_asns} peer networks each within one minute, baseline {baseline, number} per minute; {withdrawals, plural, one {# withdrawal} other {# withdrawals}} from {peers, plural, one {# peer} other {# peers}} in total',
    mass_withdrawal_origin:
      '{prefixes, plural, one {# prefix} other {# prefixes}} originated by AS{origin} were withdrawn within {window} ({share}% of the {known, number} prefixes seen from this AS), each confirmed by at least {min_peer_asns} peer networks; seen on {collectors, plural, one {# collector} other {# collectors}}',
    // Kinds the routing observatory does not phrase yet; the demo uses them.
    new_prefix:
      'AS{origin} started originating {prefix} for the first time; seen by {peers, plural, one {# peer} other {# peers}}',
    path_change:
      'The path to {prefix} now passes AS{via} for {peers, plural, one {# peer} other {# peers}}',
  },
};
