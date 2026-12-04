/**
 * Generated sentences of the demo, in the form the server sends them: the English sentence and,
 * next to it, the same sentence as key and params (LocalizedText).
 *
 * The English here follows backend/internal/incidents/text.go and backend/internal/routing word
 * for word, and the keys and params are those of the server. apps/web checks that rendering the
 * keys from the English dictionary of @netpulse/i18n gives the English sentences of the demo.
 */

import type { LocalizedText, LocalizedTextParam } from '../types';
import { pad } from './rng';

export interface Phrase {
  en: string;
  text: LocalizedText;
}

export function lt(key: string, params: Record<string, LocalizedTextParam> = {}): LocalizedText {
  return { key, params };
}

// ---------------------------------------------------------------------------
// Numbers and times as the server writes them
// ---------------------------------------------------------------------------

/** RFC 3339 in UTC with whole seconds, as loctext.Time. */
export function timeParam(ms: number): string {
  return new Date(Math.floor(ms / 1000) * 1000).toISOString().replace('.000Z', 'Z');
}

function clock(ms: number): string {
  const d = new Date(ms);
  return `${pad(d.getUTCHours(), 2)}:${pad(d.getUTCMinutes(), 2)}`;
}

function dateClock(ms: number): string {
  return `${new Date(ms).toISOString().slice(0, 10)} ${clock(ms)}`;
}

function sameDay(a: number, b: number): boolean {
  return new Date(a).toISOString().slice(0, 10) === new Date(b).toISOString().slice(0, 10);
}

function between(from: number, to: number): string {
  return sameDay(from, to)
    ? `between ${clock(from)} and ${clock(to)} UTC`
    : `between ${dateClock(from)} and ${dateClock(to)} UTC`;
}

function since(from: number, ref: number): string {
  return `since ${sameDay(from, ref) ? clock(from) : dateClock(from)} UTC`;
}

function plural(n: number, one: string, other: string): string {
  return `${n} ${n === 1 ? one : other}`;
}

/** The number incidents/text.go percent() writes: one decimal below 10, else whole. */
function pct(x: number): number {
  const r = Math.round(x);
  return x > 0 && x < 10 && Math.abs(x - r) >= 0.05 ? Math.round(x * 10) / 10 : r;
}

function percent(x: number): string {
  return `${pct(x)} %`;
}

function msValue(x: number): number {
  return x < 10 ? Math.round(x * 10) / 10 : Math.round(x);
}

function duration(minutes: number): Phrase {
  return { en: plural(minutes, 'minute', 'minutes'), text: lt('common.duration.minutes', { count: minutes }) };
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

const TYPE_NOUN: Record<string, string> = {
  dns: 'DNS queries',
  http: 'HTTP requests',
  tls: 'TLS handshakes',
  tcp: 'TCP connections',
  ping: 'pings',
};

function measurements(type: string, ip: 0 | 4 | 6): Phrase {
  const noun = TYPE_NOUN[type] ?? 'measurements';
  return { en: ip === 0 ? noun : `IPv${ip} ${noun}`, text: lt('incident.measurements', { type, ip }) };
}

function upperFirst(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

const TITLES = {
  isp_inside: 'connectivity problems seen from inside the network',
  resolver_elevated: 'elevated failure rate',
  latency: 'elevated latency',
  loss: 'packet loss',
  ipv6: 'failing over IPv6',
  routing_change: 'problems with a concurrent routing change',
  unreachable: 'not reachable from several networks',
  elevated: 'elevated failure rate',
} as const;

/** A title. `label` is the name of what the incident is about, as the server labels it. */
export function title(kind: keyof typeof TITLES, label: string): Phrase {
  const en = kind === 'resolver_elevated' ? `DNS resolver ${label}: ${TITLES[kind]}` : `${label}: ${TITLES[kind]}`;
  return { en, text: lt(`incident.title.${kind}`, { label }) };
}

interface Window {
  from: number;
  to: number;
}

interface Peak {
  affected: number;
  observing: number;
  networks: number;
}

export function availability(type: string, label: string, share: number, total: number, w: Window, peak: Peak): Phrase {
  const what = measurements(type, 0);
  let en = `${upperFirst(what.en)} to ${label} failed for ${percent(share)} of ${total} measurements ${between(w.from, w.to)}.`;
  if (peak.observing > 0) {
    en += ` At the peak, ${peak.affected} of ${plural(peak.observing, 'node', 'nodes')} in ${plural(peak.networks, 'network', 'networks')} saw failures.`;
  }
  return {
    en,
    text: lt('incident.observation.availability', {
      what: what.text,
      label,
      share: pct(share),
      total,
      from: timeParam(w.from),
      to: timeParam(w.to),
      ...peak,
    }),
  };
}

export function availabilityNodes(
  label: string,
  share: number,
  total: number,
  targets: number,
  targetNetworks: number,
  w: Window,
  peak: Peak,
): Phrase {
  let en = `Nodes in ${label} failed ${percent(share)} of ${total} measurements`;
  if (targets > 0) {
    en += ` to ${plural(targets, 'target', 'targets')}`;
    if (targetNetworks > 0) en += ` in ${plural(targetNetworks, 'network', 'networks')}`;
  }
  en += ` ${between(w.from, w.to)}.`;
  if (peak.observing > 0) {
    en += ` At the peak, ${peak.affected} of ${plural(peak.observing, 'node', 'nodes')} there were affected.`;
  }
  return {
    en,
    text: lt('incident.observation.availability_nodes', {
      label,
      share: pct(share),
      total,
      targets,
      target_networks: targetNetworks,
      from: timeParam(w.from),
      to: timeParam(w.to),
      ...peak,
    }),
  };
}

/** One IP version fails while the other keeps working. */
export function divergence(type: string, label: string, bad: 4 | 6, share: number, total: number, w: Window): Phrase {
  const good = bad === 6 ? 4 : 6;
  const what = measurements(type, 0);
  return {
    en: `IPv${bad} ${what.en} to ${label} failed for ${percent(share)} of ${total} measurements ${between(w.from, w.to)}, while IPv${good} kept working.`,
    text: lt('incident.observation.divergence', {
      bad: String(bad),
      good: String(good),
      what: what.text,
      label,
      share: pct(share),
      total,
      from: timeParam(w.from),
      to: timeParam(w.to),
    }),
  };
}

function peakEn(peak: Peak): string {
  return peak.observing > 0
    ? `, seen from ${peak.affected} of ${plural(peak.observing, 'node', 'nodes')} in ${plural(peak.networks, 'network', 'networks')}`
    : '';
}

export function latencyTo(label: string, before: number, after: number, sinceMs: number, asOf: number, peak: Peak): Phrase {
  const change = (100 * (after - before)) / before;
  return {
    en: `Median latency to ${label} rose from ${msValue(before)} ms to ${msValue(after)} ms (+${percent(change)})${peakEn(peak)} ${since(sinceMs, asOf)}.`,
    text: lt('incident.observation.latency_to', {
      label,
      since: timeParam(sinceMs),
      as_of: timeParam(asOf),
      ...peak,
      before_ms: msValue(before),
      after_ms: msValue(after),
      change: pct(change),
    }),
  };
}

export function lossRose(label: string, before: number, after: number, sinceMs: number, asOf: number, peak: Peak): Phrase {
  return {
    en: `Packet loss to ${label} rose from ${percent(before)} to ${percent(after)}${peakEn(peak)} ${since(sinceMs, asOf)}.`,
    text: lt('incident.observation.loss_rose', {
      label,
      since: timeParam(sinceMs),
      as_of: timeParam(asOf),
      ...peak,
      before: pct(before),
      after: pct(after),
    }),
  };
}

export function dropoutWithin(offline: number, total: number, label: string, minutes: number): Phrase {
  const window = duration(minutes);
  return {
    en: `${offline} of ${plural(total, 'node', 'nodes')} in ${label} went offline within ${window.en}.`,
    text: lt('incident.observation.dropout_within', { offline, total, label, window: window.text }),
  };
}

const ERROR_CLASSES: Record<string, string> = {
  timeout: 'timeouts',
  dns_timeout: 'DNS timeouts',
  dns_servfail: 'SERVFAIL answers',
  http_status: 'HTTP error statuses',
  connection_refused: 'refused connections',
  network_unreachable: 'unreachable networks',
};

/** Classes in the order the server sorts them: most frequent first. */
export function errorClasses(classes: [string, number][]): Phrase {
  const sorted = [...classes].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 3);
  return {
    en: `Most common failure types in the last window: ${sorted.map(([c, n]) => `${ERROR_CLASSES[c] ?? c} (${n})`).join(', ')}.`,
    text: lt('incident.observation.error_classes', {
      classes: sorted.map(([c, n]) => lt('incident.error_class', { class: c, count: n })),
    }),
  };
}

export function externalStatus(name: string, statusTitle: string, status: string): Phrase {
  return {
    en: `${name} reports on its status page: ${JSON.stringify(statusTitle)} (status: ${status}).`,
    text: lt('incident.observation.external_status', { name, title: statusTitle, status }),
  };
}

/** A routing event on a related prefix, with the summary of the routing observatory. */
export function routingObservation(prefix: string, event: Phrase, origin: number, previous: number, peers: number): Phrase {
  return {
    en: `A routing event was observed for prefix ${prefix}: ${event.en} (origin AS${origin}, previously AS${previous}, seen by ${plural(peers, 'peer', 'peers')}).`,
    text: lt('incident.observation.routing_event_details', {
      prefix,
      event: event.text,
      details: [
        lt('incident.routing_detail.origin', { asn: origin }),
        lt('incident.routing_detail.previously', { asn: previous }),
        lt('incident.routing_detail.seen_by', { peers }),
      ],
    }),
  };
}

// Hypotheses

export function limitedToAsn(label: string): Phrase {
  return {
    en: `The pattern is limited to nodes in ${label}, which suggests a problem in or near that network.`,
    text: lt('incident.hypothesis.limited_to_asn', { label }),
  };
}

/** The hypothesis on the independent networks, as the server chooses it. */
export function networksHypothesis(label: string, affected: number, observing: number, countries: number): Phrase {
  if (2 * affected >= observing) {
    return {
      en: `The problem is seen from ${plural(affected, 'independent network', 'independent networks')} in ${plural(countries, 'country', 'countries')}, which suggests a problem at ${label} or close to it rather than in the access networks.`,
      text: lt('incident.hypothesis.seen_from_many_networks', { label, networks: affected, countries }),
    };
  }
  return {
    en: `Only ${affected} of ${observing} observing networks are affected, which suggests a partial or regional problem rather than one that affects all users of ${label}.`,
    text: lt('incident.hypothesis.partial', { label, affected, observing }),
  };
}

const FIXED_HYPOTHESES = {
  dropout_only:
    'Nodes going offline is missing data, not proof of an outage. The network may be down, or the nodes may have lost contact for another reason.',
  ipv6_only:
    'IPv4 works while IPv6 fails, which suggests a problem on the IPv6 path or at the IPv6 address of the service.',
  latency_without_loss:
    'Latency is elevated without additional failures or packet loss, which suggests congestion or a longer path rather than an outage.',
  dns_timeouts: 'Most failed DNS queries are timeouts, which suggests the resolver is not reachable or not answering.',
  dns_servfail:
    'Most failed DNS queries are SERVFAIL answers, which suggests the resolver is reachable but cannot resolve names.',
} as const;

export function hypothesis(kind: keyof typeof FIXED_HYPOTHESES): Phrase {
  return { en: FIXED_HYPOTHESES[kind], text: lt(`incident.hypothesis.${kind}`) };
}

export function originChanged(prefix: string, previous: number, origin: number): Phrase {
  return {
    en: `The origin of ${prefix} changed from AS${previous} to AS${origin} at about the same time. This can be a hijack or a legitimate change. It is not confirmed.`,
    text: lt('incident.hypothesis.origin_changed', { prefix, previous, origin }),
  };
}

// Summary: the first observation and the state

export type StateText =
  | { status: 'not_confirmed' }
  | { status: 'confirmed_at'; at: number }
  | { status: 'resolved_at'; at: number }
  | { status: 'false_positive' };

function stateOf(state: StateText): Phrase {
  switch (state.status) {
    case 'not_confirmed':
      return { en: 'Not confirmed yet.', text: lt('incident.state.not_confirmed') };
    case 'confirmed_at':
      return { en: `Confirmed at ${clock(state.at)} UTC.`, text: lt('incident.state.confirmed_at', { at: timeParam(state.at) }) };
    case 'resolved_at':
      return { en: `Resolved at ${clock(state.at)} UTC.`, text: lt('incident.state.resolved_at', { at: timeParam(state.at) }) };
    case 'false_positive':
      return { en: 'Closed as a false positive.', text: lt('incident.state.false_positive') };
  }
}

export function incidentSummary(first: Phrase, state: StateText): Phrase {
  const s = stateOf(state);
  return { en: `${first.en} ${s.en}`, text: lt('incident.summary', { observation: first.text, state: s.text }) };
}

// ---------------------------------------------------------------------------
// Routing events
// ---------------------------------------------------------------------------

function peersOn(peers: number, collectors: number): string {
  return `${plural(peers, 'peer', 'peers')} on ${plural(collectors, 'collector', 'collectors')}`;
}

export function originChange(
  origin: number,
  prefix: string,
  previous: number,
  peers: number,
  collectors: number,
  rpki: 'invalid' | 'not_found' | 'valid' | 'unknown',
): Phrase {
  const rpkiEn = rpki === 'invalid' ? 'invalid (origin not authorised by the covering ROA)' : rpki.replace('_', ' ');
  return {
    en: `AS${origin} started originating ${prefix}, previously AS${previous}; seen by ${peersOn(peers, collectors)}; RPKI: ${rpkiEn}`,
    text: lt('routing.origin_change', {
      origin,
      prefix,
      more_specific: false,
      watched: prefix,
      history: 'previous',
      previous,
      expected: [],
      peers,
      collectors,
      rpki: lt('routing.rpki', { status: rpki, reason: rpki === 'invalid' ? 'invalid_asn' : '' }),
      relation: 'none',
      org: '',
    }),
  };
}

export function rpkiInvalid(prefix: string, origin: number, covering: number, peers: number, collectors: number): Phrase {
  return {
    en: `RPKI-invalid announcement of ${prefix} by AS${origin} (the covering ROA names AS${covering}), seen by ${peersOn(peers, collectors)}; not necessarily an attack`,
    text: lt('routing.rpki_invalid', {
      prefix,
      origin,
      reason: 'invalid_asn',
      covering: [lt('common.asn', { asn: covering })],
      more: false,
      peers,
      collectors,
    }),
  };
}

export function massWithdrawalOrigin(
  prefixes: number,
  origin: number,
  minutes: number,
  known: number,
  minPeerAsns: number,
  collectors: number,
): Phrase {
  const window = duration(minutes);
  const share = Math.round((100 * prefixes) / known);
  return {
    en: `${plural(prefixes, 'prefix', 'prefixes')} originated by AS${origin} were withdrawn within ${window.en} (${share}% of the ${known} prefixes seen from this AS), each confirmed by at least ${minPeerAsns} peer networks; seen on ${plural(collectors, 'collector', 'collectors')}`,
    text: lt('routing.mass_withdrawal_origin', {
      prefixes,
      origin,
      window: window.text,
      share,
      known,
      min_peer_asns: minPeerAsns,
      collectors,
    }),
  };
}

export function leakSuspected(prefix: string, leaker: number, upstream: number, learnedFrom: number, peerAsns: number, collectors: number): Phrase {
  return {
    en: `Possible route leak for ${prefix}: AS${leaker} appears between AS${upstream} and AS${learnedFrom} in paths from ${plural(peerAsns, 'peer network', 'peer networks')} on ${plural(collectors, 'collector', 'collectors')}; low confidence`,
    text: lt('routing.leak_suspected', {
      prefix,
      leaker,
      upstream,
      learned_from: learnedFrom,
      peer_asns: peerAsns,
      collectors,
    }),
  };
}

export function visibilityLost(prefix: string, carrying: number, known: number, threshold: number, minutes: number): Phrase {
  const share = Math.round((100 * carrying) / known);
  const lasted = duration(minutes);
  return {
    en: `${prefix} is visible at ${carrying} of ${plural(known, 'known peer', 'known peers')} (${share}%), below ${threshold}% for ${lasted.en}`,
    text: lt('routing.visibility_lost', {
      prefix,
      carrying,
      known,
      share,
      threshold,
      duration: lasted.text,
      stream: false,
    }),
  };
}

export function instability(prefix: string, updates: number, peers: number, minutes: number, baseline: number): Phrase {
  const window = duration(minutes);
  return {
    en: `${prefix} had ${plural(updates, 'update', 'updates')} from ${plural(peers, 'peer', 'peers')} in ${window.en}, baseline ${baseline} per window`,
    text: lt('routing.instability', { prefix, updates, peers, window: window.text, baseline }),
  };
}

export function newPrefix(origin: number, prefix: string, peers: number): Phrase {
  return {
    en: `AS${origin} started originating ${prefix} for the first time; seen by ${plural(peers, 'peer', 'peers')}`,
    text: lt('routing.new_prefix', { origin, prefix, peers }),
  };
}

export function pathChange(prefix: string, via: number, peers: number): Phrase {
  return {
    en: `The path to ${prefix} now passes AS${via} for ${plural(peers, 'peer', 'peers')}`,
    text: lt('routing.path_change', { prefix, via, peers }),
  };
}
