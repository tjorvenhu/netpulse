/**
 * Demo handlers of the admin API. Intelligence: incidents, anomalies, correlation, routing,
 * external sources. Coverage is served by routes-admin.ts.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 *
 * The open and historic incidents are the ones of the world (demo/incidents.ts), so the public
 * site and the operations center tell the same story. What only operators see (visibility,
 * origin, notes, manual incidents, the watchlist) lives in a per-world state of this module.
 * Validation follows backend/internal/adminapi/intel.
 */

import type { IncidentStatus, Severity } from '../types';
import type {
  AdminIncident,
  AdminIncidentDetail,
  AdminIncidentEvent,
  AdminIncidentEvidence,
  AdminRoutingEvent,
  Anomaly,
  Correlation,
  ExternalStatusEvent,
  WatchlistEntry,
} from '../types-admin-ops';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import { findIncident, incidentDetail, isOpen, routingEvents } from './incidents';
import { listReply, oneOf, type ListSpec } from './lists';
import type { DemoIncident, IncidentKind, World } from './model';
import { DAY, HOUR, iso, MINUTE, pad, rngFor, round } from './rng';
import { aggregateMeta } from './routes-public';
import { SEVERITY_RANK } from './incidents';

const ADMIN = '/api/admin/v1';

const STATUSES: IncidentStatus[] = ['suspected', 'investigating', 'confirmed', 'monitoring', 'resolved', 'false_positive'];
const OPEN_STATUSES = STATUSES.slice(0, 4);
const SEVERITIES: Severity[] = ['informational', 'minor', 'moderate', 'major', 'critical'];
const IMPACTS = ['degraded', 'outage', 'unknown'] as const;
const CATEGORIES = [
  'global_internet_outage',
  'regional_internet_outage',
  'isp_outage',
  'cloud_region_outage',
  'datacenter_connectivity',
  'dns_resolver_outage',
  'authoritative_dns_issue',
  'cdn_degradation',
  'routing_anomaly',
  'ipv6_connectivity',
  'ipv4_connectivity',
  'tls_infrastructure',
  'service_outage',
  'elevated_latency',
  'packet_loss',
  'potential_bgp_hijack',
  'measurement_infrastructure',
] as const;
const MAX_MESSAGE = 4000;
const MAX_AFFECTED = 100;
const MAX_ORIGINS = 50;

/** The operator behind the demo session and two colleagues, for actors in timelines. */
const OPERATOR = { id: 'b7d0c1e2-0000-4000-8000-00000000d0e0', email: 'operator@demo.example' };
const COLLEAGUES = [
  { id: 'b7d0c1e2-0000-4000-8000-0000000000a1', email: 'keiko.arai@example.org' },
  { id: 'b7d0c1e2-0000-4000-8000-0000000000a2', email: 'luca.moretti@example.org' },
];

// ---------------------------------------------------------------------------
// State
// ---------------------------------------------------------------------------

interface IncidentExtra {
  visibility: 'public' | 'internal';
  origin: 'automatic' | 'manual';
  created_by: string | null;
  correlation_key: string;
  detected_at: string;
  confirmed_at: string | null;
  recovering_since: string | null;
  affected_targets: string[];
  /** Entries written in this session, newest first. */
  events: AdminIncidentEvent[];
}

interface IntelState {
  extras: Map<string, IncidentExtra>;
  /** Incidents created by operators in this session. Not part of the public world. */
  manual: DemoIncident[];
  anomalies: Anomaly[] | null;
  watchlist: WatchlistEntry[] | null;
  counter: number;
}

const states = new WeakMap<World, IntelState>();

function stateOf(world: World): IntelState {
  let state = states.get(world);
  if (!state) {
    state = { extras: new Map(), manual: [], anomalies: null, watchlist: null, counter: 0 };
    states.set(world, state);
  }
  return state;
}

function nextId(ctx: Ctx, kind: string): string {
  const state = stateOf(ctx.world);
  state.counter += 1;
  return rngFor(ctx.world.seed, 'intel-new', kind, state.counter, ctx.now).uuid();
}

function correlationKey(incident: DemoIncident): string {
  const { summary } = incident;
  if (incident.prefix) return `routing:${incident.prefix}`;
  if (summary.affected_asns[0] !== undefined) return `${summary.category}:asn:${summary.affected_asns[0]}`;
  if (summary.affected_countries[0]) return `${summary.category}:country:${summary.affected_countries[0]}`;
  return `${summary.category}:${summary.id.slice(0, 8)}`;
}

function extraOf(world: World, incident: DemoIncident): IncidentExtra {
  const state = stateOf(world);
  let extra = state.extras.get(incident.summary.id);
  if (!extra) {
    const { summary, startMs } = incident;
    const confirmed = summary.status === 'confirmed' || (summary.status === 'resolved' && summary.confidence > 0.8);
    extra = {
      visibility: summary.status === 'false_positive' ? 'internal' : 'public',
      origin: 'automatic',
      created_by: null,
      correlation_key: correlationKey(incident),
      detected_at: iso(startMs + 3 * MINUTE),
      confirmed_at: confirmed ? iso(startMs + 40 * MINUTE) : null,
      recovering_since: summary.status === 'monitoring' ? summary.updated_at : null,
      affected_targets: incident.targetSlug ? [world.targetBySlug.get(incident.targetSlug)?.admin.id ?? ''].filter(Boolean) : [],
      events: [],
    };
    state.extras.set(summary.id, extra);
  }
  return extra;
}

function allIncidents(world: World): DemoIncident[] {
  return [...stateOf(world).manual, ...world.incidents];
}

function findAny(world: World, key: string): DemoIncident | undefined {
  return (
    stateOf(world).manual.find((entry) => entry.summary.id === key || entry.summary.public_id === key) ??
    findIncident(world, key)
  );
}

function adminIncident(world: World, incident: DemoIncident): AdminIncident {
  const extra = extraOf(world, incident);
  return {
    ...incident.summary,
    visibility: extra.visibility,
    public: extra.visibility === 'public',
    origin: extra.origin,
    created_by: extra.created_by,
    correlation_key: extra.correlation_key,
    detected_at: extra.detected_at,
    confirmed_at: extra.confirmed_at,
    recovering_since: extra.recovering_since,
    affected_targets: extra.affected_targets,
  };
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

/** The ranks the server sorts by (lifecycle order), not the alphabet. */
const INCIDENT_STATUS_ORDER = ['suspected', 'investigating', 'confirmed', 'monitoring', 'resolved', 'false_positive'];
const ANOMALY_STATUS_ORDER = ['open', 'closed', 'dismissed'];

function rank(order: readonly string[], value: string): number {
  return order.indexOf(value) + 1;
}

/**
 * A text key that orders prefixes like PostgreSQL orders cidr: IPv4 before IPv6, then by address,
 * then by prefix length.
 */
export function prefixKey(prefix: string): string {
  const [address = '', length = '0'] = prefix.split('/');
  let family = '4';
  let hex = '';
  if (address.includes(':')) {
    family = '6';
    const [head = '', tail = ''] = address.split('::');
    const left = head ? head.split(':') : [];
    const right = address.includes('::') && tail ? tail.split(':') : [];
    const fill = address.includes('::') ? 8 - left.length - right.length : 0;
    const groups = [...left, ...Array<string>(Math.max(0, fill)).fill('0'), ...right];
    hex = groups.map((group) => group.padStart(4, '0')).join('');
  } else {
    hex = address
      .split('.')
      .map((octet) => Number(octet).toString(16).padStart(2, '0'))
      .join('');
  }
  return `${family}${hex.toLowerCase()}/${length.padStart(3, '0')}`;
}

const INCIDENT_LIST: ListSpec<AdminIncident> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    severity: (item, values) => oneOf(item.severity, values),
    category: (item, values) => oneOf(item.category, values),
    country: (item, values) => item.affected_countries.some((code) => oneOf(code, values)),
    asn: (item, values) => item.affected_asns.some((asn) => oneOf(asn, values)),
    public: (item, values) => values.some((value) => (value === 'true') === item.public),
    origin: (item, values) => oneOf(item.origin, values),
  },
  search: (item) => [item.title, item.public_id],
  sortable: [
    'started_at',
    'detected_at',
    'updated_at',
    'resolved_at',
    'severity',
    'status',
    'category',
    'title',
    'public_id',
    'confidence',
    'nodes_affected',
    'nodes_observing',
    'asns_affected',
  ],
  sort: {
    severity: (item) => SEVERITY_RANK[item.severity as Severity],
    status: (item) => rank(INCIDENT_STATUS_ORDER, item.status),
  },
  defaultSort: '-started_at',
};

function incidents(ctx: Ctx): Reply<AdminIncident[]> {
  const from = ctx.query.time('from');
  const to = ctx.query.time('to');
  const items = allIncidents(ctx.world)
    .filter((incident) => to === null || incident.startMs < to)
    .filter((incident) => from === null || (incident.endMs ?? Number.POSITIVE_INFINITY) >= from)
    .map((incident) => adminIncident(ctx.world, incident));
  return { ...listReply(items, ctx.query, INCIDENT_LIST), meta: aggregateMeta(ctx) };
}

const STATUS_KIND: Record<string, string> = { status: 'status_change', severity: 'severity_change', note: 'note' };

function statusEventKind(from: string, to: string): string {
  if (to === 'resolved') return 'resolved';
  if (closed(from) && !closed(to)) return 'reopened';
  if (to === 'monitoring') return 'recovery_started';
  return 'status_change';
}

function closed(status: string): boolean {
  return status === 'resolved' || status === 'false_positive';
}

/** The timeline of the world, in the admin form. Automatic entries have no actor. */
function worldTimeline(world: World, incident: DemoIncident, now: number, extra: IncidentExtra): AdminIncidentEvent[] {
  const base = incidentDetail(world, incident, now).timeline;
  const oldest = base[base.length - 1];
  return base.map((event) => {
    const operator = event.kind === 'note' || event.message.startsWith('An operator');
    let kind = STATUS_KIND[event.kind] ?? event.kind;
    if (event === oldest && event.kind === 'status') kind = 'detected';
    else if (event.kind === 'status') kind = statusEventKind(event.from_value, event.to_value);
    const actor = operator ? COLLEAGUES[0] : undefined;
    return {
      ...event,
      kind,
      public: extra.visibility === 'public' && event.kind !== 'note',
      actor_user_id: actor?.id ?? null,
      actor_email: actor?.email ?? null,
      details: {},
    };
  });
}

function detail(ctx: Ctx, incident: DemoIncident): AdminIncidentDetail {
  const { world, now } = ctx;
  const extra = extraOf(world, incident);
  const base = incidentDetail(world, incident, now);
  const manual = extra.origin === 'manual';
  const anomalies = anomalyList(world).filter((anomaly) => anomaly.incident_id === incident.summary.id);
  const rng = rngFor(incident.seed, 'admin-evidence');
  const evidence: AdminIncidentEvidence[] = manual
    ? []
    : base.evidence.map((entry, index) => ({
        ...entry,
        anomaly_id: entry.classification === 'observation' ? (anomalies[index]?.id ?? null) : null,
        weight: entry.classification === 'observation' ? round(rng.float(0.4, 1), 2) : entry.classification === 'confirmed' ? 1 : round(rng.float(0.1, 0.4), 2),
      }));
  const timeline = [...extra.events, ...(manual ? [] : worldTimeline(world, incident, now, extra))].sort((a, b) =>
    a.at < b.at ? 1 : a.at > b.at ? -1 : 0,
  );
  return {
    ...adminIncident(world, incident),
    summary: incident.text.summary,
    analysis: { ...base.analysis },
    anomalies,
    charts: manual ? [] : base.charts,
    charts_available: !manual,
    entities: base.entities,
    evidence,
    external_status: manual ? [] : base.external_status,
    external_signals: manual ? [] : (base.external_signals ?? []).map((signal) => ({ ...signal, public: true })),
    timeline,
  };
}

function incident(ctx: Ctx): Reply<AdminIncidentDetail> {
  const found = findAny(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('There is no incident with this id.');
  return { data: detail(ctx, found), meta: aggregateMeta(ctx) };
}

type Fields = { field: string; message: string }[];

function hasControl(text: string, allowNewlines: boolean): boolean {
  for (const char of text) {
    const code = char.charCodeAt(0);
    if (allowNewlines && (char === '\n' || char === '\t' || char === '\r')) continue;
    if (code < 0x20 || code === 0x7f) return true;
  }
  return false;
}

function line(fields: Fields, field: string, value: unknown, min: number, max: number): string {
  const text = typeof value === 'string' ? value.trim() : '';
  const length = [...text].length;
  if (typeof value !== 'string' || length < min || length > max || hasControl(text, false)) {
    fields.push({ field, message: `must have ${min} to ${max} characters on one line` });
  }
  return text;
}

function block(fields: Fields, field: string, value: unknown, min: number, max: number): string {
  if (value === undefined || value === null) value = '';
  const text = typeof value === 'string' ? value.trim() : '';
  const length = [...text].length;
  if (typeof value !== 'string' || length < min || length > max || hasControl(text, true)) {
    fields.push({ field, message: `must have ${min} to ${max} characters` });
  }
  return text;
}

function enumField<T extends string>(fields: Fields, field: string, value: unknown, allowed: readonly T[]): T {
  if (typeof value !== 'string' || !(allowed as readonly string[]).includes(value)) {
    fields.push({ field, message: `must be one of: ${allowed.join(', ')}` });
  }
  return value as T;
}

function countries(fields: Fields, value: unknown): string[] {
  const out = new Set<string>();
  for (const entry of Array.isArray(value) ? value : []) {
    const code = typeof entry === 'string' ? entry.trim().toUpperCase() : '';
    if (!/^[A-Z]{2}$/.test(code)) {
      fields.push({ field: 'affected_countries', message: 'must contain ISO 3166-1 alpha-2 country codes' });
      return [];
    }
    out.add(code);
  }
  if (out.size > MAX_AFFECTED) fields.push({ field: 'affected_countries', message: `accepts at most ${MAX_AFFECTED} values` });
  return [...out].sort();
}

function asns(fields: Fields, value: unknown): number[] {
  const out = new Set<number>();
  for (const entry of Array.isArray(value) ? value : []) {
    if (typeof entry !== 'number' || !Number.isInteger(entry) || entry < 1 || entry > 4_294_967_295) {
      fields.push({ field: 'affected_asns', message: 'must contain AS numbers between 1 and 4294967295' });
      return [];
    }
    out.add(entry);
  }
  if (out.size > MAX_AFFECTED) fields.push({ field: 'affected_asns', message: `accepts at most ${MAX_AFFECTED} values` });
  return [...out].sort((a, b) => a - b);
}

function providers(fields: Fields, value: unknown): string[] {
  const out = new Set<string>();
  for (const entry of Array.isArray(value) ? value : []) {
    const slug = typeof entry === 'string' ? entry.trim().toLowerCase() : '';
    if (slug === '' || slug.length > 100 || hasControl(slug, false)) {
      fields.push({ field: 'affected_providers', message: 'must contain provider slugs' });
      return [];
    }
    out.add(slug);
  }
  return [...out].sort();
}

function confidence(fields: Fields, value: unknown): number {
  if (typeof value !== 'number' || !(value >= 0 && value <= 1)) fields.push({ field: 'confidence', message: 'must be between 0 and 1' });
  return value as number;
}

function startedAt(fields: Fields, value: unknown, now: number): number {
  const ms = typeof value === 'string' ? Date.parse(value) : Number.NaN;
  if (!Number.isFinite(ms)) fields.push({ field: 'started_at', message: 'must be an RFC 3339 timestamp' });
  else if (ms > now + MINUTE) fields.push({ field: 'started_at', message: 'must not be in the future' });
  else if (new Date(ms).getUTCFullYear() < 2000) fields.push({ field: 'started_at', message: 'must not be before the year 2000' });
  return ms;
}

function setStatus(incident: DemoIncident, extra: IncidentExtra, to: IncidentStatus, now: number): void {
  const from = incident.summary.status;
  incident.summary.status = to;
  if (to === 'confirmed' && extra.confirmed_at === null) extra.confirmed_at = iso(now);
  if (to === 'monitoring' && extra.recovering_since === null) extra.recovering_since = iso(now);
  if (closed(to) && !closed(from)) {
    incident.summary.resolved_at = iso(now);
    incident.endMs = now;
  } else if (!closed(to)) {
    incident.summary.resolved_at = null;
    incident.endMs = null;
    if (to !== 'monitoring') extra.recovering_since = null;
  }
}

function addEvent(
  extra: IncidentExtra,
  ctx: Ctx,
  kind: string,
  from: string,
  to: string,
  message: string,
  isPublic: boolean,
): AdminIncidentEvent {
  const event: AdminIncidentEvent = {
    id: nextId(ctx, 'event'),
    at: iso(ctx.now),
    kind,
    from_value: from,
    to_value: to,
    message,
    public: isPublic,
    actor_user_id: OPERATOR.id,
    actor_email: OPERATOR.email,
    details: {},
  };
  extra.events.unshift(event);
  return event;
}

function createIncident(ctx: Ctx): Reply<AdminIncident> {
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const title = line(fields, 'title', body.title, 3, 200);
  const summaryText = block(fields, 'summary', body.summary, 0, MAX_MESSAGE);
  const message = block(fields, 'message', body.message, 0, MAX_MESSAGE);
  const category = enumField(fields, 'category', body.category, CATEGORIES);
  const severity = enumField(fields, 'severity', body.severity, SEVERITIES);
  const impact = body.impact === undefined || body.impact === '' ? 'unknown' : enumField(fields, 'impact', body.impact, IMPACTS);
  const status = enumField(fields, 'status', body.status, OPEN_STATUSES);
  const conf = body.confidence === undefined || body.confidence === null ? 0 : confidence(fields, body.confidence);
  const start = body.started_at === undefined || body.started_at === null ? ctx.now : startedAt(fields, body.started_at, ctx.now);
  const affectedCountries = countries(fields, body.affected_countries);
  const affectedAsns = asns(fields, body.affected_asns);
  const affectedProviders = providers(fields, body.affected_providers);
  if (Array.isArray(body.affected_targets) && body.affected_targets.length > 0) {
    fields.push({ field: 'affected_targets', message: 'the demo does not link targets to manual incidents' });
  }
  if (fields.length > 0) throw validation(fields, 'The incident is not valid.');

  const state = stateOf(ctx.world);
  const id = nextId(ctx, 'incident');
  const year = new Date(ctx.now).getUTCFullYear();
  const created: DemoIncident = {
    summary: {
      id,
      public_id: `NP-${year}-${pad(900_000 + state.manual.length + 1, 6)}`,
      title,
      category,
      status: 'suspected',
      severity,
      impact,
      confidence: conf,
      started_at: iso(start),
      updated_at: iso(ctx.now),
      resolved_at: null,
      affected_countries: affectedCountries,
      affected_asns: affectedAsns,
      affected_providers: affectedProviders,
      nodes_affected: 0,
      nodes_observing: 0,
      asns_affected: 0,
    },
    kind: 'generated',
    seed: rngFor(ctx.world.seed, 'manual-incident', id).int(1, 2 ** 31),
    lat: null,
    lon: null,
    radius_km: null,
    targetSlug: null,
    prefix: null,
    text: { summary: summaryText, observations: [], hypotheses: [], confirmed_cause: null, explanation: [] },
    startMs: start,
    endMs: null,
  };
  const isPublic = body.public === true;
  const extra: IncidentExtra = {
    visibility: isPublic ? 'public' : 'internal',
    origin: 'manual',
    created_by: OPERATOR.id,
    correlation_key: '',
    detected_at: iso(ctx.now),
    confirmed_at: null,
    recovering_since: null,
    affected_targets: [],
    events: [],
  };
  setStatus(created, extra, status, ctx.now);
  state.manual.unshift(created);
  state.extras.set(id, extra);
  addEvent(extra, ctx, 'detected', '', status, message || 'Incident created manually.', isPublic);
  return { data: adminIncident(ctx.world, created) };
}

function analysisList(fields: Fields, name: string, value: unknown): string[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value) || value.length > 50) {
    fields.push({ field: `analysis.${name}`, message: 'accepts at most 50 entries' });
    return [];
  }
  const out: string[] = [];
  for (const entry of value) {
    const text = typeof entry === 'string' ? entry.trim() : '';
    if (text.length === 0 || text.length > 2000 || hasControl(text, true)) {
      fields.push({ field: `analysis.${name}`, message: 'entries must have 1 to 2000 characters' });
      return [];
    }
    out.push(text);
  }
  return out;
}

function patchIncident(ctx: Ctx): Reply<AdminIncident> {
  const found = findAny(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('There is no incident with this id.');
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const message = block(fields, 'message', body.message, 0, MAX_MESSAGE);
  if (fields.length > 0) throw validation(fields);
  const extra = extraOf(ctx.world, found);
  const { summary, text } = found;
  const next = { ...summary };
  const nextText = { ...text };
  let visibility = extra.visibility;
  let start = found.startMs;

  if (body.title !== undefined && body.title !== null) next.title = line(fields, 'title', body.title, 3, 200);
  if (body.summary !== undefined && body.summary !== null) nextText.summary = block(fields, 'summary', body.summary, 0, MAX_MESSAGE);
  if (body.category !== undefined && body.category !== null) next.category = enumField(fields, 'category', body.category, CATEGORIES);
  if (body.severity !== undefined && body.severity !== null) next.severity = enumField(fields, 'severity', body.severity, SEVERITIES);
  if (body.impact !== undefined && body.impact !== null) next.impact = enumField(fields, 'impact', body.impact, IMPACTS);
  if (body.confidence !== undefined && body.confidence !== null) next.confidence = confidence(fields, body.confidence);
  if (typeof body.public === 'boolean') visibility = body.public ? 'public' : 'internal';
  if (body.started_at !== undefined && body.started_at !== null) start = startedAt(fields, body.started_at, ctx.now);
  if (body.affected_countries !== undefined && body.affected_countries !== null) next.affected_countries = countries(fields, body.affected_countries);
  if (body.affected_asns !== undefined && body.affected_asns !== null) next.affected_asns = asns(fields, body.affected_asns);
  if (body.affected_providers !== undefined && body.affected_providers !== null) next.affected_providers = providers(fields, body.affected_providers);
  if (body.analysis !== undefined && body.analysis !== null) {
    const analysis = typeof body.analysis === 'object' ? (body.analysis as Record<string, unknown>) : {};
    nextText.observations = analysisList(fields, 'observations', analysis.observations);
    nextText.hypotheses = analysisList(fields, 'hypotheses', analysis.hypotheses);
    nextText.explanation = analysisList(fields, 'explanation', analysis.explanation);
    const cause = analysis.confirmed_cause;
    if (cause === null || cause === undefined) nextText.confirmed_cause = null;
    else {
      const value = typeof cause === 'string' ? cause.trim() : '';
      if (value.length === 0 || value.length > 2000) {
        fields.push({ field: 'analysis.confirmed_cause', message: 'must have 1 to 2000 characters or be null' });
      }
      nextText.confirmed_cause = value;
    }
  }
  let status: IncidentStatus | null = null;
  if (body.status !== undefined && body.status !== null) status = enumField(fields, 'status', body.status, STATUSES);
  if (fields.length > 0) throw validation(fields, 'The incident was not changed.');

  const oldStatus = summary.status;
  const oldSeverity = summary.severity;
  Object.assign(summary, next, { status: oldStatus });
  Object.assign(text, nextText);
  found.startMs = start;
  summary.started_at = iso(start);
  extra.visibility = visibility;
  if (status !== null && status !== oldStatus) setStatus(found, extra, status, ctx.now);
  summary.updated_at = iso(ctx.now);

  const eventPublic = typeof body.event_public === 'boolean' ? body.event_public : visibility === 'public';
  let rest = message;
  if (summary.status !== oldStatus) {
    addEvent(extra, ctx, statusEventKind(oldStatus, summary.status), oldStatus, summary.status, rest, eventPublic);
    rest = '';
  }
  if (summary.severity !== oldSeverity) addEvent(extra, ctx, 'severity_change', oldSeverity, summary.severity, rest, eventPublic);
  return { data: adminIncident(ctx.world, found) };
}

function addIncidentEvent(ctx: Ctx): Reply<AdminIncidentEvent> {
  const found = findAny(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('There is no incident with this id.');
  const body = bodyObject(ctx);
  const kind = body.kind === undefined || body.kind === '' ? 'note' : body.kind;
  const fields: Fields = [];
  const status = typeof body.status === 'string' ? body.status : '';
  if (kind === 'note') {
    if (status !== '') fields.push({ field: 'status', message: 'is only allowed with kind status_change' });
  } else if (kind === 'status_change') {
    enumField(fields, 'status', status, STATUSES);
  } else {
    fields.push({ field: 'kind', message: 'must be one of: note, status_change' });
  }
  const message = block(fields, 'message', body.message, kind === 'note' ? 1 : 0, MAX_MESSAGE);
  if (fields.length > 0) throw validation(fields, 'The timeline entry is not valid.');
  const extra = extraOf(ctx.world, found);
  found.summary.updated_at = iso(ctx.now);
  if (kind === 'note') {
    return { data: addEvent(extra, ctx, 'note', '', '', message, body.public === true) };
  }
  const old = found.summary.status;
  if (status === old) throw conflict(`The incident already has the status ${old}.`);
  setStatus(found, extra, status as IncidentStatus, ctx.now);
  const isPublic = typeof body.public === 'boolean' ? body.public : extra.visibility === 'public';
  return { data: addEvent(extra, ctx, statusEventKind(old, status), old, status, message, isPublic) };
}

// ---------------------------------------------------------------------------
// Anomalies
// ---------------------------------------------------------------------------

const ANOMALY_KINDS = ['latency_shift', 'loss', 'dns_failure', 'http_failure', 'node_dropout', 'ipv6_divergence', 'success_rate_drop'];
const METRIC: Record<string, string> = {
  latency_shift: 'rtt_p50_ms',
  loss: 'loss_ratio',
  dns_failure: 'success_rate',
  http_failure: 'success_rate',
  node_dropout: 'nodes_reporting',
  ipv6_divergence: 'success_rate_gap',
  success_rate_drop: 'success_rate',
  bgp_origin_change: 'origin_asn',
};
const KIND_OF_INCIDENT: Partial<Record<IncidentKind, string>> = {
  isp_outage: 'node_dropout',
  dns_degradation: 'dns_failure',
  routing_anomaly: 'bgp_origin_change',
};
const SCOPE_OF_INCIDENT: Partial<Record<IncidentKind, string>> = {
  isp_outage: 'asn',
  dns_degradation: 'target',
  routing_anomaly: 'prefix',
};

function anomalyList(world: World): Anomaly[] {
  const state = stateOf(world);
  if (state.anomalies) return state.anomalies;
  const out: Anomaly[] = [];
  const open = world.incidents.filter(isOpen);
  const history = world.incidents.filter((incident) => !isOpen(incident) && incident.summary.status !== 'false_positive');
  const targets = world.targets.filter((target) => target.admin.status === 'approved');
  for (let index = 0; index < 48; index += 1) {
    const rng = rngFor(world.seed, 'admin-anomaly', index);
    const incident = index < 9 ? open[index % open.length] : index < 15 ? history[index - 9] : undefined;
    const network = rng.pick(world.networks);
    const target = rng.pick(targets);
    const kind = (incident ? KIND_OF_INCIDENT[incident.kind] : undefined) ?? rng.pick(ANOMALY_KINDS);
    const scopeType = (incident ? SCOPE_OF_INCIDENT[incident.kind] : undefined) ?? rng.pick(['target', 'asn', 'country', 'provider']);
    const detected = incident
      ? incident.startMs + (index % 3) * 2 * MINUTE + MINUTE
      : world.dayStart - (index * 41 + rng.int(0, 30)) * MINUTE;
    let scopeId = '';
    let scopeLabel: string | null = null;
    switch (scopeType) {
      case 'asn':
        scopeId = String(incident?.summary.affected_asns[0] ?? network.asn);
        break;
      case 'target':
        scopeId = target.admin.id;
        scopeLabel = target.admin.name;
        if (incident?.targetSlug) {
          const own = world.targetBySlug.get(incident.targetSlug);
          if (own) {
            scopeId = own.admin.id;
            scopeLabel = own.admin.name;
          }
        }
        break;
      case 'prefix':
        scopeId = incident?.prefix ?? '203.0.113.0/24';
        break;
      case 'provider':
        scopeId = target.admin.provider?.id ?? network.name.toLowerCase().replace(/[^a-z0-9]+/g, '-');
        break;
      default:
        scopeId = incident?.summary.affected_countries[0] ?? network.country;
    }
    const baseline = kind === 'node_dropout' ? 0 : kind === 'latency_shift' ? round(rng.float(12, 60), 1) : round(rng.float(0.001, 0.02), 4);
    const observed =
      kind === 'node_dropout'
        ? rng.int(6, 40)
        : kind === 'latency_shift'
          ? round(baseline * rng.float(2.2, 6), 1)
          : round(Math.min(1, baseline + rng.float(0.05, 0.4)), 4);
    let status: Anomaly['status'] = 'closed';
    if (incident) status = isOpen(incident) ? 'open' : 'closed';
    else if (index < 24) status = 'open';
    else status = rng.chance(0.35) ? 'dismissed' : 'closed';
    const linked = incident ?? (status !== 'open' && rng.chance(0.2) ? rng.pick(history) : undefined);
    out.push({
      id: rng.uuid(),
      detected_at: iso(detected),
      window_start: iso(detected - 6 * MINUTE),
      window_end: iso(detected - MINUTE),
      kind,
      metric: METRIC[kind] ?? 'success_rate',
      scope_type: scopeType,
      scope_id: scopeId,
      scope_label: scopeLabel,
      dimension: rng.chance(0.4) ? { ip_version: rng.pick([4, 6]) } : {},
      observed,
      baseline,
      deviation: kind === 'node_dropout' ? null : round(rng.float(3.1, 11), 1),
      severity: incident?.summary.severity ?? rng.pick(['informational', 'minor', 'minor', 'moderate']),
      nodes_affected: incident ? Math.max(3, Math.round(incident.summary.nodes_affected / 3)) : rng.int(3, 40),
      nodes_observing: incident ? Math.max(5, incident.summary.nodes_observing) : rng.int(20, 120),
      asns_affected: rng.int(1, 6),
      countries_affected: rng.int(1, 3),
      status,
      closed_at: status === 'open' ? null : iso(detected + rng.int(10, 180) * MINUTE),
      incident_id: linked?.summary.id ?? null,
      incident_public_id: linked?.summary.public_id ?? null,
      fingerprint: rng.hex(16),
      details: { method: 'robust z-score against a 14 day baseline', window_sec: 300 },
    });
  }
  out.sort((a, b) => (a.detected_at < b.detected_at ? 1 : -1));
  state.anomalies = out;
  return out;
}

const ANOMALY_LIST: ListSpec<Anomaly> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    kind: (item, values) => oneOf(item.kind, values),
    severity: (item, values) => oneOf(item.severity, values),
    scope_type: (item, values) => oneOf(item.scope_type, values),
    target: (item, values) => item.scope_type === 'target' && oneOf(item.scope_id, values),
    country: (item, values) => item.scope_type === 'country' && oneOf(item.scope_id, values),
    asn: (item, values) => item.scope_type === 'asn' && oneOf(item.scope_id, values),
    incident: (item, values) => oneOf(item.incident_id, values) || oneOf(item.incident_public_id, values),
    attached: (item, values) => values.some((value) => (value === 'true') === (item.incident_id !== null)),
  },
  sortable: [
    'detected_at',
    'window_start',
    'closed_at',
    'severity',
    'status',
    'kind',
    'scope_type',
    'deviation',
    'nodes_affected',
    'nodes_observing',
    'asns_affected',
  ],
  sort: {
    severity: (item) => SEVERITY_RANK[item.severity as Severity],
    status: (item) => rank(ANOMALY_STATUS_ORDER, item.status),
  },
  defaultSort: '-detected_at',
};

function anomalies(ctx: Ctx): Reply<Anomaly[]> {
  const from = ctx.query.time('from');
  const to = ctx.query.time('to');
  const items = anomalyList(ctx.world).filter((anomaly) => {
    const at = Date.parse(anomaly.detected_at);
    return (from === null || at >= from) && (to === null || at < to);
  });
  return listReply(items, ctx.query, ANOMALY_LIST);
}

// ---------------------------------------------------------------------------
// Correlation
// ---------------------------------------------------------------------------

function newest(values: (string | null)[]): string | null {
  return values.reduce<string | null>((max, value) => (value !== null && (max === null || value > max) ? value : max), null);
}

function correlation(ctx: Ctx): Reply<Correlation> {
  const { world } = ctx;
  const list = anomalyList(world);
  const open = list.filter((anomaly) => anomaly.status === 'open');
  const groups = new Map<string, Correlation['open_anomalies'][number]>();
  for (const anomaly of open) {
    const key = `${anomaly.kind}|${anomaly.scope_type}`;
    const group = groups.get(key) ?? { kind: anomaly.kind, scope_type: anomaly.scope_type, count: 0, unattached: 0, oldest_detected_at: anomaly.detected_at };
    group.count += 1;
    if (anomaly.incident_id === null) group.unattached += 1;
    if (anomaly.detected_at < group.oldest_detected_at) group.oldest_detected_at = anomaly.detected_at;
    groups.set(key, group);
  }
  const byStatus: Record<string, number> = Object.fromEntries(STATUSES.map((status) => [status, 0]));
  const incidents = allIncidents(world);
  for (const entry of incidents) byStatus[entry.summary.status] = (byStatus[entry.summary.status] ?? 0) + 1;
  const automatic = incidents.filter((entry) => extraOf(world, entry).origin === 'automatic');
  const settingsAt = iso(world.dayStart - 12 * DAY);
  return {
    data: {
      open_anomalies: [...groups.values()].sort((a, b) => b.count - a.count),
      open_anomalies_total: open.length,
      unattached_anomalies: open.filter((anomaly) => anomaly.incident_id === null).length,
      incidents_by_status: byStatus,
      open_incidents: incidents.filter(isOpen).length,
      activity: {
        last_anomaly_detected_at: newest(list.map((anomaly) => anomaly.detected_at)),
        last_anomaly_closed_at: newest(list.map((anomaly) => anomaly.closed_at)),
        last_incident_detected_at: newest(automatic.map((entry) => extraOf(world, entry).detected_at)),
        last_automatic_event_at: newest(automatic.map((entry) => entry.summary.updated_at)),
        last_evidence_at: newest(automatic.filter(isOpen).map((entry) => iso(entry.startMs + 44 * MINUTE)).filter((at) => at <= iso(ctx.now))),
      },
      settings: [
        { key: 'intelligence.baselines', value: { window_days: 14, min_samples: 200, refresh_sec: 3600 }, updated_at: settingsAt, updated_by: COLLEAGUES[1]?.id ?? null },
        { key: 'intelligence.detector', value: { z_threshold: 4, min_nodes: 3, min_asns: 2, window_sec: 300 }, updated_at: settingsAt, updated_by: COLLEAGUES[1]?.id ?? null },
        { key: 'intelligence.watermark_sec', value: 120, updated_at: iso(world.dayStart - 40 * DAY), updated_by: null },
      ],
      notes: [
        'The schema has no table of correlation rules. The rules are part of the intelligence engine and cannot be listed here.',
        'The activity timestamps are the newest rows the engine wrote. They do not tell whether the engine is running now.',
      ],
    },
  };
}

// ---------------------------------------------------------------------------
// External status pages
// ---------------------------------------------------------------------------

function externalList(world: World): ExternalStatusEvent[] {
  const outage = world.outage.network;
  const invented = world.networks.filter((network) => !network.real && network.asn !== outage.asn).slice(0, 8);
  const out: ExternalStatusEvent[] = [];
  const slug = (name: string) => name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
  const url = (website: string) => website.replace('www.', 'status.');
  out.push({
    id: rngFor(world.seed, 'external', 'outage').uuid(),
    external_id: `inc_${rngFor(world.seed, 'external', 'outage-ref').hex(10)}`,
    provider_id: rngFor(world.seed, 'provider', outage.asn).uuid(),
    provider: slug(outage.name),
    provider_name: outage.name,
    title: 'Fiber cut on the backbone',
    status: 'investigating',
    impact: 'major',
    url: `${url(outage.website)}/incidents`,
    started_at: iso(world.outage.startMs + 30 * MINUTE),
    resolved_at: null,
    updated_at: iso(world.outage.startMs + 42 * MINUTE),
  });
  const titles = [
    ['Elevated DNS resolution times', 'minor'],
    ['Scheduled maintenance of a peering router', 'maintenance'],
    ['Degraded connectivity in one data center', 'major'],
    ['Packet loss towards a transit provider', 'minor'],
  ] as const;
  invented.forEach((network, index) => {
    for (let n = 0; n < 3; n += 1) {
      const rng = rngFor(world.seed, 'external', network.asn, n);
      const [title, impact] = rng.pick(titles);
      const start = world.dayStart - (index * 5 + n * 9 + rng.int(1, 4)) * DAY - rng.int(0, 20) * HOUR;
      const resolved = start + rng.int(1, 9) * HOUR;
      out.push({
        id: rng.uuid(),
        external_id: `inc_${rng.hex(10)}`,
        provider_id: rngFor(world.seed, 'provider', network.asn).uuid(),
        provider: slug(network.name),
        provider_name: network.name,
        title,
        status: 'resolved',
        impact,
        url: `${url(network.website)}/incidents/${rng.hex(8)}`,
        started_at: iso(start),
        resolved_at: iso(resolved),
        updated_at: iso(resolved),
      });
    }
  });
  return out.sort((a, b) => (a.updated_at < b.updated_at ? 1 : -1));
}

const EXTERNAL_LIST: ListSpec<ExternalStatusEvent> = {
  filters: {
    provider: (item, values) => oneOf(item.provider, values) || oneOf(item.provider_id, values),
    status: (item, values) => oneOf(item.status, values),
    resolved: (item, values) => values.some((value) => (value === 'true') === (item.resolved_at !== null)),
  },
  search: (item) => [item.title, item.provider_name, item.provider],
  sortable: ['updated_at', 'started_at', 'resolved_at', 'provider', 'title', 'status', 'impact'],
  defaultSort: '-updated_at',
};

function externalStatus(ctx: Ctx): Reply<ExternalStatusEvent[]> {
  const from = ctx.query.time('from');
  const to = ctx.query.time('to');
  const items = externalList(ctx.world).filter((entry) => {
    const at = Date.parse(entry.updated_at);
    return (from === null || at >= from) && (to === null || at < to);
  });
  return listReply(items, ctx.query, EXTERNAL_LIST);
}

// ---------------------------------------------------------------------------
// Routing
// ---------------------------------------------------------------------------

const RANGE_MS: Record<string, number> = { '1h': HOUR, '6h': 6 * HOUR, '24h': DAY, '7d': 7 * DAY, '30d': 30 * DAY, '90d': 90 * DAY };
const COLLECTORS = ['rrc00', 'rrc01', 'rrc03', 'rrc12', 'route-views2', 'route-views.linx'];

function routingList(ctx: Ctx): AdminRoutingEvent[] {
  const range = ctx.query.text('range') ?? '7d';
  const span = RANGE_MS[range];
  if (span === undefined) throw validation([{ field: 'range', message: 'must be one of: 1h, 6h, 24h, 7d, 30d, 90d' }]);
  const from = ctx.query.time('from') ?? ctx.now - span;
  const to = ctx.query.time('to') ?? ctx.now;
  const count = Math.min(2000, Math.ceil((ctx.now - from) / (40 * MINUTE)) + 2);
  return routingEvents(ctx.world, ctx.now, count)
    .filter((event) => {
      const at = Date.parse(event.at);
      return at >= from && at < to;
    })
    .map((event) => {
      const rng = rngFor(ctx.world.seed, 'routing-admin', event.at, event.prefix ?? '');
      const upstream = rng.pick(ctx.world.networks.filter((network) => network.real));
      return {
        ...event,
        as_path: event.origin_asn === null ? [] : [upstream.asn, event.origin_asn],
        collectors: COLLECTORS.filter(() => rng.chance(0.6)).slice(0, 4),
        details: event.previous_origin_asn !== null ? { previous_origin: event.previous_origin_asn } : {},
        ip_version: event.prefix?.includes(':') ? 6 : 4,
      };
    });
}

const ROUTING_LIST: ListSpec<AdminRoutingEvent> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    severity: (item, values) => oneOf(item.severity, values),
    rpki: (item, values) => oneOf(item.rpki, values),
    asn: (item, values) => oneOf(item.origin_asn, values) || oneOf(item.previous_origin_asn, values),
    prefix: (item, values) => oneOf(item.prefix, values),
  },
  defaultSort: '-at',
};

function routingEventList(ctx: Ctx): Reply<AdminRoutingEvent[]> {
  return listReply(routingList(ctx), ctx.query, ROUTING_LIST);
}

function watchlist(ctx: Ctx): WatchlistEntry[] {
  const state = stateOf(ctx.world);
  if (state.watchlist) return state.watchlist;
  const { world } = ctx;
  const real = world.networks.filter((network) => network.real);
  const routing = world.incidents.find((entry) => entry.kind === 'routing_anomaly');
  const created = (days: number) => iso(world.dayStart - days * DAY);
  const entries: WatchlistEntry[] = [];
  if (routing?.prefix) {
    entries.push({
      id: rngFor(world.seed, 'watch', 'routing').uuid(),
      prefix: routing.prefix,
      expected_origins: [64500],
      label: 'Prefix of the routing incident',
      origin: 'auto',
      entity_type: 'incident',
      entity_id: routing.summary.id,
      created_at: created(0.02),
      updated_at: created(0.02),
    });
  }
  const prefixes = ['198.51.100.0/24', '192.0.2.0/24', '2001:db8:4000::/36', '203.0.113.128/25', '2001:db8:a000::/40'];
  prefixes.forEach((prefix, index) => {
    const rng = rngFor(world.seed, 'watch', index);
    const network = real[index % Math.max(1, real.length)];
    const auto = index % 2 === 0;
    const target = world.targets[index * 7 % world.targets.length];
    entries.push({
      id: rng.uuid(),
      prefix,
      expected_origins: network ? [network.asn] : [],
      label: auto ? `Anycast prefix of ${target?.admin.name ?? 'a resolver'}` : `Customer prefix of ${network?.name ?? 'a partner'}`,
      origin: auto ? 'auto' : 'manual',
      entity_type: auto ? 'target' : '',
      entity_id: auto ? (target?.admin.id ?? '') : '',
      created_at: created(rng.int(20, 300)),
      updated_at: created(rng.int(1, 19)),
    });
  });
  state.watchlist = entries;
  return entries;
}

const WATCH_LIST: ListSpec<WatchlistEntry> = {
  filters: {
    origin: (item, values) => oneOf(item.origin, values),
    prefix: (item, values) => oneOf(item.prefix, values),
    asn: (item, values) => item.expected_origins.some((asn) => oneOf(asn, values)),
  },
  search: (item) => [item.label, item.prefix],
  sortable: ['prefix', 'label', 'origin', 'created_at', 'updated_at'],
  sort: { prefix: (item) => prefixKey(item.prefix) },
  defaultSort: 'prefix',
};

function findWatch(ctx: Ctx): WatchlistEntry {
  const entry = watchlist(ctx).find((item) => item.id === param(ctx, 'id'));
  if (!entry) throw notFound('There is no watchlist entry with this id.');
  return entry;
}

function ipv4ToInt(text: string): number | null {
  const parts = text.split('.');
  if (parts.length !== 4) return null;
  let value = 0;
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part) || Number(part) > 255) return null;
    value = value * 256 + Number(part);
  }
  return value;
}

const UNROUTABLE_V4: [string, number][] = [
  ['0.0.0.0', 8],
  ['10.0.0.0', 8],
  ['100.64.0.0', 10],
  ['127.0.0.0', 8],
  ['169.254.0.0', 16],
  ['172.16.0.0', 12],
  ['192.168.0.0', 16],
  ['224.0.0.0', 4],
  ['240.0.0.0', 4],
];

/** The checks of parsePrefix in routing.go, for the prefixes a form can produce. */
function checkPrefix(raw: unknown): { prefix: string; message: string } {
  const text = typeof raw === 'string' ? raw.trim().toLowerCase() : '';
  const match = /^([^/]+)\/(\d{1,3})$/.exec(text);
  const generic = 'must be a prefix in CIDR notation, for example 192.0.2.0/24';
  if (!match) return { prefix: '', message: generic };
  const [, address = '', bitsText = ''] = match;
  const bits = Number(bitsText);
  if (address.includes(':')) {
    if (!/^[0-9a-f:]+$/.test(address) || bits > 128) return { prefix: '', message: generic };
    if (bits < 16) return { prefix: '', message: 'must be /16 or longer' };
    if (/^(fe8|fc|fd|ff|::1?$)/.test(address)) return { prefix: '', message: 'must be globally routable address space' };
    return { prefix: `${address}/${bits}`, message: '' };
  }
  const value = ipv4ToInt(address);
  if (value === null || bits > 32) return { prefix: '', message: generic };
  const mask = bits === 0 ? 0 : (0xffffffff << (32 - bits)) >>> 0;
  const network = (value & mask) >>> 0;
  if (network !== value) {
    const dotted = [24, 16, 8, 0].map((shift) => (network >>> shift) & 255).join('.');
    return { prefix: '', message: `has host bits set. The network is ${dotted}/${bits}` };
  }
  if (bits < 8) return { prefix: '', message: 'must be /8 or longer' };
  for (const [base, length] of UNROUTABLE_V4) {
    const start = ipv4ToInt(base) ?? 0;
    const shorter = Math.min(length, bits);
    const m = shorter === 0 ? 0 : (0xffffffff << (32 - shorter)) >>> 0;
    if (((start & m) >>> 0) === ((value & m) >>> 0)) return { prefix: '', message: 'must be globally routable address space' };
  }
  return { prefix: `${address}/${bits}`, message: '' };
}

function publicAsn(value: number): boolean {
  if (!Number.isInteger(value) || value < 1 || value > 4_294_967_294) return false;
  if (value === 23456) return false;
  if (value >= 64496 && value <= 65551) return false;
  return value < 4_200_000_000;
}

function checkOrigins(fields: Fields, value: unknown): number[] {
  const out = new Set<number>();
  for (const entry of Array.isArray(value) ? value : []) {
    if (typeof entry !== 'number' || !publicAsn(entry)) {
      fields.push({ field: 'expected_origins', message: `must contain public AS numbers (${String(entry)} is reserved, private or out of range)` });
      return [];
    }
    out.add(entry);
  }
  if (out.size > MAX_ORIGINS) fields.push({ field: 'expected_origins', message: `accepts at most ${MAX_ORIGINS} AS numbers` });
  return [...out].sort((a, b) => a - b);
}

function createWatch(ctx: Ctx): Reply<WatchlistEntry> {
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const { prefix, message } = checkPrefix(body.prefix);
  if (message) fields.push({ field: 'prefix', message });
  const origins = checkOrigins(fields, body.expected_origins);
  const label = body.label === undefined ? '' : line(fields, 'label', body.label, 0, 200);
  if (fields.length > 0) throw validation(fields, 'The watchlist entry is not valid.');
  const list = watchlist(ctx);
  if (list.some((entry) => entry.prefix === prefix)) throw conflict('This prefix is already on the watchlist.');
  const entry: WatchlistEntry = {
    id: nextId(ctx, 'watch'),
    prefix,
    expected_origins: origins,
    label,
    origin: 'manual',
    entity_type: '',
    entity_id: '',
    created_at: iso(ctx.now),
    updated_at: iso(ctx.now),
  };
  list.push(entry);
  return { data: entry };
}

function patchWatch(ctx: Ctx): Reply<WatchlistEntry> {
  const entry = findWatch(ctx);
  const body = bodyObject(ctx);
  const fields: Fields = [];
  let prefix = entry.prefix;
  if (body.prefix !== undefined && body.prefix !== null) {
    const checked = checkPrefix(body.prefix);
    if (checked.message) fields.push({ field: 'prefix', message: checked.message });
    prefix = checked.prefix;
  }
  const origins = body.expected_origins !== undefined && body.expected_origins !== null ? checkOrigins(fields, body.expected_origins) : entry.expected_origins;
  const label = body.label !== undefined && body.label !== null ? line(fields, 'label', body.label, 0, 200) : entry.label;
  if (fields.length > 0) throw validation(fields, 'The watchlist entry was not changed.');
  if (prefix !== entry.prefix && watchlist(ctx).some((item) => item.prefix === prefix)) {
    throw conflict('This prefix is already on the watchlist.');
  }
  Object.assign(entry, { prefix, expected_origins: origins, label, updated_at: iso(ctx.now) });
  return { data: entry };
}

function deleteWatch(ctx: Ctx): Reply<undefined> {
  const entry = findWatch(ctx);
  const list = watchlist(ctx);
  list.splice(list.indexOf(entry), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export const INTEL_ROUTES: DemoRoute[] = [
  ['GET', `${ADMIN}/incidents`, incidents],
  ['POST', `${ADMIN}/incidents`, createIncident],
  ['GET', `${ADMIN}/incidents/:id`, incident],
  ['PATCH', `${ADMIN}/incidents/:id`, patchIncident],
  ['POST', `${ADMIN}/incidents/:id/events`, addIncidentEvent],
  ['GET', `${ADMIN}/anomalies`, anomalies],
  ['GET', `${ADMIN}/correlation`, correlation],
  ['GET', `${ADMIN}/external-status`, externalStatus],
  ['GET', `${ADMIN}/routing/events`, routingEventList],
  ['GET', `${ADMIN}/routing/watchlist`, (ctx) => listReply(watchlist(ctx), ctx.query, WATCH_LIST)],
  ['POST', `${ADMIN}/routing/watchlist`, createWatch],
  ['GET', `${ADMIN}/routing/watchlist/:id`, (ctx) => ({ data: findWatch(ctx) })],
  ['PATCH', `${ADMIN}/routing/watchlist/:id`, patchWatch],
  ['DELETE', `${ADMIN}/routing/watchlist/:id`, deleteWatch],
];
