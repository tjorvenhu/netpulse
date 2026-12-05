/**
 * Demo handlers of the target registry beyond routes-admin.ts: editing, merging, history,
 * observers, providers, entities, the blocklist and discovery. Shapes follow types-ops.ts, which
 * is generated from the server. The checks follow backend/internal/adminapi/ops, in short.
 */

import type { AdminTarget, MeasurementType, TargetCategory } from '../types';
import type {
  BlocklistEffect,
  BlocklistEntry,
  BlocklistResult,
  DiscoveryRun,
  DiscoverySource,
  DiscoverySyncStarted,
  Entity,
  Provider,
  SourceCredential,
  SourceCredentialChange,
  TargetHistoryEntry,
  TargetNode,
} from '../types-ops';
import { distanceKm } from './geo';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  problem,
  stringField,
  validation,
  type Ctx,
  type Handler,
  type Reply,
} from './http';
import { listReply, oneOf, type ListSpec } from './lists';
import type { DemoTarget, World } from './model';
import { DAY, HOUR, iso, MINUTE, rngFor, round, SECOND } from './rng';
import { APPROVAL_BASES, recordReview, targetReviews } from './routes-admin';
import {
  clearCredential,
  credentialList,
  missingCredential,
  routeViewsCollectors,
  setCredential,
} from './source-credentials';
import { isReporting, nextId, touch } from './world';

// ---------------------------------------------------------------------------
// Constants of the API
// ---------------------------------------------------------------------------

const CATEGORIES: readonly TargetCategory[] = [
  'dns_resolver',
  'dns_root',
  'dns_tld',
  'dns_authoritative',
  'cloud',
  'cdn',
  'ixp',
  'isp',
  'service',
  'anchor',
  'ntp',
  'reference',
  'test',
  'throughput',
];
const SCOPES: readonly AdminTarget['scope'][] = ['global', 'continental', 'regional', 'local'];
const TYPES: readonly MeasurementType[] = [
  'ping',
  'dns',
  'http',
  'tcp',
  'tls',
  'traceroute',
  'ntp',
  'quic',
  'throughput',
];
/** protocol.AllowedPorts: the ports a measurement type may use unless the target is an anchor. */
const ALLOWED_PORTS: Partial<Record<MeasurementType, number[]>> = {
  dns: [53, 853, 443],
  http: [80, 443, 8080, 8443],
  tcp: [53, 80, 443, 853, 8080, 8443],
  tls: [443, 853, 8443],
  traceroute: [33434, 80, 443, 53],
  ntp: [123],
  quic: [443, 853],
};
const PROVIDER_KINDS = [
  'isp',
  'cloud',
  'cdn',
  'dns',
  'hosting',
  'transit',
  'ixp_operator',
  'content',
  'research',
  'other',
];
const STATUS_API_KINDS = [
  '',
  'statuspage_io',
  'incident_io',
  'instatus',
  'betterstack',
  'status_io',
  'google_cloud',
  'aws_health_rss',
  'azure_rss',
  'rss',
  'atom',
  'cachet',
  'cachet_v3',
  'custom',
];
const BLOCK_KINDS = ['cidr', 'hostname', 'domain_suffix', 'asn'];
const BLOCK_ORIGINS = ['admin', 'opt_out', 'abuse_report'];
const MAX_ASN = 4_294_967_295;

const SLUG = /^[a-z0-9][a-z0-9-]{1,62}$/;
const HOST_NAME =
  /^(?=.{1,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$/;
const IPV4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/;

function slugify(text: string): string {
  return text
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);
}

function ipv4(text: string): number | null {
  const match = IPV4.exec(text);
  if (!match) return null;
  const parts = match.slice(1).map(Number);
  if (parts.some((part) => part > 255)) return null;
  return parts.reduce((sum, part) => sum * 256 + part, 0);
}

function isIpv6(text: string): boolean {
  return /^[0-9a-f:]+$/i.test(text) && text.includes(':');
}

/** Field problems collected like the server does: all of them in one answer. */
class Problems {
  readonly list: { field: string; message: string }[] = [];
  add(field: string, message: string): void {
    this.list.push({ field, message });
  }
  text(field: string, value: string, min: number, max: number): void {
    if (value.length < min || value.length > max) {
      this.add(
        field,
        min === 0 ? `must have at most ${max} characters` : `must have ${min} to ${max} characters`,
      );
    }
  }
  check(detail: string): void {
    if (this.list.length > 0) throw validation(this.list, detail);
  }
}

// ---------------------------------------------------------------------------
// State of this file, per world
// ---------------------------------------------------------------------------

interface RegistryState {
  providers: Provider[];
  entities: Entity[];
  blocklist: BlocklistEntry[];
  sources: DiscoverySource[];
  runs: DiscoveryRun[];
  /** Merged target id to the id of the target it went into. */
  merged: Map<string, string>;
}

const states = new WeakMap<World, RegistryState>();

function registry(world: World): RegistryState {
  let state = states.get(world);
  if (!state) {
    state = {
      providers: buildProviders(world),
      entities: buildEntities(world),
      blocklist: buildBlocklist(world),
      sources: [],
      runs: [],
      merged: new Map(),
    };
    buildDiscovery(world, state);
    states.set(world, state);
  }
  return state;
}

// ---------------------------------------------------------------------------
// Providers and entities
// ---------------------------------------------------------------------------

const PROVIDER_KIND_BY_CATEGORY: Record<TargetCategory, string> = {
  dns_resolver: 'dns',
  dns_root: 'dns',
  dns_tld: 'dns',
  dns_authoritative: 'dns',
  cloud: 'cloud',
  cdn: 'cdn',
  ixp: 'ixp_operator',
  isp: 'isp',
  service: 'content',
  anchor: 'other',
  ntp: 'other',
  reference: 'research',
  test: 'other',
  throughput: 'other',
};

function buildProviders(world: World): Provider[] {
  const seen = new Map<string, Provider>();
  for (const target of world.targets) {
    const ref = target.admin.provider;
    if (!ref || seen.has(ref.id)) continue;
    const rng = rngFor(world.seed, 'provider-row', ref.id);
    const created = world.dayStart - rng.int(60, 900) * DAY;
    seen.set(ref.id, {
      id: ref.id,
      slug: slugify(ref.name),
      name: ref.name,
      kind: PROVIDER_KIND_BY_CATEGORY[target.admin.category],
      country: target.admin.anycast ? null : target.admin.country,
      website: '',
      status_page_url: '',
      status_api_url: '',
      status_api_kind: '',
      source: target.admin.source?.id ?? 'manual',
      targets: 0,
      created_at: iso(created),
      updated_at: iso(created + rng.int(1, 50) * DAY),
    });
  }
  return [...seen.values()];
}

function withTargetCount(world: World, provider: Provider): Provider {
  return {
    ...provider,
    targets: world.targets.filter((target) => target.admin.provider?.id === provider.id).length,
  };
}

function buildEntities(world: World): Entity[] {
  return world.targets.flatMap((target): Entity[] => {
    const { admin } = target;
    if (!admin.entity) return [];
    return [
      {
        id: admin.entity.id,
        slug: admin.slug,
        name: admin.entity.name,
        kind: admin.entity.kind,
        active: true,
        asn: admin.asn,
        attributes: {},
        city: admin.city,
        continent: null,
        country: admin.country,
        region_name: '',
        latitude: admin.latitude,
        longitude: admin.longitude,
        external_ids: {},
        license: admin.source?.license ?? '',
        parent_id: null,
        provider: admin.provider,
        source_id: admin.source?.id ?? null,
        source_ref: '',
        tags: [],
        targets: 1,
        website: '',
        created_at: admin.created_at,
        updated_at: admin.updated_at,
      },
    ];
  });
}

const PROVIDER_LIST: ListSpec<Provider> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    country: (item, values) => oneOf(item.country, values),
  },
  search: (item) => [item.name, item.slug],
  sortable: ['slug', 'name', 'kind', 'country', 'source', 'created_at', 'updated_at', 'targets'],
  defaultSort: 'slug',
};

function providers(ctx: Ctx): Reply<Provider[]> {
  const rows = registry(ctx.world).providers.map((provider) =>
    withTargetCount(ctx.world, provider),
  );
  return listReply(rows, ctx.query, PROVIDER_LIST);
}

function findProvider(ctx: Ctx): Provider {
  const id = param(ctx, 'id');
  const found = registry(ctx.world).providers.find(
    (provider) => provider.id === id || provider.slug === id,
  );
  if (!found) throw notFound('There is no provider with this id.');
  return found;
}

function provider(ctx: Ctx): Reply<Provider> {
  return { data: withTargetCount(ctx.world, findProvider(ctx)) };
}

function urlProblem(value: string): string {
  if (value === '') return '';
  try {
    const url = new URL(value);
    return url.protocol === 'https:' || url.protocol === 'http:'
      ? ''
      : 'must be an http or https URL';
  } catch {
    return 'must be an http or https URL';
  }
}

function countryOf(value: unknown, problems: Problems): string | null {
  if (value === null || value === undefined) return null;
  const code = String(value).trim().toUpperCase();
  if (code === '') return null;
  if (!/^[A-Z]{2}$/.test(code)) problems.add('country', 'must be an ISO 3166-1 alpha-2 code');
  return code;
}

function applyProvider(
  ctx: Ctx,
  body: Record<string, unknown>,
  current: Provider | null,
): Provider {
  const problems = new Problems();
  const has = (field: string) => field in body;
  const text = (field: keyof Provider, fallback: string) =>
    has(field) ? stringField(body, field) : fallback;
  const name = text('name', current?.name ?? '');
  problems.text('name', name, 1, 120);
  let slug = text('slug', current?.slug ?? '').toLowerCase();
  if (slug === '') slug = slugify(name);
  if (!SLUG.test(slug))
    problems.add(
      'slug',
      'must have 2 to 63 lower-case letters, digits or hyphens and start with a letter or digit',
    );
  const kind = text('kind', current?.kind ?? 'other');
  if (!PROVIDER_KINDS.includes(kind))
    problems.add('kind', `must be one of: ${PROVIDER_KINDS.join(', ')}`);
  const statusApiKind = text('status_api_kind', current?.status_api_kind ?? '');
  if (!STATUS_API_KINDS.includes(statusApiKind)) {
    problems.add(
      'status_api_kind',
      `must be empty or one of: ${STATUS_API_KINDS.slice(1).join(', ')}`,
    );
  }
  const urls = {
    website: text('website', current?.website ?? ''),
    status_page_url: text('status_page_url', current?.status_page_url ?? ''),
    status_api_url: text('status_api_url', current?.status_api_url ?? ''),
  };
  for (const [field, value] of Object.entries(urls)) {
    const message = urlProblem(value);
    if (message) problems.add(field, message);
  }
  if ((urls.status_api_url === '') !== (statusApiKind === '')) {
    problems.add('status_api_kind', 'status_api_url and status_api_kind are set together');
  }
  const country = has('country') ? countryOf(body.country, problems) : (current?.country ?? null);
  problems.check('The provider is not valid.');
  const taken = registry(ctx.world).providers.some(
    (other) => other.slug === slug && other.id !== current?.id,
  );
  if (taken) throw conflict(`A provider with the slug ${slug} exists.`);
  const now = iso(ctx.now);
  return {
    id: current?.id ?? rngFor(ctx.world.seed, 'provider-new', nextId(ctx.world, 'prv')).uuid(),
    slug,
    name,
    kind,
    country,
    ...urls,
    status_api_kind: statusApiKind,
    source: current?.source ?? 'manual',
    targets: 0,
    created_at: current?.created_at ?? now,
    updated_at: now,
  };
}

function createProvider(ctx: Ctx): Reply<Provider> {
  const created = applyProvider(ctx, bodyObject(ctx), null);
  registry(ctx.world).providers.push(created);
  return { data: created };
}

function updateProvider(ctx: Ctx): Reply<Provider> {
  const current = findProvider(ctx);
  const next = applyProvider(ctx, bodyObject(ctx), current);
  Object.assign(current, next);
  for (const target of ctx.world.targets) {
    if (target.admin.provider?.id === current.id) {
      target.admin.provider = { id: current.id, name: current.name };
      target.operator = current.name;
    }
  }
  return { data: withTargetCount(ctx.world, current) };
}

function deleteProvider(ctx: Ctx): Reply<undefined> {
  const current = findProvider(ctx);
  if (withTargetCount(ctx.world, current).targets > 0) {
    throw conflict('The provider still has targets. Move them to another provider first.');
  }
  const list = registry(ctx.world).providers;
  list.splice(list.indexOf(current), 1);
  return { data: undefined };
}

const ENTITY_LIST: ListSpec<Entity> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    country: (item, values) => oneOf(item.country, values),
    provider: (item, values) => oneOf(item.provider?.id, values),
    source: (item, values) => oneOf(item.source_id, values),
    active: (item, values) => values.includes(String(item.active)),
  },
  search: (item) => [item.name, item.slug],
  sort: {
    provider: (item) => item.provider?.name,
    source: (item) => item.source_id,
  },
  sortable: [
    'name',
    'slug',
    'kind',
    'country',
    'asn',
    'provider',
    'source',
    'active',
    'created_at',
    'updated_at',
    'targets',
  ],
  defaultSort: 'name',
};

function entities(ctx: Ctx): Reply<Entity[]> {
  return listReply(registry(ctx.world).entities, ctx.query, ENTITY_LIST);
}

// ---------------------------------------------------------------------------
// Blocklist
// ---------------------------------------------------------------------------

function buildBlocklist(world: World): BlocklistEntry[] {
  const optedOut = world.targets.find((target) => target.admin.status === 'opted_out');
  const rows: [
    kind: string,
    value: string,
    origin: string,
    reason: string,
    requestedBy: string,
    daysAgo: number,
    expiresInDays: number | null,
  ][] = [
    [
      'cidr',
      '198.51.100.0/24',
      'opt_out',
      'The holder of the prefix asked not to be measured.',
      'Network operator, by mail',
      41,
      null,
    ],
    [
      'cidr',
      '2001:db8:dead::/48',
      'opt_out',
      'The holder of the prefix asked not to be measured.',
      'Network operator, by mail',
      41,
      null,
    ],
    [
      'domain_suffix',
      'internal.example',
      'admin',
      'Private name space, not reachable from the Internet.',
      '',
      210,
      null,
    ],
    [
      'cidr',
      '203.0.113.64/26',
      'abuse_report',
      'Abuse report: the operator counts probes as an attack.',
      'Abuse desk of the operator',
      17,
      null,
    ],
    ['cidr', '192.0.2.128/25', 'admin', 'Reserved for a test with a partner network.', '', 6, 24],
    ['asn', '64512', 'system', 'Private AS numbers are never measured.', '', 400, null],
    ['hostname', 'old-test.example', 'admin', 'Test host of a finished campaign.', '', 30, -2],
  ];
  if (optedOut) {
    rows.splice(1, 0, [
      'hostname',
      optedOut.admin.host,
      'opt_out',
      'Opt-out by the operator of the looking glass.',
      'Operator, by the opt-out form',
      12,
      null,
    ]);
  }
  return rows.map(([kind, value, origin, reason, requestedBy, daysAgo, expiresInDays], index) => ({
    id: rngFor(world.seed, 'blocklist-entry', index).uuid(),
    kind,
    value,
    origin,
    reason,
    requested_by: requestedBy,
    created_by: origin === 'system' ? null : rngFor(world.seed, 'operator').uuid(),
    created_at: iso(world.dayStart - daysAgo * DAY - (index + 3) * HOUR),
    expires_at: expiresInDays === null ? null : iso(world.dayStart + expiresInDays * DAY),
    in_force: true,
  }));
}

function inForce(entry: BlocklistEntry, now: number): BlocklistEntry {
  return { ...entry, in_force: entry.expires_at === null || Date.parse(entry.expires_at) > now };
}

function cidrMatch(cidr: string, host: string): boolean {
  const [base = '', bitsText = ''] = cidr.split('/');
  const start = ipv4(base);
  const address = ipv4(host);
  if (start === null || address === null) return false;
  const bits = Number(bitsText);
  const size = 2 ** (32 - bits);
  return address >= start - (start % size) && address < start - (start % size) + size;
}

function matches(
  entry: Pick<BlocklistEntry, 'kind' | 'value'>,
  host: string,
  asn: number | null,
): boolean {
  switch (entry.kind) {
    case 'cidr':
      return cidrMatch(entry.value, host);
    case 'hostname':
      return host === entry.value;
    case 'domain_suffix':
      return host === entry.value || host.endsWith(`.${entry.value}`);
    case 'asn':
      return asn !== null && String(asn) === entry.value;
    default:
      return false;
  }
}

/**
 * A blocklist entry and the ids of the targets it covers, whatever their status. For the erasure
 * of stored measurements (data-rights.ts). undefined: no entry with this id.
 */
export function blocklistCoverage(
  world: World,
  id: string,
): { entry: BlocklistEntry; targetIds: string[] } | undefined {
  const entry = registry(world).blocklist.find((candidate) => candidate.id === id);
  if (!entry) return undefined;
  const targetIds = world.targets
    .filter((target) => matches(entry, target.admin.host, target.admin.asn))
    .map((target) => target.admin.id);
  return { entry, targetIds };
}

function blockedBy(
  world: World,
  now: number,
  host: string,
  asn: number | null,
): BlocklistEntry | undefined {
  return registry(world)
    .blocklist.map((entry) => inForce(entry, now))
    .find((entry) => entry.in_force && matches(entry, host, asn));
}

/** The value as the server stores it, or a message why it is not one. */
function normalizeBlockValue(kind: string, raw: string): [value: string, message: string] {
  const value = raw.trim().toLowerCase();
  switch (kind) {
    case 'cidr': {
      const [base = '', bits] = value.split('/');
      const v4 = ipv4(base) !== null;
      const max = v4 ? 32 : 128;
      const prefix = bits === undefined ? max : Number(bits);
      if ((!v4 && !isIpv6(base)) || !Number.isInteger(prefix) || prefix < 0 || prefix > max) {
        return [value, 'must be an IPv4 or IPv6 prefix such as 192.0.2.0/24'];
      }
      return [`${base}/${prefix}`, ''];
    }
    case 'hostname':
      return HOST_NAME.test(value)
        ? [value, '']
        : [value, 'must be a host name such as status.example.org'];
    case 'domain_suffix': {
      const suffix = value.replace(/^\*?\./, '');
      return HOST_NAME.test(suffix)
        ? [suffix, '']
        : [suffix, 'must be a domain such as example.org'];
    }
    case 'asn': {
      const digits = value.replace(/^as/, '');
      const asn = Number(digits);
      return /^\d+$/.test(digits) && asn >= 1 && asn <= MAX_ASN
        ? [String(asn), '']
        : [value, 'must be an AS number such as 64500'];
    }
    default:
      return [value, ''];
  }
}

function nodesWithPlans(world: World): number {
  return world.nodes.filter((node) => node.status !== 'revoked' && node.status !== 'retired')
    .length;
}

/** Switches off the targets an entry matches, as the server does when the entry comes into force. */
function enforce(ctx: Ctx, entry: BlocklistEntry): BlocklistEffect {
  const status: AdminTarget['status'] = entry.origin === 'opt_out' ? 'opted_out' : 'disabled';
  let disabled = 0;
  let assignments = 0;
  for (const target of ctx.world.targets) {
    const { admin } = target;
    if (!matches(entry, admin.host, admin.asn)) continue;
    if (admin.status !== 'approved' && admin.status !== 'pending_review') continue;
    disabled += 1;
    assignments += admin.live.nodes_assigned;
    recordReview(
      ctx.world,
      admin.id,
      ctx.now,
      status,
      `Blocklist entry ${entry.kind} ${entry.value}`,
      {
        status: { from: admin.status, to: status },
        blocklist_id: entry.id,
      },
    );
    admin.status = status;
    admin.updated_at = iso(ctx.now);
    silence(target);
  }
  if (disabled > 0) touch(ctx.world);
  return {
    targets_disabled: disabled,
    assignments_deactivated: assignments,
    jobs_cancelled: 0,
    nodes_bumped: nodesWithPlans(ctx.world),
  };
}

/** A target that nodes no longer measure: no assignments and no live values. */
function silence(target: DemoTarget): void {
  target.state = 'unknown';
  target.nodes = 0;
  target.asns = 0;
  target.latency = null;
  target.p95 = null;
  target.success = null;
  target.successChange = null;
  target.loss = null;
  target.admin.live = {
    nodes_assigned: 0,
    requests_per_min: 0,
    success_rate_1h: null,
    median_latency_ms: null,
  };
}

const BLOCK_LIST: ListSpec<BlocklistEntry> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    origin: (item, values) => oneOf(item.origin, values),
    in_force: (item, values) => values.includes(String(item.in_force)),
  },
  search: (item) => [item.value, item.reason, item.requested_by],
  sortable: ['created_at', 'expires_at', 'kind', 'value', 'origin'],
  defaultSort: '-created_at',
};

function blocklist(ctx: Ctx): Reply<BlocklistEntry[]> {
  return listReply(
    registry(ctx.world).blocklist.map((entry) => inForce(entry, ctx.now)),
    ctx.query,
    BLOCK_LIST,
  );
}

function expiresAt(body: Record<string, unknown>, now: number, problems: Problems): string | null {
  const value = body.expires_at;
  if (value === null || value === undefined || value === '') return null;
  const at = typeof value === 'string' ? Date.parse(value) : Number.NaN;
  if (!Number.isFinite(at)) {
    problems.add('expires_at', 'must be an RFC 3339 timestamp');
    return null;
  }
  if (at <= now) problems.add('expires_at', 'must be in the future');
  return iso(at);
}

function createBlock(ctx: Ctx): Reply<BlocklistResult> {
  const body = bodyObject(ctx);
  const problems = new Problems();
  const kind = stringField(body, 'kind');
  if (!BLOCK_KINDS.includes(kind))
    problems.add('kind', `must be one of: ${BLOCK_KINDS.join(', ')}`);
  const [value, message] = normalizeBlockValue(kind, stringField(body, 'value'));
  if (message && BLOCK_KINDS.includes(kind)) problems.add('value', message);
  const origin = stringField(body, 'origin') || 'admin';
  if (!BLOCK_ORIGINS.includes(origin))
    problems.add('origin', `must be one of: ${BLOCK_ORIGINS.join(', ')}`);
  const reason = stringField(body, 'reason');
  problems.text('reason', reason, 3, 500);
  const requestedBy = stringField(body, 'requested_by');
  problems.text('requested_by', requestedBy, 0, 200);
  const expires = expiresAt(body, ctx.now, problems);
  problems.check('The blocklist entry is not valid.');
  const state = registry(ctx.world);
  if (state.blocklist.some((entry) => entry.kind === kind && entry.value === value)) {
    throw conflict(`The blocklist already holds ${kind} ${value}.`);
  }
  const entry: BlocklistEntry = {
    id: rngFor(ctx.world.seed, 'blocklist-new', nextId(ctx.world, 'blk')).uuid(),
    kind,
    value,
    origin,
    reason,
    requested_by: requestedBy,
    created_by: rngFor(ctx.world.seed, 'operator').uuid(),
    created_at: iso(ctx.now),
    expires_at: expires,
    in_force: true,
  };
  state.blocklist.unshift(entry);
  return { data: { ...entry, effect: enforce(ctx, entry) } };
}

function findBlock(ctx: Ctx): BlocklistEntry {
  const id = param(ctx, 'id');
  const found = registry(ctx.world).blocklist.find((entry) => entry.id === id);
  if (!found) throw notFound('There is no blocklist entry with this id.');
  return found;
}

function updateBlock(ctx: Ctx): Reply<BlocklistEntry> {
  const entry = findBlock(ctx);
  const body = bodyObject(ctx);
  const problems = new Problems();
  for (const field of ['kind', 'value', 'origin']) {
    if (field in body && stringField(body, field) !== entry[field as 'kind' | 'value' | 'origin'])
      problems.add(field, 'cannot change');
  }
  const reason = 'reason' in body ? stringField(body, 'reason') : entry.reason;
  problems.text('reason', reason, 3, 500);
  const requestedBy =
    'requested_by' in body ? stringField(body, 'requested_by') : entry.requested_by;
  problems.text('requested_by', requestedBy, 0, 200);
  const expires = 'expires_at' in body ? expiresAt(body, ctx.now, problems) : entry.expires_at;
  problems.check('The blocklist entry is not valid.');
  entry.reason = reason;
  entry.requested_by = requestedBy;
  entry.expires_at = expires;
  return { data: inForce(entry, ctx.now) };
}

function deleteBlock(ctx: Ctx): Reply<undefined> {
  const entry = findBlock(ctx);
  const list = registry(ctx.world).blocklist;
  list.splice(list.indexOf(entry), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Targets: create, edit, delete, merge, history, observers
// ---------------------------------------------------------------------------

function findTarget(ctx: Ctx, id = param(ctx, 'id')): DemoTarget {
  const found = ctx.world.targetById.get(id) ?? ctx.world.targetBySlug.get(id);
  if (!found) throw notFound('There is no target with this id.');
  return found;
}

/** The writable fields of a target, as TargetInput names them. */
interface TargetFields {
  slug: string;
  name: string;
  category: string;
  host: string;
  ip_version: number;
  provider_id: string | null;
  entity_id: string | null;
  asn: number | null;
  country: string | null;
  city: string;
  latitude: number | null;
  longitude: number | null;
  scope: string;
  anycast: boolean;
  is_anchor: boolean;
  protocols: string[];
  ports: number[];
  measurement_config: Record<string, unknown>;
  priority: number;
  max_requests_per_min: number;
  max_nodes: number;
  min_nodes: number;
  approval_basis: string;
  approval_note: string;
  source_url: string;
  enabled: boolean;
  tags: string[];
}

const NEW_TARGET: TargetFields = {
  slug: '',
  name: '',
  category: '',
  host: '',
  ip_version: 0,
  provider_id: null,
  entity_id: null,
  asn: null,
  country: null,
  city: '',
  latitude: null,
  longitude: null,
  scope: 'regional',
  anycast: false,
  is_anchor: false,
  protocols: [],
  ports: [],
  measurement_config: {},
  priority: 50,
  max_requests_per_min: 60,
  max_nodes: 50,
  min_nodes: 3,
  approval_basis: '',
  approval_note: '',
  source_url: '',
  enabled: true,
  tags: [],
};

function fieldsOf(admin: AdminTarget): TargetFields {
  return {
    slug: admin.slug,
    name: admin.name,
    category: admin.category,
    host: admin.host,
    ip_version: admin.ip_version,
    provider_id: admin.provider?.id ?? null,
    entity_id: admin.entity?.id ?? null,
    asn: admin.asn,
    country: admin.country,
    city: admin.city,
    latitude: admin.latitude,
    longitude: admin.longitude,
    scope: admin.scope,
    anycast: admin.anycast,
    is_anchor: admin.is_anchor,
    protocols: [...admin.protocols],
    ports: [...admin.ports],
    measurement_config: admin.measurement_config,
    priority: admin.priority,
    max_requests_per_min: admin.max_requests_per_min,
    max_nodes: admin.max_nodes,
    min_nodes: admin.min_nodes,
    approval_basis: admin.approval_basis,
    approval_note: admin.approval_note,
    source_url: admin.source_url,
    enabled: admin.enabled,
    tags: [...admin.tags],
  };
}

/** Copies the fields the body names over `into`, with the JSON types of TargetInput. */
function applyBody(into: TargetFields, body: Record<string, unknown>, problems: Problems): void {
  const record = into as unknown as Record<string, unknown>;
  for (const [field, value] of Object.entries(body)) {
    if (!(field in into)) continue;
    const current = record[field];
    if (field === 'provider_id' || field === 'entity_id' || field === 'country') {
      if (value === null || typeof value === 'string')
        record[field] = value === null || value.trim() === '' ? null : value.trim();
      else problems.add(field, 'must be a string or null');
    } else if (field === 'asn' || field === 'latitude' || field === 'longitude') {
      if (value === null || typeof value === 'number') record[field] = value;
      else problems.add(field, 'must be a number or null');
    } else if (field === 'protocols' || field === 'tags') {
      if (Array.isArray(value) && value.every((entry) => typeof entry === 'string'))
        record[field] = value.map((entry) => entry.trim());
      else problems.add(field, 'must be a list of strings');
    } else if (field === 'ports') {
      if (Array.isArray(value) && value.every((entry) => Number.isInteger(entry)))
        record[field] = value;
      else problems.add(field, 'must be a list of port numbers');
    } else if (field === 'measurement_config') {
      if (typeof value === 'object' && value !== null && !Array.isArray(value))
        record[field] = value;
      else problems.add(field, 'must be an object');
    } else if (typeof current === 'boolean') {
      if (typeof value === 'boolean') record[field] = value;
      else problems.add(field, 'must be true or false');
    } else if (typeof current === 'number') {
      if (typeof value === 'number' && Number.isInteger(value)) record[field] = value;
      else problems.add(field, 'must be a whole number');
    } else if (typeof value === 'string') {
      record[field] = value.trim();
    } else {
      problems.add(field, 'must be a string');
    }
  }
}

function intRange(
  problems: Problems,
  field: string,
  value: number,
  min: number,
  max: number,
): void {
  if (value < min || value > max) problems.add(field, `must be between ${min} and ${max}`);
}

function checkTarget(
  ctx: Ctx,
  input: TargetFields,
  problems: Problems,
  checkBlocklist: boolean,
): void {
  problems.text('name', input.name, 1, 120);
  input.slug = input.slug.toLowerCase();
  if (input.slug === '') input.slug = slugify(input.name);
  if (!SLUG.test(input.slug))
    problems.add(
      'slug',
      'must have 2 to 63 lower-case letters, digits or hyphens and start with a letter or digit',
    );
  if (!CATEGORIES.includes(input.category as TargetCategory))
    problems.add('category', `must be one of: ${CATEGORIES.join(', ')}`);
  if (!SCOPES.includes(input.scope as AdminTarget['scope']))
    problems.add('scope', `must be one of: ${SCOPES.join(', ')}`);
  if (input.approval_basis !== '' && !APPROVAL_BASES.includes(input.approval_basis)) {
    problems.add('approval_basis', `must be empty or one of: ${APPROVAL_BASES.join(', ')}`);
  }
  if (input.is_anchor && input.approval_basis !== 'own_infrastructure') {
    problems.add(
      'is_anchor',
      'needs the approval basis own_infrastructure: only endpoints the platform operates are anchors',
    );
  }
  input.host = input.host.toLowerCase().replace(/\.$/, '');
  const v4 = ipv4(input.host) !== null;
  const v6 = !v4 && isIpv6(input.host);
  if (!v4 && !v6 && !HOST_NAME.test(input.host)) {
    problems.add('host', 'must be a host name or an IP address, without scheme, port or path');
  }
  if (![0, 4, 6].includes(input.ip_version)) problems.add('ip_version', 'must be 0, 4 or 6');
  else if ((v4 && input.ip_version === 6) || (v6 && input.ip_version === 4))
    problems.add('ip_version', 'does not match the address family of the host');
  input.protocols = [...new Set(input.protocols)];
  if (input.protocols.some((name) => !TYPES.includes(name as MeasurementType))) {
    problems.add('protocols', `must contain measurement types: ${TYPES.join(', ')}`);
  } else if (input.protocols.length === 0) {
    problems.add('protocols', 'needs at least one measurement type');
  } else if (input.protocols.includes('throughput') && input.category !== 'throughput') {
    problems.add(
      'protocols',
      'throughput is only measured against targets of the category throughput',
    );
  }
  if (input.category === 'throughput') {
    if (!input.is_anchor) problems.add('is_anchor', 'a throughput endpoint is an anchor');
    if (v4 || v6)
      problems.add('host', 'a throughput endpoint is named by host name, not by address');
    if (!input.protocols.includes('throughput'))
      problems.add('protocols', 'a throughput endpoint lists the protocol throughput');
    if (!input.ports.includes(443)) problems.add('ports', 'a throughput endpoint offers port 443');
  }
  const seen = new Set<number>();
  for (const port of input.ports) {
    if (port < 1 || port > 65535) problems.add('ports', `port ${port} is not a port number`);
    else if (seen.has(port)) problems.add('ports', `port ${port} is listed twice`);
    seen.add(port);
  }
  if (!input.is_anchor) {
    const used = new Set<number>();
    for (const name of input.protocols) {
      const allowed = ALLOWED_PORTS[name as MeasurementType];
      if (!allowed) continue;
      const offered = allowed.filter((port) => seen.has(port));
      offered.forEach((port) => used.add(port));
      if (offered.length === 0)
        problems.add('ports', `${name} needs one of the ports ${allowed.join(', ')}`);
    }
    for (const port of seen) {
      if (!used.has(port))
        problems.add(
          'ports',
          `port ${port} is not on the list of allowed ports of the target's protocols`,
        );
    }
  }
  intRange(problems, 'priority', input.priority, 0, 100);
  intRange(problems, 'max_requests_per_min', input.max_requests_per_min, 1, 6000);
  intRange(problems, 'max_nodes', input.max_nodes, 1, 1000);
  if (input.min_nodes < 0 || input.min_nodes > input.max_nodes)
    problems.add('min_nodes', 'must be between 0 and max_nodes');
  problems.text('approval_note', input.approval_note, 0, 500);
  problems.text('city', input.city, 0, 100);
  const sourceProblem = urlProblem(input.source_url);
  if (sourceProblem) problems.add('source_url', sourceProblem);
  if (input.country !== null) input.country = countryOf(input.country, problems);
  if ((input.latitude === null) !== (input.longitude === null))
    problems.add('latitude', 'latitude and longitude are set together');
  else if (
    input.latitude !== null &&
    input.longitude !== null &&
    (Math.abs(input.latitude) > 90 || Math.abs(input.longitude) > 180)
  ) {
    problems.add('latitude', 'must be a position: latitude -90 to 90, longitude -180 to 180');
  }
  if (input.asn !== null && (!Number.isInteger(input.asn) || input.asn < 1 || input.asn > MAX_ASN))
    problems.add('asn', 'must be an AS number');
  if (
    input.provider_id !== null &&
    !registry(ctx.world).providers.some((entry) => entry.id === input.provider_id)
  ) {
    problems.add('provider_id', 'does not exist');
  }
  if (
    input.entity_id !== null &&
    !registry(ctx.world).entities.some((entry) => entry.id === input.entity_id)
  ) {
    problems.add('entity_id', 'does not exist');
  }
  if (checkBlocklist && problems.list.length === 0) {
    const entry = blockedBy(ctx.world, ctx.now, input.host, input.asn);
    if (entry)
      problems.add(
        'host',
        `is on the blocklist (${entry.kind} ${entry.value}) and cannot be a target`,
      );
  }
  problems.check('The target is not valid.');
}

/** Writes checked fields into the AdminTarget. */
function writeFields(world: World, admin: AdminTarget, input: TargetFields): void {
  const state = registry(world);
  const provider =
    input.provider_id === null
      ? null
      : state.providers.find((entry) => entry.id === input.provider_id);
  const entity =
    input.entity_id === null ? null : state.entities.find((entry) => entry.id === input.entity_id);
  admin.slug = input.slug;
  admin.name = input.name;
  admin.category = input.category as TargetCategory;
  admin.host = input.host;
  admin.ip_version = input.ip_version as AdminTarget['ip_version'];
  admin.provider = provider ? { id: provider.id, name: provider.name } : null;
  admin.entity = entity ? { id: entity.id, name: entity.name, kind: entity.kind } : null;
  admin.asn = input.asn;
  admin.country = input.country;
  admin.city = input.city;
  admin.latitude = input.latitude;
  admin.longitude = input.longitude;
  admin.scope = input.scope as AdminTarget['scope'];
  admin.anycast = input.anycast;
  admin.is_anchor = input.is_anchor;
  admin.protocols = input.protocols as MeasurementType[];
  admin.ports = [...input.ports].sort((a, b) => a - b);
  admin.measurement_config = input.measurement_config as AdminTarget['measurement_config'];
  admin.priority = input.priority;
  admin.max_requests_per_min = input.max_requests_per_min;
  admin.max_nodes = input.max_nodes;
  admin.min_nodes = input.min_nodes;
  admin.approval_basis = input.approval_basis;
  admin.approval_note = input.approval_note;
  admin.source_url = input.source_url;
  admin.enabled = input.enabled;
  admin.tags = [...new Set(input.tags.filter((tag) => tag !== ''))];
}

function createTarget(ctx: Ctx): Reply<AdminTarget> {
  const problems = new Problems();
  const input: TargetFields = { ...NEW_TARGET, protocols: [], ports: [], tags: [] };
  applyBody(input, bodyObject(ctx), problems);
  problems.check('The target is not valid.');
  checkTarget(ctx, input, problems, true);
  if (ctx.world.targetBySlug.has(input.slug))
    throw conflict(`A target with the slug ${input.slug} exists.`);
  const now = iso(ctx.now);
  const admin: AdminTarget = {
    id: rngFor(ctx.world.seed, 'target-new', nextId(ctx.world, 'tgt')).uuid(),
    slug: input.slug,
    name: input.name,
    category: 'test',
    host: input.host,
    ip_version: 0,
    provider: null,
    entity: null,
    asn: null,
    country: null,
    city: '',
    latitude: null,
    longitude: null,
    scope: 'regional',
    anycast: false,
    is_anchor: false,
    protocols: [],
    ports: [],
    measurement_config: {},
    priority: 50,
    max_requests_per_min: 60,
    max_nodes: 50,
    min_nodes: 3,
    status: 'pending_review',
    approval_basis: '',
    approval_note: '',
    source: null,
    source_url: '',
    enabled: true,
    last_validated_at: null,
    validation_status: 'unknown',
    validation_detail: '',
    tags: [],
    created_at: now,
    updated_at: now,
    live: {
      nodes_assigned: 0,
      requests_per_min: 0,
      success_rate_1h: null,
      median_latency_ms: null,
    },
  };
  writeFields(ctx.world, admin, input);
  const target: DemoTarget = {
    admin,
    description: '',
    operator: admin.provider?.name ?? null,
    state: 'unknown',
    nodes: 0,
    asns: 0,
    latency: null,
    p95: null,
    success: null,
    successChange: null,
    loss: null,
    measurements: 0,
  };
  ctx.world.targets.push(target);
  ctx.world.targetById.set(admin.id, target);
  ctx.world.targetBySlug.set(admin.slug, target);
  recordReview(ctx.world, admin.id, ctx.now, 'submitted', '', {});
  touch(ctx.world);
  return { data: admin };
}

function updateTarget(ctx: Ctx): Reply<AdminTarget> {
  const target = findTarget(ctx);
  const { admin } = target;
  const problems = new Problems();
  const before = fieldsOf(admin);
  const input = fieldsOf(admin);
  applyBody(input, bodyObject(ctx), problems);
  problems.check('The target is not valid.');
  const moved = input.host !== before.host || input.asn !== before.asn;
  checkTarget(ctx, input, problems, moved);
  const other = ctx.world.targetBySlug.get(input.slug);
  if (other && other !== target) throw conflict(`A target with the slug ${input.slug} exists.`);
  const diff: Record<string, unknown> = {};
  for (const key of Object.keys(input) as (keyof TargetFields)[]) {
    if (JSON.stringify(input[key]) !== JSON.stringify(before[key]))
      diff[key] = { from: before[key], to: input[key] };
  }
  if (Object.keys(diff).length === 0) return { data: admin };
  // The approval was given for the old host.
  if (input.host !== before.host && admin.status === 'approved') {
    diff.status = { from: admin.status, to: 'pending_review' };
    admin.status = 'pending_review';
    silence(target);
  }
  ctx.world.targetBySlug.delete(admin.slug);
  writeFields(ctx.world, admin, input);
  ctx.world.targetBySlug.set(admin.slug, target);
  target.operator = admin.provider?.name ?? null;
  admin.updated_at = iso(ctx.now);
  recordReview(ctx.world, admin.id, ctx.now, 'edited', '', diff);
  touch(ctx.world);
  return { data: admin };
}

function deleteTarget(ctx: Ctx): Reply<undefined> {
  const target = findTarget(ctx);
  const { world } = ctx;
  world.targets.splice(world.targets.indexOf(target), 1);
  world.targetById.delete(target.admin.id);
  world.targetBySlug.delete(target.admin.slug);
  touch(world);
  return { data: undefined };
}

function mergeTargets(ctx: Ctx): Reply<AdminTarget> {
  const body = bodyObject(ctx);
  const sourceId = stringField(body, 'source_id');
  const targetId = stringField(body, 'target_id');
  const problems = new Problems();
  if (sourceId === '') problems.add('source_id', 'must be the ID of a target');
  if (targetId === '') problems.add('target_id', 'must be the ID of a target');
  if (sourceId !== '' && sourceId === targetId)
    problems.add('target_id', 'must differ from source_id');
  problems.check('The merge is not valid.');
  const source = ctx.world.targetById.get(sourceId);
  if (!source)
    throw validation(
      [{ field: 'source_id', message: 'does not exist' }],
      'The source target does not exist.',
    );
  const survivor = ctx.world.targetById.get(targetId);
  if (!survivor)
    throw validation(
      [{ field: 'target_id', message: 'does not exist' }],
      'The surviving target does not exist.',
    );
  const { merged } = registry(ctx.world);
  if (merged.has(source.admin.id) || merged.has(survivor.admin.id)) {
    throw conflict('One of the targets was already merged into another one.');
  }
  const measurable = survivor.admin.status === 'approved' && survivor.admin.enabled;
  const moved = measurable ? source.admin.live.nodes_assigned : 0;
  recordReview(
    ctx.world,
    source.admin.id,
    ctx.now,
    'merged',
    `Merged into ${survivor.admin.slug}`,
    {
      merged_into: survivor.admin.id,
      status: { from: source.admin.status, to: 'disabled' },
    },
  );
  recordReview(ctx.world, survivor.admin.id, ctx.now, 'merged', `Absorbed ${source.admin.slug}`, {
    merged_from: source.admin.id,
    assignments_moved: moved,
  });
  merged.set(source.admin.id, survivor.admin.id);
  source.admin.status = 'disabled';
  source.admin.enabled = false;
  source.admin.updated_at = iso(ctx.now);
  silence(source);
  survivor.admin.live.nodes_assigned += moved;
  survivor.admin.updated_at = iso(ctx.now);
  touch(ctx.world);
  return { data: survivor.admin };
}

const HISTORY_LIST: ListSpec<TargetHistoryEntry> = { defaultSort: '-at' };

function targetHistory(ctx: Ctx): Reply<TargetHistoryEntry[]> {
  const { admin } = findTarget(ctx);
  const actor = { id: rngFor(ctx.world.seed, 'operator').uuid(), label: 'Demo Operator' };
  const session = (targetReviews.get(ctx.world)?.get(admin.id) ?? []).map(
    (entry, index): TargetHistoryEntry => ({
      id: rngFor(ctx.world.seed, 'target-history', admin.id, entry.at, index).uuid(),
      at: entry.at,
      source: 'review',
      action: entry.action,
      // Blocklist entries switch targets off on behalf of whoever created the entry.
      actor,
      note: entry.note,
      details: entry.details,
    }),
  );
  const rng = rngFor(ctx.world.seed, 'target-history', admin.id);
  const created = Date.parse(admin.created_at);
  // Targets created in this session have their own "submitted" entry.
  if (session.some((entry) => entry.action === 'submitted'))
    return listReply(session, ctx.query, HISTORY_LIST);
  const past: TargetHistoryEntry[] = [
    {
      id: rng.uuid(),
      at: admin.created_at,
      source: 'review',
      action: 'submitted',
      actor: admin.source ? null : actor,
      note: admin.source ? `Found by ${admin.source.name}.` : '',
      details: {},
    },
  ];
  if (
    admin.status !== 'pending_review' &&
    !session.some((entry) => entry.action !== 'validated' && entry.action !== 'edited')
  ) {
    past.unshift({
      id: rng.uuid(),
      at: iso(created + rng.int(2, 72) * HOUR),
      source: 'review',
      action: admin.status,
      actor: {
        id: rng.uuid(),
        label: rng.pick(['Amara Lindqvist', 'Keiko Arai', 'Luca Moretti', 'Nadia Haddad']),
      },
      note: admin.approval_note,
      details: admin.approval_basis
        ? { approval_basis: { from: '', to: admin.approval_basis } }
        : {},
    });
  }
  return listReply([...session, ...past], ctx.query, HISTORY_LIST);
}

function planFor(world: World, target: DemoTarget) {
  const fits = (plan: World['plans'][number]) =>
    plan.target_selector.categories?.includes(target.admin.category) === true;
  return (
    world.plans.find(
      (plan) =>
        plan.status === 'active' &&
        fits(plan) &&
        target.admin.protocols.includes(plan.measurement_type),
    ) ??
    world.plans.find((plan) => plan.status === 'active' && fits(plan)) ??
    world.plans.find((plan) => plan.status === 'active')
  );
}

const TARGET_NODE_LIST: ListSpec<TargetNode> = {
  filters: {
    country: (item, values) => oneOf(item.country, values),
    network_type: (item, values) => oneOf(item.network_type, values),
  },
  search: (item) => [item.node.name, item.country, item.asn === null ? null : `AS${item.asn}`],
  sort: {
    node: (item) => item.node.name,
    plan: (item) => item.plan.name,
    type: (item) => item.measurement_type,
  },
  sortable: [
    'node',
    'status',
    'country',
    'asn',
    'network_type',
    'plan',
    'type',
    'interval_sec',
    'distance_km',
    'score',
  ],
  tieBreak: (a, b) =>
    a.assignment_id < b.assignment_id ? -1 : a.assignment_id > b.assignment_id ? 1 : 0,
  defaultSort: 'node',
};

function targetNodes(ctx: Ctx): Reply<TargetNode[]> {
  const target = findTarget(ctx);
  const { admin } = target;
  const plan = planFor(ctx.world, target);
  const measuring = admin.status === 'approved' && admin.enabled && plan !== undefined;
  const reporting = measuring ? ctx.world.nodes.filter((node) => isReporting(node.status)) : [];
  const count = Math.min(admin.live.nodes_assigned, reporting.length);
  const rng = rngFor(ctx.world.seed, 'target-nodes', admin.id);
  const stride =
    reporting.length > 0
      ? 1 + rng.int(0, Math.max(0, Math.floor(reporting.length / Math.max(1, count)) - 1))
      : 1;
  const start = reporting.length > 0 ? rng.int(0, reporting.length - 1) : 0;
  const rows: TargetNode[] = [];
  for (let index = 0; index < count && plan; index += 1) {
    const node = reporting[(start + index * stride) % reporting.length];
    if (!node) break;
    const distance =
      admin.anycast ||
      admin.latitude === null ||
      admin.longitude === null ||
      node.latitude === null ||
      node.longitude === null
        ? null
        : Math.round(distanceKm(node.latitude, node.longitude, admin.latitude, admin.longitude));
    rows.push({
      assignment_id: rng.uuid(),
      node: { id: node.id, name: node.name },
      status: node.status,
      country: node.country,
      asn: node.asn,
      network_type: node.network_type,
      plan: { id: plan.id, name: plan.name },
      measurement_type: plan.measurement_type,
      ip_version:
        admin.ip_version !== 0 ? admin.ip_version : node.has_ipv6 && rng.chance(0.3) ? 6 : 4,
      interval_sec: plan.interval_sec,
      bucket: plan.bucket,
      distance_km: distance,
      score: round(rng.float(0.35, 0.99), 2),
    });
  }
  return listReply(rows, ctx.query, TARGET_NODE_LIST);
}

// ---------------------------------------------------------------------------
// Discovery
// ---------------------------------------------------------------------------

interface SourceSeed {
  id: string;
  name: string;
  kind: string;
  url: string;
  license: string;
  license_url: string;
  attribution: string;
  commercial_use: string;
  interval: number;
  enabled: boolean;
  /** Typical number of records a run sees. */
  seen: number;
  /** Runs before now that failed, newest first. */
  failing: number;
  /**
   * Not a discovery connector: routing reads the archive and writes only the health of the row.
   * No sync runs, enabled while a collector is configured.
   */
  archive?: boolean;
}

/** The connectors of backend/internal/discovery. Their runs in the demo are synthetic. */
const SOURCE_SEEDS: SourceSeed[] = [
  {
    id: 'peeringdb',
    name: 'PeeringDB',
    kind: 'registry',
    url: 'https://www.peeringdb.com/',
    license: 'PeeringDB Acceptable Use Policy',
    license_url: 'https://www.peeringdb.com/aup',
    attribution: 'Interconnection data from PeeringDB (https://www.peeringdb.com/)',
    commercial_use: 'restricted',
    interval: DAY,
    enabled: true,
    seen: 1840,
    failing: 12,
  },
  {
    id: 'iana-root-zone',
    name: 'IANA root zone database',
    kind: 'registry',
    url: 'https://www.iana.org/domains/root/files',
    license: 'No license statement for the root zone files (not verified)',
    license_url: 'https://www.iana.org/help/licensing-terms',
    attribution: 'Root zone data from IANA (https://www.iana.org/domains/root)',
    commercial_use: 'unknown',
    interval: DAY,
    enabled: true,
    seen: 1462,
    failing: 0,
  },
  {
    id: 'cloud_regions',
    name: 'Cloud provider region lists (AWS, Google Cloud, Hetzner)',
    kind: 'registry',
    url: 'https://ip-ranges.amazonaws.com/ip-ranges.json',
    license:
      'Mixed: botocore and region-picker Apache-2.0. AWS ip-ranges.json and Google cloud.json carry no license statement',
    license_url: 'https://docs.aws.amazon.com/vpc/latest/userguide/aws-ip-ranges.html',
    attribution:
      'Region lists from AWS, Google Cloud and Hetzner. Region names from botocore and region-picker (Apache-2.0)',
    commercial_use: 'unknown',
    interval: 7 * DAY,
    enabled: true,
    seen: 96,
    failing: 0,
  },
  {
    id: 'ripestat',
    name: 'RIPEstat Data API',
    kind: 'enrichment',
    url: 'https://stat.ripe.net/docs/data-api/ripestat-data-api',
    license: 'RIPEstat Service Terms and Conditions',
    license_url: 'https://www.ripe.net/about-us/legal/ripestat-service-terms-and-conditions/',
    attribution: 'Routing data from RIPEstat, RIPE NCC (https://stat.ripe.net/)',
    commercial_use: 'restricted',
    interval: 6 * HOUR,
    enabled: true,
    seen: 601,
    failing: 0,
  },
  {
    id: 'rir_stats',
    name: 'RIR delegation statistics (NRO combined extended file)',
    kind: 'statistics',
    url: 'https://www.nro.net/about/rirs/statistics/',
    license: 'No common license. Conditions differ per registry (see docs/data-sources.md)',
    license_url: 'https://www.nro.net/about/rirs/statistics/',
    attribution:
      'AS number registrations from the delegation statistics of AFRINIC, APNIC, ARIN, LACNIC and RIPE NCC',
    commercial_use: 'unknown',
    interval: DAY,
    enabled: true,
    seen: 118_000,
    failing: 0,
  },
  {
    id: 'status_pages',
    name: 'Provider status pages (official status APIs and feeds)',
    kind: 'status',
    url: 'https://support.atlassian.com/statuspage/docs/what-are-the-different-apis-under-statuspage/',
    license: 'No license statement. Incident content belongs to each page owner',
    license_url:
      'https://support.atlassian.com/statuspage/docs/what-are-the-different-apis-under-statuspage/',
    attribution:
      'Status information from the official status page of each provider, linked per incident',
    commercial_use: 'unknown',
    interval: 5 * MINUTE,
    enabled: true,
    seen: 24,
    failing: 0,
  },
  {
    id: 'cloudflare_radar',
    name: 'Cloudflare Radar',
    kind: 'outage',
    url: 'https://api.cloudflare.com/client/v4/radar/',
    license: 'CC BY-NC 4.0',
    license_url: 'https://developers.cloudflare.com/radar/',
    attribution: 'Source: Cloudflare Radar (CC BY-NC 4.0)',
    commercial_use: 'forbidden',
    interval: HOUR,
    enabled: true,
    seen: 38,
    failing: 0,
  },
  {
    id: 'routeviews',
    name: 'RouteViews (University of Oregon)',
    kind: 'archive',
    url: 'https://archive.routeviews.org',
    license: 'CC BY 4.0',
    license_url: 'https://www.routeviews.org/routeviews/licenses/',
    attribution:
      'This product utilizes data provided by RouteViews (www.routeviews.org). Use of this data is subject to the CC BY 4.0 license.',
    commercial_use: 'allowed',
    interval: 5 * MINUTE,
    enabled: true,
    seen: 0,
    failing: 0,
    archive: true,
  },
  {
    id: 'ioda',
    name: 'IODA (Internet Outage Detection and Analysis)',
    kind: 'outage',
    url: 'https://api.ioda.inetintel.cc.gatech.edu/v2/',
    license:
      'No published terms. API responses state: Copyright Georgia Tech Research Corporation, All Rights Reserved',
    license_url: 'https://ioda.inetintel.cc.gatech.edu/',
    attribution:
      'Outage signals from IODA, Georgia Tech Internet Intelligence Lab (https://ioda.inetintel.cc.gatech.edu/)',
    commercial_use: 'unknown',
    interval: HOUR,
    enabled: false,
    seen: 0,
    failing: 0,
  },
];

const RUN_SECONDS = 14;
const RUNS_PER_SOURCE = 14;

function buildDiscovery(world: World, state: RegistryState): void {
  for (const seed of SOURCE_SEEDS) {
    const rng = rngFor(world.seed, 'discovery', seed.id);
    const runs: DiscoveryRun[] = [];
    // A source without its required credential never ran, like on the server.
    if (seed.enabled && !seed.archive && missingCredential(world, seed.id) === null) {
      // The newest run starts somewhere inside the current interval.
      const step = Math.max(seed.interval, 2 * HOUR);
      const offset = rng.int(5, Math.max(6, Math.floor(step / MINUTE) - 5)) * MINUTE;
      for (let index = 0; index < RUNS_PER_SOURCE; index += 1) {
        const started = world.dayStart - offset - index * step;
        const failed = index < seed.failing;
        const partial = !failed && rng.chance(0.08);
        runs.push({
          id: rng.uuid(),
          source_id: seed.id,
          status: failed ? 'failed' : partial ? 'partial' : 'success',
          started_at: iso(started),
          finished_at: iso(started + rng.int(failed ? 2 : 8, failed ? 6 : 240) * SECOND),
          items_seen: failed ? 0 : Math.round(seed.seen * rng.float(0.97, 1.02)),
          items_created: failed ? 0 : rng.int(0, 4),
          items_updated: failed ? 0 : rng.int(0, 18),
          error: failed
            ? 'HTTP 429 from the source.'
            : partial
              ? 'Some records were skipped: missing required fields.'
              : '',
          details: partial ? { skipped: rng.int(1, 9) } : {},
        });
      }
    }
    state.runs.push(...runs);
    state.sources.push({
      id: seed.id,
      name: seed.name,
      kind: seed.kind,
      url: seed.url,
      license: seed.license,
      license_url: seed.license_url,
      attribution: seed.attribution,
      commercial_use: seed.commercial_use,
      config: {},
      enabled: seed.enabled,
      health: 'unknown',
      sync_interval_sec: seed.interval / SECOND,
      last_run: null,
      last_sync_at: null,
      last_success_at: null,
      last_error: '',
      updated_at: iso(world.dayStart - rng.int(3, 90) * DAY),
    });
  }
}

/** Finishes runs that started more than RUN_SECONDS ago. A sync of a failing source fails again. */
function settleRuns(world: World, now: number): RegistryState {
  const state = registry(world);
  for (const run of state.runs) {
    if (run.status !== 'running' || Date.parse(run.started_at) + RUN_SECONDS * SECOND > now)
      continue;
    const seed = SOURCE_SEEDS.find((entry) => entry.id === run.source_id);
    const rng = rngFor(world.seed, 'discovery-run', run.id);
    const failed = (seed?.failing ?? 0) > 0;
    run.status = failed ? 'failed' : 'success';
    run.finished_at = iso(Date.parse(run.started_at) + RUN_SECONDS * SECOND);
    run.items_seen = failed ? 0 : Math.round((seed?.seen ?? 0) * rng.float(0.98, 1.01));
    run.items_created = failed ? 0 : rng.int(0, 2);
    run.items_updated = failed ? 0 : rng.int(0, 9);
    run.error = failed ? 'HTTP 429 from the source.' : '';
  }
  return state;
}

function sourceView(
  world: World,
  now: number,
  state: RegistryState,
  source: DiscoverySource,
): DiscoverySource {
  const seed = SOURCE_SEEDS.find((entry) => entry.id === source.id);
  if (seed?.archive) {
    // Health as routing writes it: polled every interval while a collector is configured.
    const enabled = routeViewsCollectors(world).length > 0;
    const polled = enabled ? iso(now - 2 * MINUTE) : null;
    return {
      ...source,
      enabled,
      health: enabled ? 'ok' : 'disabled',
      last_run: null,
      last_sync_at: polled,
      last_success_at: polled,
      last_error: '',
    };
  }
  const missing = source.enabled ? missingCredential(world, source.id) : null;
  const runs = state.runs
    .filter((run) => run.source_id === source.id)
    .sort((a, b) => b.started_at.localeCompare(a.started_at));
  const last = runs[0] ?? null;
  const success = runs.find((run) => run.status === 'success' || run.status === 'partial');
  const finished = runs.find((run) => run.status !== 'running');
  let health = 'unknown';
  if (!source.enabled) health = 'disabled';
  else if (missing && !last) health = 'unknown';
  else if (finished?.status === 'failed') health = 'failing';
  else if (finished?.status === 'partial') health = 'degraded';
  else if (finished) health = 'ok';
  return {
    ...source,
    health,
    last_run: last,
    last_sync_at: last?.started_at ?? null,
    last_success_at: success?.finished_at ?? null,
    last_error: missing
      ? `not configured: ${missing} is not set`
      : finished?.status === 'failed'
        ? finished.error
        : '',
  };
}

/** Every source at once, ordered by id like the server (ORDER BY s.id). Not paginated. */
function sources(ctx: Ctx): Reply<DiscoverySource[]> {
  const state = settleRuns(ctx.world, ctx.now);
  const data = state.sources.map((source) => sourceView(ctx.world, ctx.now, state, source));
  return { data: data.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)) };
}

/** PATCH /discovery/sources/:id: switches a source on or off, like the server. */
function updateSource(ctx: Ctx): Reply<DiscoverySource> {
  const state = settleRuns(ctx.world, ctx.now);
  const source = state.sources.find((entry) => entry.id === param(ctx, 'id'));
  if (!source) throw notFound('There is no source with this id.');
  const body = bodyObject(ctx);
  if (typeof body.enabled !== 'boolean') {
    throw validation([{ field: 'enabled', message: 'is required' }]);
  }
  source.enabled = body.enabled;
  return { data: sourceView(ctx.world, ctx.now, state, source) };
}

function syncSource(ctx: Ctx): Reply<DiscoverySyncStarted> {
  const state = settleRuns(ctx.world, ctx.now);
  const source = state.sources.find((entry) => entry.id === param(ctx, 'id'));
  if (!source) throw notFound('There is no source with this id.');
  if (SOURCE_SEEDS.find((entry) => entry.id === source.id)?.archive) {
    throw notFound('There is no source with this id.');
  }
  if (!source.enabled) throw conflict('The source is disabled.');
  if (missingCredential(ctx.world, source.id)) {
    throw problem(
      503,
      'unavailable',
      'Unavailable',
      'The source is not configured: a required secret is not set on the server.',
    );
  }
  return { data: startRun(ctx, source) };
}

function startRun(ctx: Ctx, source: DiscoverySource): DiscoverySyncStarted {
  const state = registry(ctx.world);
  const run: DiscoveryRun = {
    id: rngFor(ctx.world.seed, 'discovery-sync', nextId(ctx.world, 'run')).uuid(),
    source_id: source.id,
    status: 'running',
    started_at: iso(ctx.now),
    finished_at: null,
    items_seen: 0,
    items_created: 0,
    items_updated: 0,
    error: '',
    details: { manual: true },
  };
  state.runs.push(run);
  return { source_id: source.id, run_id: run.id };
}

function credentials(ctx: Ctx): Reply<SourceCredential[]> {
  return { data: credentialList(ctx.world) };
}

/**
 * Stores a credential. A source that was enabled and waiting for exactly this value starts a
 * sync at once, like the server does.
 */
function putCredential(ctx: Ctx): Reply<SourceCredentialChange> {
  const id = param(ctx, 'id');
  const state = settleRuns(ctx.world, ctx.now);
  const source = state.sources.find((entry) => entry.id === id);
  const waiting = source?.enabled === true && missingCredential(ctx.world, id) !== null;
  const credential = setCredential(
    ctx.world,
    ctx.now,
    id,
    param(ctx, 'key'),
    bodyObject(ctx).value,
  );
  if (!credential) throw notFound('Credential not found.');
  const syncStarted = waiting && source !== undefined && missingCredential(ctx.world, id) === null;
  if (syncStarted) startRun(ctx, source);
  return { data: { credential, sync_started: syncStarted } };
}

function deleteCredential(ctx: Ctx): Reply<undefined> {
  if (!clearCredential(ctx.world, param(ctx, 'id'), param(ctx, 'key'))) {
    throw notFound('Credential not found.');
  }
  return { data: undefined };
}

const RUN_LIST: ListSpec<DiscoveryRun> = {
  filters: {
    source: (item, values) => oneOf(item.source_id, values),
    status: (item, values) => oneOf(item.status, values),
  },
  sort: { source: (item) => item.source_id },
  sortable: [
    'started_at',
    'finished_at',
    'source',
    'status',
    'items_seen',
    'items_created',
    'items_updated',
  ],
  defaultSort: '-started_at',
};

function runs(ctx: Ctx): Reply<DiscoveryRun[]> {
  return listReply(settleRuns(ctx.world, ctx.now).runs, ctx.query, RUN_LIST);
}

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_TARGETS_ROUTES: [
  method: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE',
  path: string,
  handler: Handler,
][] = [
  ['POST', '/targets', createTarget],
  ['POST', '/targets/merge', mergeTargets],
  ['PATCH', '/targets/:id', updateTarget],
  ['DELETE', '/targets/:id', deleteTarget],
  ['GET', '/targets/:id/history', targetHistory],
  ['GET', '/targets/:id/nodes', targetNodes],
  ['GET', '/providers', providers],
  ['POST', '/providers', createProvider],
  ['GET', '/providers/:id', provider],
  ['PATCH', '/providers/:id', updateProvider],
  ['DELETE', '/providers/:id', deleteProvider],
  ['GET', '/entities', entities],
  ['GET', '/blocklist', blocklist],
  ['POST', '/blocklist', createBlock],
  ['PATCH', '/blocklist/:id', updateBlock],
  ['DELETE', '/blocklist/:id', deleteBlock],
  ['GET', '/discovery/sources', sources],
  ['PATCH', '/discovery/sources/:id', updateSource],
  ['POST', '/discovery/sources/:id/sync', syncSource],
  ['GET', '/discovery/runs', runs],
  ['GET', '/discovery/credentials', credentials],
  ['PUT', '/discovery/sources/:id/credentials/:key', putCredential],
  ['DELETE', '/discovery/sources/:id/credentials/:key', deleteCredential],
];
