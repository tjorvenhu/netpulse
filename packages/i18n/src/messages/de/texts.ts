import type { Shape } from '../../translator';
import type { texts as en } from '../en/texts';

/**
 * Labels arrive as names ("Quad9", "AS3320 Deutsche Telekom AG") or as nested texts ("das Ziel",
 * "10 überwachte Ziele"). Templates put them where the case does not change the word: after
 * "an", "auf", "für" (accusative) or after a colon.
 */
export const texts: Shape<typeof en> = {
  common: {
    asn: 'AS{asn}',
    duration: {
      hours: '{count, plural, one {# Stunde} other {# Stunden}}',
      minutes: '{count, plural, one {# Minute} other {# Minuten}}',
      min_sec: '{min} min {sec} s',
      seconds: '{count, plural, one {# Sekunde} other {# Sekunden}}',
    },
  },
  incident: {
    measurements:
      '{ip, select, 4 {IPv4-} 6 {IPv6-} other {}}{type, select, dns {DNS-Abfragen} http {HTTP-Anfragen} tls {TLS-Handshakes} tcp {TCP-Verbindungen} ping {Pings} quic {QUIC-Handshakes} ntp {NTP-Abfragen} traceroute {Traceroutes} other {Messungen}}',
    label: {
      platform: 'Messplattform',
      monitored_targets: '{count, plural, one {# überwachtes Ziel} other {# überwachte Ziele}}',
      provider_targets: '{name} ({count, plural, one {# Ziel} other {# Ziele}})',
      target_id: 'Ziel {id}',
      the_target: 'das Ziel',
    },
    platform_reason:
      '{reason, select, ingest_lag {Verzögerung bei der Aufnahme} ingest_stalled {Aufnahme steht still} mass_offline {viele Knoten gleichzeitig offline} volume_collapse {Messvolumen eingebrochen} other {{reason}}}',
    title: {
      platform: 'Messplattform: {reasons}',
      platform_degraded: 'Messplattform: eingeschränkt',
      widespread: 'Verbreitete Ausfälle: {label}',
      resolver_failing: 'DNS-Resolver {label}: Abfragen schlagen fehl',
      resolver_elevated: 'DNS-Resolver {label}: erhöhte Fehlerrate',
      dns_failing: 'DNS {label}: Abfragen schlagen fehl',
      dns_elevated: 'DNS {label}: erhöhte Fehlerrate',
      latency_inside: '{label}: erhöhte Latenz innerhalb des Netzes',
      latency: '{label}: erhöhte Latenz',
      loss_inside: '{label}: Paketverlust innerhalb des Netzes',
      loss: '{label}: Paketverlust',
      ipv6: '{label}: Fehler über IPv6',
      ipv4: '{label}: Fehler über IPv4',
      tls: '{label}: TLS-Handshakes schlagen fehl',
      routing_change: '{label}: Probleme bei gleichzeitiger Routing-Änderung',
      origin_change:
        '{label}: Probleme bei gleichzeitigem Origin-Wechsel auf einem verwandten Präfix',
      nodes_offline: '{label}: Knoten gemeinsam offline',
      regional: '{label}: Verbindungsprobleme in mehreren Netzen',
      isp_inside: '{label}: Verbindungsprobleme innerhalb des Netzes',
      unreachable: '{label}: aus mehreren Netzen nicht erreichbar',
      elevated: '{label}: erhöhte Fehlerrate',
    },
    observation: {
      availability:
        '{what} an {label} schlugen zwischen {from} und {to} UTC bei {share, number} % von {total, plural, one {# Messung} other {# Messungen}} fehl.{observing, plural, =0 {} other { Am Höhepunkt sahen {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} in {networks, plural, one {# Netz} other {# Netzen}} Fehler.}}',
      availability_from:
        'Aus {label} schlugen {what} an {target} zwischen {from} und {to} UTC bei {share, number} % von {total, plural, one {# Messung} other {# Messungen}} fehl.',
      availability_nodes:
        'Knoten in {label} scheiterten bei {share, number} % von {total, plural, one {# Messung} other {# Messungen}}{targets, plural, =0 {} other { an {targets, plural, one {# Ziel} other {# Zielen}}{target_networks, plural, =0 {} one { in # Netz} other { in # Netzen}}}} zwischen {from} und {to} UTC.{observing, plural, =0 {} other { Am Höhepunkt waren dort {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} betroffen.}}',
      divergence_both:
        '{what} über IPv{bad} an {label} schlugen zwischen {from} und {to} UTC bei {bad_share, number} % von {bad_total, plural, one {# Messung} other {# Messungen}} fehl, über IPv{good} bei {good_share, number} % von {good_total, number}.',
      divergence:
        '{what} über IPv{bad} an {label} schlugen zwischen {from} und {to} UTC bei {share, number} % von {total, plural, one {# Messung} other {# Messungen}} fehl, über IPv{good} funktionierten sie weiter.',
      latency_to:
        'Die mittlere Latenz zu {label} stieg seit {since} UTC von {before_ms, number} ms auf {after_ms, number} ms (+{change, number} %){observing, plural, =0 {} other {, gesehen von {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} in {networks, plural, one {# Netz} other {# Netzen}}}}.',
      latency_from:
        'Die mittlere Latenz aus {label} stieg seit {since} UTC von {before_ms, number} ms auf {after_ms, number} ms (+{change, number} %){observing, plural, =0 {} other {, gesehen von {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} in {networks, plural, one {# Netz} other {# Netzen}}}}.',
      latency_above: 'Die Latenz zu {label} liegt seit {since} UTC über ihrem Normalwert.',
      loss_rose:
        'Der Paketverlust zu {label} stieg seit {since} UTC von {before, number} % auf {after, number} %{observing, plural, =0 {} other {, gesehen von {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} in {networks, plural, one {# Netz} other {# Netzen}}}}.',
      loss_above:
        'Der Paketverlust zu {label} liegt seit {since} UTC über seinem Normalwert{observing, plural, =0 {} other {, gesehen von {affected, number} von {observing, plural, one {# Knoten} other {# Knoten}} in {networks, plural, one {# Netz} other {# Netzen}}}}.',
      dropout_within:
        '{offline, number} von {total, plural, one {# Knoten} other {# Knoten}} in {label} gingen innerhalb von {window} offline.',
      dropout:
        '{offline, number} von {total, plural, one {# Knoten} other {# Knoten}} in {label} gingen gemeinsam offline.',
      routing_unknown: 'Auf einem verwandten Präfix wurde ein Routing-Ereignis beobachtet.',
      routing_event: 'Für das Präfix {prefix} wurde ein Routing-Ereignis beobachtet: {event}.',
      routing_event_details:
        'Für das Präfix {prefix} wurde ein Routing-Ereignis beobachtet: {event} ({details}).',
      routing_prefix: 'Für das Präfix {prefix} wurde ein Routing-Ereignis beobachtet.',
      routing_prefix_details:
        'Für das Präfix {prefix} wurde ein Routing-Ereignis beobachtet ({details}).',
      external_unknown: '{label} meldet ein Problem auf der eigenen Statusseite.',
      external: '{name} meldet auf der eigenen Statusseite: „{title}“.',
      external_status: '{name} meldet auf der eigenen Statusseite: „{title}“ (Status: {status}).',
      external_signal:
        '{name} meldet seit {since} UTC {type, select, traffic_anomaly {eine Verkehrsanomalie} other {einen Ausfall}} für {label}.',
      external_signal_ended:
        '{name} meldete zwischen {from} und {to} UTC {type, select, traffic_anomaly {eine Verkehrsanomalie} other {einen Ausfall}} für {label}.',
      path_to:
        '{changed, number} von {observed, plural, one {# gemessenen Pfad} other {# gemessenen Pfaden}} zu {label} wechselten auf einen AS-Pfad, der {days, plural, one {am Tag davor} other {in den # Tagen davor}} nicht zu sehen war.',
      path_from:
        '{changed, number} von {observed, plural, one {# gemessenen Pfad} other {# gemessenen Pfaden}} aus {label} wechselten auf einen AS-Pfad, der {days, plural, one {am Tag davor} other {in den # Tagen davor}} nicht zu sehen war.',
      path_several: 'Mehrere Traceroute-Pfade zu {label} haben sich geändert.',
      platform_unknown: 'Die Messplattform meldet ein Problem.',
      platform: 'Messplattform: {details}. Schlüsse über das Internet sind ausgesetzt.',
      error_classes: 'Häufigste Fehlerarten im letzten Zeitfenster: {classes}.',
      further:
        '{count, plural, one {# weitere Anomalie ist} other {# weitere Anomalien sind}} als Beleg verknüpft.',
    },
    routing_kind:
      '{kind, select, origin_change {Origin-Wechsel} mass_withdrawal {Massenrückzug} leak_suspected {Verdacht auf Route-Leak} rpki_invalid {RPKI-ungültig} visibility_loss {Sichtbarkeitsverlust} instability {Instabilität} new_prefix {neues Präfix} path_change {Pfadänderung} other {{kind}}}',
    routing_detail: {
      origin: 'Origin AS{asn}',
      previously: 'vorher AS{asn}',
      seen_by: 'gesehen von {peers, plural, one {# Peer} other {# Peers}}',
    },
    platform_detail: {
      ingest_lag: 'die neueste Messung ist {seconds, number} s alt',
      mass_offline:
        '{offline, number} von {total, plural, one {# Knoten} other {# Knoten}} gingen gleichzeitig offline',
      volume: 'das Messvolumen liegt bei {share, number} % des erwarteten Volumens',
    },
    error_class:
      '{class, select, timeout {Zeitüberschreitungen} dns_timeout {DNS-Zeitüberschreitungen} dns_servfail {SERVFAIL-Antworten} dns_nxdomain {NXDOMAIN-Antworten} dns_refused {abgelehnte DNS-Abfragen} connection_refused {abgelehnte Verbindungen} connection_reset {zurückgesetzte Verbindungen} tls_handshake {fehlgeschlagene TLS-Handshakes} tls_cert_expired {abgelaufene Zertifikate} tls_cert_invalid {ungültige Zertifikate} http_status {HTTP-Fehlerstatus} packet_loss {verlorene Pings} no_icmp_reply {verlorene Pings} network_unreachable {unerreichbare Netze} host_unreachable {unerreichbare Netze} no_route {unerreichbare Netze} other {{class}}} ({count, number})',
    comparison:
      '{kind, select, dns_resolvers {andere DNS-Resolver} cdns {andere CDNs} cloud_regions {andere Cloud-Regionen} other {vergleichbare Ziele}}',
    hypothesis: {
      limited_to_asn:
        'Das Muster beschränkt sich auf Knoten in {label}. Das deutet auf ein Problem in diesem Netz oder in seiner Nähe hin.',
      limited_to_country_networks:
        'Das Muster beschränkt sich auf Knoten in {label}, verteilt auf {networks, number} Netze. Das deutet auf ein regionales Problem hin.',
      limited_to_country:
        'Das Muster beschränkt sich auf Knoten in {label}. Das deutet auf ein regionales Problem hin.',
      seen_from_many_networks_global:
        'Das Problem ist aus {networks, plural, one {# unabhängigen Netz} other {# unabhängigen Netzen}} in {countries, plural, one {# Land} other {# Ländern}} zu sehen und betrifft {label}. Das deutet auf ein verbreitetes Problem hin, nicht auf ein Problem bei einem einzelnen Dienst.',
      partial_global:
        'Nur {affected, number} von {observing, number} beobachtenden Netzen sehen die Ausfälle. Betroffen: {label}. Das deutet auf ein regionales Problem hin, nicht auf ein globales.',
      seen_from_many_networks:
        'Das Problem ist aus {networks, plural, one {# unabhängigen Netz} other {# unabhängigen Netzen}} in {countries, plural, one {# Land} other {# Ländern}} zu sehen. Das deutet auf ein Problem bei {label} oder in der Nähe hin, nicht in den Zugangsnetzen.',
      partial:
        'Nur {affected, number} von {observing, number} beobachtenden Netzen sind betroffen. Das deutet auf ein teilweises oder regionales Problem hin, nicht auf eines, das alle Nutzer von {label} trifft.',
      dropout_only:
        'Knoten, die offline gehen, bedeuten fehlende Daten und sind kein Beweis für einen Ausfall. Das Netz kann ausgefallen sein, oder die Knoten haben aus einem anderen Grund den Kontakt verloren.',
      ipv6_only:
        'IPv4 funktioniert, IPv6 schlägt fehl. Das deutet auf ein Problem auf dem IPv6-Pfad oder bei der IPv6-Adresse des Dienstes hin.',
      ipv4_only:
        'IPv6 funktioniert, IPv4 schlägt fehl. Das deutet auf ein Problem auf dem IPv4-Pfad oder bei der IPv4-Adresse des Dienstes hin.',
      latency_without_loss:
        'Die Latenz ist erhöht, ohne zusätzliche Fehler oder Paketverlust. Das deutet eher auf Überlast oder einen längeren Pfad hin als auf einen Ausfall.',
      provider_wide_of:
        '{affected, number} von {total, number} überwachten Zielen von {name} sind gleichzeitig betroffen. Das deutet auf ein Problem beim Anbieter hin, nicht bei einem einzelnen Dienst.',
      provider_wide:
        '{affected, plural, one {# überwachtes Ziel von {name} ist} other {# überwachte Ziele von {name} sind}} gleichzeitig betroffen. Das deutet auf ein Problem beim Anbieter hin, nicht bei einem einzelnen Dienst.',
      dns_timeouts:
        'Die meisten fehlgeschlagenen DNS-Abfragen sind Zeitüberschreitungen. Das deutet darauf hin, dass der Resolver nicht erreichbar ist oder nicht antwortet.',
      dns_servfail:
        'Die meisten fehlgeschlagenen DNS-Abfragen sind SERVFAIL-Antworten. Das deutet darauf hin, dass der Resolver erreichbar ist, aber keine Namen auflösen kann.',
      origin_changed:
        'Der Origin von {prefix} wechselte etwa zur selben Zeit von AS{previous} zu AS{origin}. Das kann ein Hijack oder eine legitime Änderung sein. Es ist nicht bestätigt.',
      origin_new:
        'Für {prefix} wurde etwa zur selben Zeit ein neuer Origin AS{origin} gesehen. Das kann ein Hijack oder eine legitime Änderung sein. Es ist nicht bestätigt.',
      rpki_invalid:
        'Eine Ankündigung von {prefix} durch AS{origin} ist RPKI-ungültig. Das kann ein Hijack oder eine Fehlkonfiguration sein. Es ist nicht bestätigt.',
      routing_change:
        'Etwa zur selben Zeit wurde eine Routing-Änderung auf einem verwandten Präfix ({prefix}) beobachtet. Sie kann damit zusammenhängen. Das ist nicht bestätigt.',
    },
    diagnosis: {
      tcp_ok_tls_fails:
        'Für {label} gelingen TCP-Verbindungen, aber TLS- oder HTTP-Anfragen schlagen fehl. Das weist auf die TLS- oder Anwendungsebene hin, nicht auf die grundlegende Erreichbarkeit.',
      ipv4_ok_ipv6_fails:
        'Diagnosemessungen funktionieren über IPv4 und schlagen über IPv6 fehl. Das weist auf den IPv6-Pfad oder die IPv6-Adresse des Dienstes hin.',
      ipv6_ok_ipv4_fails:
        'Diagnosemessungen funktionieren über IPv6 und schlagen über IPv4 fehl. Das weist auf den IPv4-Pfad oder die IPv4-Adresse des Dienstes hin.',
      alternatives_ok:
        '{alternatives} funktionieren aus dem betroffenen Gebiet. Das weist auf {label} hin, nicht auf die Zugangsnetze.',
      alternatives_fail:
        '{alternatives} schlagen aus dem betroffenen Gebiet ebenfalls fehl. Das weist auf die betroffenen Netze hin, nicht auf {label}.',
      inside_fails_outside_ok:
        'Diagnosemessungen schlagen innerhalb des betroffenen Gebiets fehl und funktionieren außerhalb. Das deutet darauf hin, dass das Problem auf dieses Gebiet beschränkt ist.',
      path_changed:
        'Die Route für {label} änderte sich am AS-Hop {hop}. Die Änderung kann damit zusammenhängen. Das ist nicht bestätigt.',
    },
    summary: '{observation} {state}',
    state: {
      not_confirmed: 'Noch nicht bestätigt.',
      confirmed: 'Bestätigt.',
      confirmed_at: 'Bestätigt um {at} UTC.',
      monitoring: 'Keine weiteren Signale. Die Erholung wird beobachtet.',
      monitoring_since: 'Keine weiteren Signale seit {since} UTC. Die Erholung wird beobachtet.',
      resolved: 'Behoben.',
      resolved_at: 'Behoben um {at} UTC.',
      false_positive: 'Als Fehlalarm geschlossen.',
    },
  },
  routing: {
    rpki: '{status, select, valid {gültig} invalid {{reason, select, invalid_asn {ungültig (Origin nicht durch die abdeckende ROA autorisiert)} invalid_length {ungültig (spezifischer, als die ROA erlaubt)} no_origin_as {ungültig (Pfad endet in einem AS_SET)} other {ungültig}}} not_found {nicht gefunden} other {unbekannt}}',
    origin_change:
      'AS{origin} kündigt {prefix} an{more_specific, select, true {, ein spezifischeres Präfix des beobachteten {watched}} other {}}{history, select, previous {, vorher AS{previous}} expected {, erwartet {expected}} other {}}; gesehen von {peers, plural, one {# Peer} other {# Peers}} an {collectors, plural, one {# Collector} other {# Collectors}}; RPKI: {rpki}{relation, select, same_org {; beide AS gehören zu {org}} sibling {; beide AS sind als verwandt eingetragen} other {}}',
    rpki_invalid:
      'RPKI-ungültige Ankündigung von {prefix} durch {origin, select, 0 {einen AS_SET-Origin} other {AS{origin}}} ({reason, select, invalid_length {das Präfix ist spezifischer, als die ROA erlaubt} no_origin_as {der Pfad endet in einem AS_SET} other {die abdeckende ROA nennt {covering}{more, select, true { und weitere} other {}}}}), gesehen von {peers, plural, one {# Peer} other {# Peers}} an {collectors, plural, one {# Collector} other {# Collectors}}; nicht unbedingt ein Angriff',
    leak_suspected:
      'Möglicher Route-Leak für {prefix}: AS{leaker} erscheint zwischen AS{upstream} und AS{learned_from} in Pfaden von {peer_asns, plural, one {# Peer-Netz} other {# Peer-Netzen}} an {collectors, plural, one {# Collector} other {# Collectors}}; geringe Sicherheit',
    instability:
      '{prefix} hatte {updates, plural, one {# Update} other {# Updates}} von {peers, plural, one {# Peer} other {# Peers}} in {window}, Normalwert {baseline, number} je Zeitfenster',
    visibility_recovered:
      '{prefix} ist nach {lost_for} wieder bei {carrying, number} von {known, plural, one {# bekannten Peer} other {# bekannten Peers}} sichtbar ({share} %)',
    visibility_lost:
      '{prefix} ist bei {carrying, number} von {known, plural, one {# bekannten Peer} other {# bekannten Peers}} sichtbar ({share} %), seit {duration} unter {threshold} %{stream, select, true {; bekannte Peers sind nur die im Live-Stream gesehenen} other {}}',
    mass_withdrawal_rate:
      '{collector} sah {prefixes, plural, one {# Präfix} other {# Präfixe}}, die innerhalb einer Minute von jeweils mindestens {min_peer_asns} Peer-Netzen zurückgezogen wurden, Normalwert {baseline, number} je Minute; insgesamt {withdrawals, plural, one {# Rückzug} other {# Rückzüge}} von {peers, plural, one {# Peer} other {# Peers}}',
    mass_withdrawal_origin:
      '{prefixes, plural, one {# Präfix} other {# Präfixe}} von AS{origin} wurden innerhalb von {window} zurückgezogen ({share} % der {known, number} Präfixe dieses AS), jeweils bestätigt von mindestens {min_peer_asns} Peer-Netzen; gesehen an {collectors, plural, one {# Collector} other {# Collectors}}',
    new_prefix:
      'AS{origin} kündigt {prefix} zum ersten Mal an; gesehen von {peers, plural, one {# Peer} other {# Peers}}',
    path_change:
      'Der Pfad zu {prefix} führt jetzt für {peers, plural, one {# Peer} other {# Peers}} über AS{via}',
  },
};
