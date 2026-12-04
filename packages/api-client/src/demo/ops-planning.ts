/**
 * Demo handlers of measurement planning beyond routes-admin.ts: plan editing, jobs, campaigns
 * and the assignment list. Shapes follow types-ops.ts, which is generated from the server, and
 * the checks follow backend/internal/adminapi/ops (plans.go, jobs.go, campaigns.go).
 */

import type { Problem } from '../types';
import type {
  AdminNode,
  AdminTarget,
  MeasurementPlan,
  MeasurementType,
  NetworkType,
  SchedulerBucket,
  TargetCategory,
  TrustLevel,
} from '../types';
import type { Assignment, Campaign, Job, NodeSelector } from '../types-ops';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  validation,
  type Ctx,
  type Handler,
  type Reply,
} from './http';
import { listReply, oneOf, type ListSpec } from './lists';
import type { DemoTarget, World } from './model';
import { DAY, HOUR, iso, MINUTE, rngFor } from './rng';
import { assignmentsOfNode, planLive } from './routes-admin';
import { nextId } from './world';

type FieldError = NonNullable<Problem['errors']>[number];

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
const BUCKETS: readonly SchedulerBucket[] = [
  'regional',
  'global_reference',
  'supra_regional',
  'diagnostic',
  'node_to_node',
];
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
];
const NETWORK_TYPES: readonly NetworkType[] = ['DC', 'RES', 'MOB', 'ENT', 'EDU', 'UNK'];
const SELECTABLE_TRUST: readonly TrustLevel[] = ['pending', 'reduced', 'trusted'];

const JOB_STATUSES = ['queued', 'leased', 'completed', 'failed', 'expired', 'cancelled'] as const;
const CAMPAIGN_KINDS = ['manual', 'diagnostic', 'regional', 'global'] as const;
const CAMPAIGN_FINAL = ['completed', 'cancelled', 'expired'];
/** Status a PATCH may set, and the statuses it may come from. */
const CAMPAIGN_MOVES: Record<string, string[]> = {
  paused: ['scheduled', 'running'],
  scheduled: ['paused'],
  cancelled: ['scheduled', 'running', 'paused'],
};

const MIN_INTERVAL_SEC = 30;
const MIN_TRACEROUTE_INTERVAL_SEC = 300;
const MAX_INTERVAL_SEC = 86_400;
const MIN_TIMEOUT_MS = 100;
const MAX_TIMEOUT_MS = 60_000;
const MAX_JOB_NODES = 50;
const MAX_OPEN_JOBS_PER_NODE = 20;
const MAX_CAMPAIGN_TARGETS = 20;
const MAX_CAMPAIGN_JOBS = 1000;
const NOT_MEASURING = ['pending', 'quarantined', 'revoked', 'retired'];

// ---------------------------------------------------------------------------
// Field checks
// ---------------------------------------------------------------------------

class Problems {
  readonly list: FieldError[] = [];
  add(field: string, message: string): void {
    this.list.push({ field, message });
  }
  throwIfAny(detail: string): void {
    if (this.list.length > 0) throw validation(this.list, detail);
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function stringList(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((entry): entry is string => typeof entry === 'string')
    : [];
}

function text(body: Record<string, unknown>, field: string): string | undefined {
  const value = body[field];
  return typeof value === 'string' ? value.trim() : undefined;
}

function int(body: Record<string, unknown>, field: string): number | undefined {
  const value = body[field];
  return typeof value === 'number' && Number.isFinite(value) ? Math.floor(value) : undefined;
}

function range(p: Problems, field: string, value: number, min: number, max: number): void {
  if (value < min || value > max) p.add(field, `must be between ${min} and ${max}`);
}

function time(
  p: Problems,
  body: Record<string, unknown>,
  field: string,
): number | null | undefined {
  const value = body[field];
  if (value === undefined) return undefined;
  if (value === null) return null;
  const parsed = typeof value === 'string' ? Date.parse(value) : Number.NaN;
  if (!Number.isFinite(parsed)) {
    p.add(field, 'must be an RFC 3339 timestamp');
    return undefined;
  }
  return parsed;
}

function nodeSelector(p: Problems, field: string, raw: unknown): NodeSelector {
  if (raw === undefined || raw === null) return {};
  if (!isRecord(raw)) {
    p.add(field, 'must be an object');
    return {};
  }
  const out: NodeSelector = {};
  const groups = stringList(raw.group_ids);
  const countries = stringList(raw.countries).map((code) => code.toUpperCase());
  const types = stringList(raw.network_types);
  if (groups.length > 0) out.group_ids = groups;
  if (countries.some((code) => !/^[A-Z]{2}$/.test(code)))
    p.add(`${field}.countries`, 'must contain ISO 3166 country codes');
  if (countries.length > 0) out.countries = countries;
  if (types.some((type) => !NETWORK_TYPES.includes(type as NetworkType))) {
    p.add(`${field}.network_types`, `must contain network types: ${NETWORK_TYPES.join(', ')}`);
  }
  if (types.length > 0) out.network_types = types;
  if (typeof raw.min_trust === 'string' && raw.min_trust !== '') {
    if (!SELECTABLE_TRUST.includes(raw.min_trust as TrustLevel)) {
      p.add(`${field}.min_trust`, `must be one of: ${SELECTABLE_TRUST.join(', ')}`);
    }
    out.min_trust = raw.min_trust;
  }
  if (raw.require_ipv6 === true) out.require_ipv6 = true;
  return out;
}

function findTarget(world: World, id: string): DemoTarget | undefined {
  return world.targetById.get(id) ?? world.targets.find((entry) => entry.admin.id === id);
}

function findNode(world: World, id: string): AdminNode | undefined {
  const index = world.nodeIndex.get(id);
  return index === undefined ? undefined : world.nodes[index];
}

// ---------------------------------------------------------------------------
// Plans: create, change, archive, delete
// ---------------------------------------------------------------------------

function findPlan(ctx: Ctx): MeasurementPlan {
  const found = ctx.world.plans.find((entry) => entry.id === param(ctx, 'id'));
  if (!found) throw notFound('There is no plan with this id.');
  return found;
}

type PlanFields = Omit<MeasurementPlan, 'id' | 'built_in' | 'created_at' | 'updated_at' | 'live'>;

/** Applies the named fields of the body to the plan fields. A named selector replaces the stored one. */
function applyPlan(body: Record<string, unknown>, into: PlanFields, p: Problems): void {
  const name = text(body, 'name');
  if (name !== undefined) into.name = name;
  const description = text(body, 'description');
  if (description !== undefined) into.description = description;
  const type = text(body, 'measurement_type');
  if (type !== undefined) into.measurement_type = type as MeasurementType;
  if (isRecord(body.params)) into.params = body.params;
  const interval = int(body, 'interval_sec');
  if (interval !== undefined && interval !== 0) into.interval_sec = interval;
  const timeout = int(body, 'timeout_ms');
  if (timeout !== undefined && timeout !== 0) into.timeout_ms = timeout;
  const priority = int(body, 'priority');
  if (priority !== undefined) into.priority = priority;
  const bucket = text(body, 'bucket');
  if (bucket !== undefined && bucket !== '') into.bucket = bucket as SchedulerBucket;
  if ('target_selector' in body) {
    const raw = isRecord(body.target_selector) ? body.target_selector : {};
    const selector: MeasurementPlan['target_selector'] = {};
    const categories = stringList(raw.categories);
    const ids = stringList(raw.target_ids);
    const tags = stringList(raw.tags);
    const countries = stringList(raw.countries).map((code) => code.toUpperCase());
    if (categories.length > 0) selector.categories = categories as TargetCategory[];
    if (ids.length > 0) selector.target_ids = ids;
    if (tags.length > 0) selector.tags = tags;
    if (countries.length > 0) selector.countries = countries;
    into.target_selector = selector;
  }
  if ('node_selector' in body) {
    into.node_selector = nodeSelector(
      p,
      'node_selector',
      body.node_selector,
    ) as MeasurementPlan['node_selector'];
  }
  const perTarget = int(body, 'nodes_per_target');
  if (perTarget !== undefined && perTarget !== 0) into.nodes_per_target = perTarget;
  const asns = int(body, 'min_distinct_asns');
  if (asns !== undefined && asns !== 0) into.min_distinct_asns = asns;
  if ('max_distance_km' in body) {
    const value = body.max_distance_km;
    into.max_distance_km = typeof value === 'number' ? Math.floor(value) : null;
  }
  if (Array.isArray(body.ip_versions)) {
    into.ip_versions = body.ip_versions.filter(
      (entry): entry is 4 | 6 => entry === 4 || entry === 6,
    );
    if (into.ip_versions.length !== body.ip_versions.length || into.ip_versions.length === 0) {
      p.add('ip_versions', 'must contain 4, 6 or both');
    }
    into.ip_versions = [...new Set(into.ip_versions)];
  }
  const status = text(body, 'status');
  if (status !== undefined && status !== '') into.status = status as MeasurementPlan['status'];
}

function checkPlan(world: World, plan: PlanFields, p: Problems): void {
  if (plan.name.length < 1 || plan.name.length > 120)
    p.add('name', 'must have 1 to 120 characters');
  if (plan.description.length > 2000) p.add('description', 'must have at most 2000 characters');
  if (!TYPES.includes(plan.measurement_type)) {
    p.add('measurement_type', `must be one of: ${TYPES.join(', ')}`);
  } else {
    const min =
      plan.measurement_type === 'traceroute' ? MIN_TRACEROUTE_INTERVAL_SEC : MIN_INTERVAL_SEC;
    if (plan.interval_sec < min || plan.interval_sec > MAX_INTERVAL_SEC) {
      p.add(
        'interval_sec',
        `must be between ${min} and ${MAX_INTERVAL_SEC} seconds for ${plan.measurement_type}`,
      );
    }
  }
  if (plan.timeout_ms < MIN_TIMEOUT_MS || plan.timeout_ms > MAX_TIMEOUT_MS) {
    p.add('timeout_ms', `must be between ${MIN_TIMEOUT_MS} and ${MAX_TIMEOUT_MS}`);
  } else if (plan.timeout_ms >= plan.interval_sec * 1000) {
    p.add('timeout_ms', 'must be shorter than the interval');
  }
  range(p, 'priority', plan.priority, 0, 100);
  if (!BUCKETS.includes(plan.bucket)) p.add('bucket', `must be one of: ${BUCKETS.join(', ')}`);
  const ts = plan.target_selector;
  if (ts.categories?.some((category) => !CATEGORIES.includes(category))) {
    p.add('target_selector.categories', `must contain target categories: ${CATEGORIES.join(', ')}`);
  }
  if (ts.countries?.some((code) => !/^[A-Z]{2}$/.test(code)))
    p.add('target_selector.countries', 'must contain ISO 3166 country codes');
  if (
    (ts.categories?.length ?? 0) +
      (ts.target_ids?.length ?? 0) +
      (ts.tags?.length ?? 0) +
      (ts.countries?.length ?? 0) ===
    0
  ) {
    p.add('target_selector', 'must select targets by category, ID, tag or country');
  }
  if (ts.target_ids?.some((id) => !findTarget(world, id)))
    p.add('target_selector.target_ids', 'names a target that does not exist');
  range(p, 'nodes_per_target', plan.nodes_per_target, 1, 100);
  if (plan.min_distinct_asns < 1 || plan.min_distinct_asns > plan.nodes_per_target) {
    p.add('min_distinct_asns', 'must be between 1 and nodes_per_target');
  }
  if (
    plan.max_distance_km !== null &&
    (plan.max_distance_km < 1 || plan.max_distance_km > 20_040)
  ) {
    p.add('max_distance_km', 'must be null or between 1 and 20040');
  }
}

export function createPlan(ctx: Ctx): Reply<MeasurementPlan> {
  const body = bodyObject(ctx);
  const p = new Problems();
  const fields: PlanFields = {
    name: '',
    description: '',
    status: 'draft',
    measurement_type: 'ping',
    params: {},
    interval_sec: 300,
    timeout_ms: 10_000,
    priority: 50,
    bucket: 'regional',
    target_selector: {},
    node_selector: {},
    nodes_per_target: 5,
    min_distinct_asns: 2,
    max_distance_km: null,
    ip_versions: [4, 6],
  };
  if (typeof body.measurement_type !== 'string')
    p.add('measurement_type', `must be one of: ${TYPES.join(', ')}`);
  applyPlan(body, fields, p);
  fields.status = 'draft';
  checkPlan(ctx.world, fields, p);
  p.throwIfAny('The plan is not valid.');
  const plan: MeasurementPlan = {
    ...fields,
    id: rngFor(ctx.world.seed, 'plan-created', ctx.world.counter++).uuid(),
    built_in: false,
    created_at: iso(ctx.now),
    updated_at: iso(ctx.now),
    live: { targets: 0, nodes: 0, assignments: 0, requests_per_min: 0 },
  };
  ctx.world.plans.push(plan);
  return { data: plan };
}

export function updatePlan(ctx: Ctx): Reply<MeasurementPlan> {
  const plan = findPlan(ctx);
  const body = bodyObject(ctx);
  const p = new Problems();
  const {
    id: _id,
    built_in: _builtIn,
    created_at: _created,
    updated_at: _updated,
    live: _live,
    ...current
  } = plan;
  const next: PlanFields = structuredClone(current);
  applyPlan(body, next, p);
  if (next.measurement_type !== plan.measurement_type) {
    throw validation(
      [{ field: 'measurement_type', message: 'cannot change: create another plan' }],
      'The measurement type of a plan cannot change.',
    );
  }
  if (
    next.status !== plan.status &&
    !(next.status === 'archived' || (next.status === 'draft' && plan.status === 'archived'))
  ) {
    throw validation(
      [
        {
          field: 'status',
          message:
            'can be set to archived, or to draft for an archived plan. Use POST /plans/{id}/activate and /pause otherwise',
        },
      ],
      'The status changes through the routes for it.',
    );
  }
  checkPlan(ctx.world, next, p);
  p.throwIfAny('The plan is not valid.');
  Object.assign(plan, next);
  plan.updated_at = iso(ctx.now);
  plan.live = planLive(ctx.world, plan);
  ctx.world.revision += 1;
  return { data: plan };
}

export function deletePlan(ctx: Ctx): Reply<undefined> {
  const plan = findPlan(ctx);
  if (plan.built_in)
    throw conflict('A built-in plan cannot be deleted. Pause or archive it instead.');
  if (plan.status === 'active') throw conflict('The plan is active. Pause it before deleting it.');
  ctx.world.plans.splice(ctx.world.plans.indexOf(plan), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Assignments
// ---------------------------------------------------------------------------

/** Nodes the list covers when no node is named: the busiest, so a page shows real spread. */
const ASSIGNMENT_NODES = 60;

const ASSIGNMENT_LIST: ListSpec<Assignment> = {
  filters: {
    node: (item, values) => oneOf(item.node.id, values),
    target: (item, values) => oneOf(item.target.id, values),
    plan: (item, values) => oneOf(item.plan.id, values),
    type: (item, values) => oneOf(item.measurement_type, values),
    bucket: (item, values) => oneOf(item.bucket, values),
    active: (item, values) => values.includes(String(item.active)),
  },
  sort: {
    node: (item) => item.node.name,
    target: (item) => item.target.name,
    plan: (item) => item.plan.name,
    type: (item) => item.measurement_type,
  },
  sortable: [
    'id',
    'node',
    'target',
    'plan',
    'type',
    'bucket',
    'priority',
    'interval_sec',
    'distance_km',
    'score',
  ],
  defaultSort: 'id',
};

export function assignments(ctx: Ctx): Reply<Assignment[]> {
  const { world, now } = ctx;
  const wanted = ctx.query.list('node');
  const nodes = wanted
    ? wanted
        .map((id) => findNode(world, id))
        .filter((node): node is AdminNode => node !== undefined)
    : world.nodes
        .filter((node) => node.live.measurements_per_min !== null && node.live.assignments > 0)
        .sort((a, b) => b.live.assignments - a.live.assignments)
        .slice(0, ASSIGNMENT_NODES);
  const rows = nodes.flatMap((node) =>
    assignmentsOfNode(world, node, now).map((row) => ({
      ...row,
      node: { id: node.id, name: node.name },
      active: true,
    })),
  );
  return listReply(rows, ctx.query, ASSIGNMENT_LIST);
}

// ---------------------------------------------------------------------------
// Jobs and campaigns: one store per world, seeded on first use
// ---------------------------------------------------------------------------

interface PlanningStore {
  jobs: Job[];
  campaigns: Campaign[];
  /** Jobs created in this session. They move from queued to completed as time passes. */
  moving: Set<string>;
}

const stores = new WeakMap<World, PlanningStore>();

function measuringNodes(world: World): AdminNode[] {
  return world.nodes.filter((node) => node.live.measurements_per_min !== null && !node.paused);
}

function targetsFor(world: World, type: MeasurementType): DemoTarget[] {
  return world.targets.filter(
    (target) =>
      target.admin.status === 'approved' &&
      target.admin.enabled &&
      target.admin.protocols.includes(type),
  );
}

function idName(entry: { id: string; name: string }): { id: string; name: string } {
  return { id: entry.id, name: entry.name };
}

interface CampaignSeed {
  name: string;
  kind: (typeof CAMPAIGN_KINDS)[number];
  type: MeasurementType;
  status: string;
  /** Start and end relative to the first request, in ms. */
  start: number;
  end: number;
  targets: number;
  jobs: number;
  incident: boolean;
  selector: NodeSelector;
}

const CAMPAIGN_SEEDS: CampaignSeed[] = [
  {
    name: 'Resolver check after DNS incident',
    kind: 'diagnostic',
    type: 'dns',
    status: 'running',
    start: -2 * HOUR,
    end: 22 * HOUR,
    targets: 3,
    jobs: 18,
    incident: true,
    selector: { min_trust: 'reduced' },
  },
  {
    name: 'Latency survey, central Europe',
    kind: 'regional',
    type: 'ping',
    status: 'completed',
    start: -3 * DAY,
    end: -2 * DAY,
    targets: 6,
    jobs: 24,
    incident: false,
    selector: { countries: ['DE', 'AT', 'CH', 'PL', 'CZ'] },
  },
  {
    name: 'TLS handshake baseline',
    kind: 'global',
    type: 'tls',
    status: 'scheduled',
    start: 6 * HOUR,
    end: 2 * DAY,
    targets: 5,
    jobs: 0,
    incident: false,
    selector: { min_trust: 'trusted' },
  },
  {
    name: 'HTTP reachability of CDN edges',
    kind: 'manual',
    type: 'http',
    status: 'paused',
    start: -5 * HOUR,
    end: DAY,
    targets: 4,
    jobs: 9,
    incident: false,
    selector: { network_types: ['RES', 'MOB'] },
  },
  {
    name: 'Traceroute to cloud regions',
    kind: 'manual',
    type: 'traceroute',
    status: 'cancelled',
    start: -30 * HOUR,
    end: -6 * HOUR,
    targets: 4,
    jobs: 7,
    incident: false,
    selector: {},
  },
];

function seedJob(
  world: World,
  key: string,
  index: number,
  now: number,
  node: AdminNode,
  target: AdminTarget,
  type: MeasurementType,
  status: (typeof JOB_STATUSES)[number],
  createdAt: number,
  campaign: Campaign | null,
): Job {
  const rng = rngFor(world.seed, key, index);
  const repeat = campaign ? 1 : rng.pick([1, 1, 1, 3, 5]);
  const done = status === 'completed' || status === 'failed';
  const leased = status === 'leased' || done || status === 'expired';
  return {
    id: rng.uuid(),
    campaign: campaign ? idName(campaign) : null,
    node: idName(node),
    target: idName(target),
    measurement_type: type,
    params: type === 'dns' ? { qname: 'example.com', qtype: 'A' } : {},
    ip_version: rng.pick([0, 0, 4, 6]),
    priority: campaign ? 60 : 70,
    timeout_ms: type === 'traceroute' ? 30_000 : 10_000,
    repeat,
    max_retries: rng.int(0, 2),
    status,
    not_before: iso(createdAt),
    not_after: iso(createdAt + 15 * MINUTE),
    leased_at: leased && status !== 'expired' ? iso(createdAt + rng.int(5, 40) * 1000) : null,
    completed_at:
      done || status === 'expired' || status === 'cancelled'
        ? iso(Math.min(now, createdAt + rng.int(1, 14) * MINUTE))
        : null,
    results_received:
      status === 'completed' ? repeat : status === 'failed' ? rng.int(0, repeat - 1) : 0,
    created_by: null,
    created_at: iso(createdAt),
  };
}

function seedStore(world: World, now: number): PlanningStore {
  const store: PlanningStore = { jobs: [], campaigns: [], moving: new Set() };
  const nodes = measuringNodes(world);
  if (nodes.length === 0) return store;

  CAMPAIGN_SEEDS.forEach((seed, index) => {
    const rng = rngFor(world.seed, 'campaign', index);
    const candidates = targetsFor(world, seed.type);
    const targets = candidates.slice(0, seed.targets);
    if (targets.length === 0) return;
    const incident = seed.incident
      ? (world.incidents.find((entry) => entry.endMs === null) ?? null)
      : null;
    const startsAt = now + seed.start;
    const campaign: Campaign = {
      id: rng.uuid(),
      name: seed.name,
      kind: seed.kind,
      status: seed.status,
      incident_id: incident ? incident.summary.id : null,
      measurement_type: seed.type,
      params: seed.type === 'dns' ? { qname: 'example.com', qtype: 'A' } : {},
      targets: targets.map((target) => idName(target.admin)),
      node_selector: seed.selector,
      starts_at: iso(startsAt),
      ends_at: iso(now + seed.end),
      max_jobs: 200,
      created_by: null,
      created_at: iso(startsAt - rng.int(10, 90) * MINUTE),
      updated_at: iso(seed.start < 0 ? now - rng.int(5, 60) * MINUTE : startsAt - HOUR),
      live: { jobs: 0, by_status: {} },
    };
    store.campaigns.push(campaign);
    for (let i = 0; i < seed.jobs; i += 1) {
      const jobRng = rngFor(world.seed, `campaign-job:${index}`, i);
      const span = Math.min(now, now + seed.end) - startsAt;
      const createdAt = startsAt + Math.floor((span * i) / Math.max(1, seed.jobs));
      const age = now - createdAt;
      const status: (typeof JOB_STATUSES)[number] =
        seed.status === 'cancelled' && age < 8 * HOUR
          ? 'cancelled'
          : age < 2 * MINUTE
            ? 'queued'
            : age < 4 * MINUTE
              ? 'leased'
              : jobRng.chance(0.1)
                ? 'failed'
                : jobRng.chance(0.05)
                  ? 'expired'
                  : 'completed';
      const target = jobRng.pick(targets).admin;
      store.jobs.push(
        seedJob(
          world,
          `campaign-job-row:${index}`,
          i,
          now,
          jobRng.pick(nodes),
          target,
          seed.type,
          status,
          createdAt,
          campaign,
        ),
      );
    }
  });

  const manual: [MeasurementType, (typeof JOB_STATUSES)[number], number][] = [
    ['ping', 'queued', 1 * MINUTE],
    ['dns', 'leased', 3 * MINUTE],
    ['http', 'completed', 25 * MINUTE],
    ['traceroute', 'completed', 50 * MINUTE],
    ['tls', 'failed', 2 * HOUR],
    ['ping', 'completed', 3 * HOUR],
    ['dns', 'expired', 5 * HOUR],
    ['tcp', 'cancelled', 7 * HOUR],
    ['http', 'completed', 11 * HOUR],
    ['ping', 'completed', 20 * HOUR],
    ['ntp', 'completed', 26 * HOUR],
    ['traceroute', 'failed', 31 * HOUR],
  ];
  manual.forEach(([type, status, ago], index) => {
    const rng = rngFor(world.seed, 'manual-job', index);
    const targets = targetsFor(world, type);
    if (targets.length === 0) return;
    store.jobs.push(
      seedJob(
        world,
        'manual-job-row',
        index,
        now,
        rng.pick(nodes),
        rng.pick(targets).admin,
        type,
        status,
        now - ago,
        null,
      ),
    );
  });

  store.jobs.sort((a, b) =>
    a.created_at < b.created_at ? 1 : a.created_at > b.created_at ? -1 : 0,
  );
  return store;
}

function planning(world: World, now: number): PlanningStore {
  let store = stores.get(world);
  if (!store) {
    store = seedStore(world, now);
    stores.set(world, store);
  }
  return store;
}

/** Jobs of this session move on with the clock: leased after 15 s, completed after 45 s. */
function advance(store: PlanningStore, now: number): void {
  for (const job of store.jobs) {
    if (!store.moving.has(job.id)) continue;
    const start = Date.parse(job.not_before);
    if (job.status === 'queued' && now >= start + 15_000) {
      job.status = 'leased';
      job.leased_at = iso(start + 15_000);
    }
    if (job.status === 'leased' && now >= start + 45_000) {
      job.status = 'completed';
      job.completed_at = iso(start + 45_000);
      job.results_received = job.repeat;
    }
    if (job.status === 'completed' || job.status === 'cancelled') store.moving.delete(job.id);
  }
  for (const campaign of store.campaigns) {
    if (campaign.status === 'scheduled' && Date.parse(campaign.starts_at) <= now)
      campaign.status = 'running';
    if (
      (campaign.status === 'running' || campaign.status === 'paused') &&
      Date.parse(campaign.ends_at) <= now
    ) {
      campaign.status = campaign.status === 'running' ? 'completed' : 'expired';
    }
  }
}

function withLive(store: PlanningStore, campaign: Campaign): Campaign {
  const byStatus: Record<string, number> = Object.fromEntries(
    JOB_STATUSES.map((status) => [status, 0]),
  );
  let jobs = 0;
  for (const job of store.jobs) {
    if (job.campaign?.id !== campaign.id) continue;
    byStatus[job.status] = (byStatus[job.status] ?? 0) + 1;
    jobs += 1;
  }
  campaign.live = { jobs, by_status: byStatus };
  return campaign;
}

/** The job behind the node action "diagnostic". */
export function queueDiagnosticJob(
  world: World,
  now: number,
  node: AdminNode,
  target: AdminTarget,
  type: MeasurementType,
): Job {
  const job: Job = {
    id: nextId(world, 'job'),
    campaign: null,
    node: { id: node.id, name: node.name },
    target: { id: target.id, name: target.name },
    measurement_type: type,
    params: {},
    ip_version: 0,
    priority: 80,
    timeout_ms: 10000,
    repeat: 1,
    max_retries: 0,
    status: 'queued',
    not_before: iso(now),
    not_after: iso(now + 10 * MINUTE),
    leased_at: null,
    completed_at: null,
    results_received: 0,
    created_by: null,
    created_at: iso(now),
  };
  const store = planning(world, now);
  store.jobs.unshift(job);
  store.moving.add(job.id);
  return job;
}

const JOB_LIST: ListSpec<Job> = {
  filters: {
    node: (item, values) => oneOf(item.node.id, values),
    target: (item, values) => oneOf(item.target.id, values),
    campaign: (item, values) => oneOf(item.campaign?.id, values),
    status: (item, values) => oneOf(item.status, values),
    type: (item, values) => oneOf(item.measurement_type, values),
  },
  sort: {
    type: (item) => item.measurement_type,
    node: (item) => item.node.name,
    target: (item) => item.target.name,
  },
  sortable: [
    'created_at',
    'not_before',
    'not_after',
    'completed_at',
    'status',
    'type',
    'priority',
    'results_received',
    'node',
    'target',
  ],
  defaultSort: '-created_at',
};

export function jobs(ctx: Ctx): Reply<Job[]> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  return listReply(store.jobs, ctx.query, JOB_LIST);
}

export function createJobs(ctx: Ctx): Reply<Job[]> {
  const { world, now } = ctx;
  const body = bodyObject(ctx);
  const store = planning(world, now);
  advance(store, now);
  const p = new Problems();

  const nodeIds = [...new Set(stringList(body.node_ids))];
  if (nodeIds.length < 1 || nodeIds.length > MAX_JOB_NODES)
    p.add('node_ids', `must name 1 to ${MAX_JOB_NODES} nodes`);
  const type = text(body, 'measurement_type') as MeasurementType | undefined;
  if (!type || !TYPES.includes(type))
    p.add('measurement_type', `must be one of: ${TYPES.join(', ')}`);
  const ipVersion = int(body, 'ip_version') ?? 0;
  if (![0, 4, 6].includes(ipVersion)) p.add('ip_version', 'must be 0, 4 or 6');
  const priority = int(body, 'priority') ?? 70;
  range(p, 'priority', priority, 0, 100);
  const timeout = int(body, 'timeout_ms') || 10_000;
  range(p, 'timeout_ms', timeout, MIN_TIMEOUT_MS, MAX_TIMEOUT_MS);
  const repeat = int(body, 'repeat') || 1;
  range(p, 'repeat', repeat, 1, 5);
  const retries = int(body, 'max_retries') ?? 0;
  range(p, 'max_retries', retries, 0, 2);
  const notBefore = time(p, body, 'not_before') ?? now;
  const notAfter = time(p, body, 'not_after') ?? notBefore + 15 * MINUTE;
  if (notBefore < now - MINUTE) p.add('not_before', 'must not be in the past');
  if (notAfter <= notBefore) p.add('not_after', 'must be after not_before');
  else if (notAfter > now + HOUR) p.add('not_after', 'must be at most one hour ahead');

  const targetId = text(body, 'target_id') ?? '';
  const target = findTarget(world, targetId)?.admin;
  if (!target) {
    p.add(
      'target_id',
      targetId === '' ? 'must be the UUID of a target' : 'names a target that does not exist',
    );
  } else if (target.status !== 'approved') {
    p.add('target_id', `the target ${target.name} is not approved`);
  } else if (!target.enabled) {
    p.add('target_id', `the target ${target.name} is switched off`);
  } else if (type && !target.protocols.includes(type)) {
    p.add('target_id', `the target ${target.name} may not be measured with ${type}`);
  }

  const nodes: AdminNode[] = [];
  for (const id of nodeIds) {
    const node = findNode(world, id);
    if (!node) {
      p.add('node_ids', 'names a node that does not exist');
      continue;
    }
    const open = store.jobs.filter(
      (job) => job.node.id === id && (job.status === 'queued' || job.status === 'leased'),
    ).length;
    if (NOT_MEASURING.includes(node.status))
      p.add('node_ids', `the node ${node.name} is ${node.status} and takes no jobs`);
    else if (node.paused) p.add('node_ids', `the node ${node.name} is paused`);
    else if (ipVersion === 6 && !node.has_ipv6)
      p.add('node_ids', `the node ${node.name} has no IPv6`);
    else if (open >= MAX_OPEN_JOBS_PER_NODE)
      p.add('node_ids', `the node ${node.name} already has ${open} open jobs`);
    nodes.push(node);
  }
  p.throwIfAny('The job is not valid.');
  if (world.scheduler.emergency_stop)
    throw conflict(
      'The emergency stop is active. No measurements are handed out until it is lifted.',
    );
  if (!target || !type) throw conflict('The job is not valid.');

  const created = nodes.map((node): Job => {
    const job: Job = {
      id: nextId(world, 'job'),
      campaign: null,
      node: idName(node),
      target: idName(target),
      measurement_type: type,
      params: isRecord(body.params) ? body.params : {},
      ip_version: ipVersion,
      priority,
      timeout_ms: timeout,
      repeat,
      max_retries: retries,
      status: 'queued',
      not_before: iso(notBefore),
      not_after: iso(notAfter),
      leased_at: null,
      completed_at: null,
      results_received: 0,
      created_by: null,
      created_at: iso(now),
    };
    store.moving.add(job.id);
    return job;
  });
  store.jobs.unshift(...created);
  return { data: created };
}

export function cancelJob(ctx: Ctx): Reply<Job> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  const job = store.jobs.find((entry) => entry.id === param(ctx, 'id'));
  if (!job) throw notFound('There is no job with this id.');
  if (job.status !== 'queued' && job.status !== 'leased')
    throw conflict(`The job is ${job.status} and cannot be cancelled.`);
  job.status = 'cancelled';
  job.completed_at = iso(ctx.now);
  store.moving.delete(job.id);
  return { data: job };
}

const CAMPAIGN_LIST: ListSpec<Campaign> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    kind: (item, values) => oneOf(item.kind, values),
    type: (item, values) => oneOf(item.measurement_type, values),
    incident: (item, values) => oneOf(item.incident_id, values),
  },
  search: (item) => [
    item.name,
    item.measurement_type,
    ...item.targets.map((target) => target.name),
  ],
  sort: { type: (item) => item.measurement_type },
  sortable: [
    'created_at',
    'updated_at',
    'starts_at',
    'ends_at',
    'name',
    'status',
    'kind',
    'type',
    'max_jobs',
  ],
  defaultSort: '-created_at',
};

export function campaigns(ctx: Ctx): Reply<Campaign[]> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  return listReply(
    store.campaigns.map((entry) => withLive(store, entry)),
    ctx.query,
    CAMPAIGN_LIST,
  );
}

function findCampaign(ctx: Ctx, store: PlanningStore): Campaign {
  const found = store.campaigns.find((entry) => entry.id === param(ctx, 'id'));
  if (!found) throw notFound('There is no campaign with this id.');
  return found;
}

export function campaign(ctx: Ctx): Reply<Campaign> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  return { data: withLive(store, findCampaign(ctx, store)) };
}

interface CampaignFields {
  name: string;
  kind: string;
  incident_id: string | null;
  measurement_type: string;
  params: Record<string, unknown>;
  target_ids: string[];
  node_selector: NodeSelector;
  starts_at: number;
  ends_at: number | null;
  max_jobs: number;
  status: string;
}

function applyCampaign(
  body: Record<string, unknown>,
  into: CampaignFields,
  p: Problems,
  now: number,
): void {
  const name = text(body, 'name');
  if (name !== undefined) into.name = name;
  const kind = text(body, 'kind');
  if (kind !== undefined && kind !== '') into.kind = kind;
  if ('incident_id' in body)
    into.incident_id =
      typeof body.incident_id === 'string' && body.incident_id !== '' ? body.incident_id : null;
  const type = text(body, 'measurement_type');
  if (type !== undefined) into.measurement_type = type;
  if (isRecord(body.params)) into.params = body.params;
  if ('target_ids' in body) into.target_ids = [...new Set(stringList(body.target_ids))];
  if ('node_selector' in body)
    into.node_selector = nodeSelector(p, 'node_selector', body.node_selector);
  const starts = time(p, body, 'starts_at');
  if (starts !== undefined) into.starts_at = starts ?? now;
  const ends = time(p, body, 'ends_at');
  if (ends !== undefined) into.ends_at = ends;
  const maxJobs = int(body, 'max_jobs');
  if (maxJobs !== undefined && maxJobs !== 0) into.max_jobs = maxJobs;
  const status = text(body, 'status');
  if (status !== undefined && status !== '') into.status = status;
}

function checkCampaign(ctx: Ctx, fields: CampaignFields, p: Problems): void {
  if (fields.name.length < 1 || fields.name.length > 120)
    p.add('name', 'must have 1 to 120 characters');
  if (!(CAMPAIGN_KINDS as readonly string[]).includes(fields.kind))
    p.add('kind', `must be one of: ${CAMPAIGN_KINDS.join(', ')}`);
  if (!TYPES.includes(fields.measurement_type as MeasurementType))
    p.add('measurement_type', `must be one of: ${TYPES.join(', ')}`);
  if (fields.target_ids.length < 1 || fields.target_ids.length > MAX_CAMPAIGN_TARGETS) {
    p.add('target_ids', `must name 1 to ${MAX_CAMPAIGN_TARGETS} targets`);
  } else if (fields.target_ids.some((id) => !findTarget(ctx.world, id))) {
    p.add('target_ids', 'names a target that does not exist');
  }
  if (fields.ends_at === null) p.add('ends_at', 'is required');
  else if (fields.ends_at <= fields.starts_at) p.add('ends_at', 'must be after starts_at');
  else if (fields.ends_at - fields.starts_at > 7 * DAY)
    p.add('ends_at', 'must be at most 7 days after starts_at');
  range(p, 'max_jobs', fields.max_jobs, 1, MAX_CAMPAIGN_JOBS);
  if (
    fields.incident_id !== null &&
    !ctx.world.incidents.some((entry) => entry.summary.id === fields.incident_id)
  ) {
    p.add('incident_id', 'names an incident that does not exist');
  }
}

function writeCampaign(ctx: Ctx, campaign: Campaign, fields: CampaignFields): void {
  campaign.name = fields.name;
  campaign.kind = fields.kind;
  campaign.incident_id = fields.incident_id;
  campaign.measurement_type = fields.measurement_type;
  campaign.params = fields.params;
  campaign.targets = fields.target_ids.map((id) => {
    const target = findTarget(ctx.world, id);
    return { id, name: target?.admin.name ?? id };
  });
  campaign.node_selector = fields.node_selector;
  campaign.starts_at = iso(fields.starts_at);
  campaign.ends_at = iso(fields.ends_at ?? fields.starts_at);
  campaign.max_jobs = fields.max_jobs;
  campaign.status = fields.status;
  campaign.updated_at = iso(ctx.now);
}

export function createCampaign(ctx: Ctx): Reply<Campaign> {
  const store = planning(ctx.world, ctx.now);
  const body = bodyObject(ctx);
  const p = new Problems();
  const fields: CampaignFields = {
    name: '',
    kind: 'manual',
    incident_id: null,
    measurement_type: '',
    params: {},
    target_ids: [],
    node_selector: {},
    starts_at: ctx.now,
    ends_at: null,
    max_jobs: 200,
    status: 'scheduled',
  };
  applyCampaign(body, fields, p, ctx.now);
  checkCampaign(ctx, fields, p);
  if (fields.ends_at !== null && fields.ends_at <= ctx.now)
    p.add('ends_at', 'must be in the future');
  p.throwIfAny('The campaign is not valid.');
  fields.status = fields.starts_at <= ctx.now ? 'running' : 'scheduled';
  const created: Campaign = {
    id: rngFor(ctx.world.seed, 'campaign-created', ctx.world.counter++).uuid(),
    name: '',
    kind: 'manual',
    status: 'scheduled',
    incident_id: null,
    measurement_type: '',
    params: {},
    targets: [],
    node_selector: {},
    starts_at: '',
    ends_at: '',
    max_jobs: 200,
    created_by: null,
    created_at: iso(ctx.now),
    updated_at: iso(ctx.now),
    live: { jobs: 0, by_status: {} },
  };
  writeCampaign(ctx, created, fields);
  store.campaigns.unshift(created);
  return { data: withLive(store, created) };
}

export function updateCampaign(ctx: Ctx): Reply<Campaign> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  const found = findCampaign(ctx, store);
  if (CAMPAIGN_FINAL.includes(found.status))
    throw conflict(`The campaign is ${found.status} and cannot change any more.`);
  const body = bodyObject(ctx);
  const p = new Problems();
  const fields: CampaignFields = {
    name: found.name,
    kind: found.kind,
    incident_id: found.incident_id,
    measurement_type: found.measurement_type,
    params: found.params,
    target_ids: found.targets.map((target) => target.id),
    node_selector: found.node_selector,
    starts_at: Date.parse(found.starts_at),
    ends_at: Date.parse(found.ends_at),
    max_jobs: found.max_jobs,
    status: found.status,
  };
  applyCampaign(body, fields, p, Date.parse(found.starts_at));
  if (fields.measurement_type !== found.measurement_type) {
    throw validation(
      [{ field: 'measurement_type', message: 'cannot change: create another campaign' }],
      'The measurement type of a campaign cannot change.',
    );
  }
  if (
    fields.status !== found.status &&
    !(CAMPAIGN_MOVES[fields.status] ?? []).includes(found.status)
  ) {
    throw validation(
      [
        {
          field: 'status',
          message:
            'can be set to paused (from scheduled or running), scheduled (from paused) or cancelled',
        },
      ],
      'The status cannot change this way.',
    );
  }
  if (found.status === 'running' && fields.starts_at !== Date.parse(found.starts_at)) {
    throw validation(
      [{ field: 'starts_at', message: 'cannot change once the campaign runs' }],
      'A running campaign has started.',
    );
  }
  checkCampaign(ctx, fields, p);
  p.throwIfAny('The campaign is not valid.');
  writeCampaign(ctx, found, fields);
  if (found.status === 'cancelled') {
    for (const job of store.jobs) {
      if (job.campaign?.id === found.id && (job.status === 'queued' || job.status === 'leased')) {
        job.status = 'cancelled';
        job.completed_at = iso(ctx.now);
        store.moving.delete(job.id);
      }
    }
  }
  return { data: withLive(store, found) };
}

export function deleteCampaign(ctx: Ctx): Reply<undefined> {
  const store = planning(ctx.world, ctx.now);
  advance(store, ctx.now);
  const found = findCampaign(ctx, store);
  if (found.status === 'running')
    throw conflict('The campaign is running. Pause or cancel it before deleting it.');
  store.campaigns.splice(store.campaigns.indexOf(found), 1);
  store.jobs = store.jobs.filter((job) => job.campaign?.id !== found.id);
  return { data: undefined };
}

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_PLANNING_ROUTES: [
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE',
  path: string,
  handler: Handler,
][] = [
  ['POST', '/plans', createPlan],
  ['PATCH', '/plans/:id', updatePlan],
  ['DELETE', '/plans/:id', deletePlan],
  ['GET', '/assignments', assignments],
  ['GET', '/jobs', jobs],
  ['POST', '/jobs', createJobs],
  ['POST', '/jobs/:id/cancel', cancelJob],
  ['GET', '/campaigns', campaigns],
  ['POST', '/campaigns', createCampaign],
  ['GET', '/campaigns/:id', campaign],
  ['PATCH', '/campaigns/:id', updateCampaign],
  ['DELETE', '/campaigns/:id', deleteCampaign],
];
