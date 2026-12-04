/** Handlers of the admin API (/api/admin/v1) apart from the community and the generic records. */

import { ApiError } from '../errors';
import type {
  AdminNode,
  AdminNodeDetail,
  AdminOverview,
  AdminTarget,
  CoverageReport,
  IncidentDetail,
  IncidentSummary,
  MeasurementPlan,
  MeasurementRow,
  MeasurementType,
  NetworkType,
  NodeAssignment,
  NodeEvent,
  NodeStatus,
  PlanSimulation,
  SchedulerBucket,
  SchedulerStatus,
  Series,
  Severity,
  SystemHealth,
  TargetCategory,
  TrustLevel,
} from '../types';
import type { BulkNodeResult, SavedView, SavedViewState, SearchResult } from '../types-additions';
import type { NodeActionResult, SchedulerRunStarted, TargetValidation } from '../types-ops';
import { derive } from './aggregates';
import { ADMIN_PAGES, AGENT_VERSIONS } from './catalog';
import { DEMO_LOGIN_EMAIL } from './contract';
import { countryByCode, distanceKm } from './geo';
import {
  bodyObject,
  conflict,
  invalid,
  notFound,
  param,
  stringField,
  validation,
  type Ctx,
  type Reply,
} from './http';
import { findIncident, incidentDetail, SEVERITY_RANK } from './incidents';
import { filterAndSort, listReply, oneOf, toCsv, type ListSpec } from './lists';
import { nodeMeasurements, recentMeasurements, windowMeasurements } from './measurements';
import type { DemoTarget, NodeClock, World } from './model';
import { documentData, NODE_GROUPS, recordRows } from './records';
import { clamp, DAY, HOUR, iso, MINUTE, noise, rngFor, round, type Rng } from './rng';
import {
  aggregateMeta,
  coverageReport,
  freshness,
  incidentList,
  openIncidents,
  overviewStats,
} from './routes-public';
import { nodeMetrics, parseRange } from './timeseries';
import { queueDiagnosticJob } from './ops-planning';
import { buildLive, emptyLive, isReporting, nextId, touch } from './world';

const MEASUREMENT_TYPES: readonly MeasurementType[] = [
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

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function strings(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((entry): entry is string => typeof entry === 'string')
    : [];
}

function numberField(
  body: Record<string, unknown>,
  field: string,
  fallback: number,
  min: number,
): number {
  const value = body[field];
  if (value === undefined || value === null) return fallback;
  if (typeof value !== 'number' || !Number.isFinite(value))
    throw invalid(field, 'A number is required.');
  if (value < min) throw invalid(field, `The value must be at least ${min}.`);
  return value;
}

// ---------------------------------------------------------------------------
// Nodes: list
// ---------------------------------------------------------------------------

const NODE_LIST: ListSpec<AdminNode> = {
  filters: {
    status: (node, values) => oneOf(node.status, values),
    health: (node, values) => oneOf(node.health, values),
    country: (node, values) => oneOf(node.country, values),
    asn: (node, values) => oneOf(node.asn, values),
    network_type: (node, values) => oneOf(node.network_type, values),
    ownership: (node, values) => oneOf(node.ownership, values),
    role: (node, values) => oneOf(node.role, values),
    trust_level: (node, values) => oneOf(node.trust_level, values),
    tag: (node, values) => node.tags.some((tag) => oneOf(tag, values)),
    version: (node, values) => oneOf(node.agent_version, values),
    group: (node, values) =>
      NODE_GROUPS.some(
        (group) => (oneOf(group.id, values) || oneOf(group.name, values)) && group.match(node),
      ),
    ipv6: (node, values) => values.includes(String(node.has_ipv6)),
  },
  search: (node) => [
    node.name,
    node.display_name,
    node.public_id,
    node.id,
    node.city,
    node.country,
    node.as_name,
    node.isp,
    node.asn === null ? null : `AS${node.asn}`,
    node.ipv4,
    node.ipv6,
    node.tags.join(' '),
  ],
  sort: {
    cpu_percent: (node) => node.live.cpu_percent,
    measurements_per_min: (node) => node.live.measurements_per_min,
    error_rate: (node) => node.live.error_rate,
    uptime_sec: (node) => node.live.uptime_sec,
    memory_rss_mb: (node) => node.live.memory_rss_mb,
    traffic_bytes_day: (node) => node.live.traffic_bytes_day,
    assignments: (node) => node.live.assignments,
  },
};

export function nodes(ctx: Ctx): Reply<AdminNode[]> {
  return {
    ...listReply(ctx.world.nodes, ctx.query, NODE_LIST),
    meta: { freshness: freshness(ctx) },
  };
}

export function nodesCsv(ctx: Ctx): string {
  return toCsv(filterAndSort(ctx.world.nodes, ctx.query, NODE_LIST), [
    ['name', (node) => node.name],
    ['display_name', (node) => node.display_name],
    ['id', (node) => node.id],
    ['status', (node) => node.status],
    ['health', (node) => node.health],
    ['ownership', (node) => node.ownership],
    ['role', (node) => node.role],
    ['trust_level', (node) => node.trust_level],
    ['trust_score', (node) => node.trust_score],
    ['country', (node) => node.country],
    ['city', (node) => node.city],
    ['network_type', (node) => node.network_type],
    ['asn', (node) => node.asn],
    ['as_name', (node) => node.as_name],
    ['has_ipv4', (node) => node.has_ipv4],
    ['has_ipv6', (node) => node.has_ipv6],
    ['agent_version', (node) => node.agent_version],
    ['profile', (node) => node.profile],
    ['tags', (node) => node.tags],
    ['registered_at', (node) => node.registered_at],
    ['last_heartbeat_at', (node) => node.last_heartbeat_at],
    ['uptime_sec', (node) => node.live.uptime_sec],
    ['measurements_per_min', (node) => node.live.measurements_per_min],
    ['error_rate', (node) => node.live.error_rate],
    ['cpu_percent', (node) => node.live.cpu_percent],
    ['memory_rss_mb', (node) => node.live.memory_rss_mb],
    ['traffic_bytes_day', (node) => node.live.traffic_bytes_day],
  ]);
}

// ---------------------------------------------------------------------------
// Nodes: detail
// ---------------------------------------------------------------------------

interface Found {
  node: AdminNode;
  index: number;
  clock: NodeClock;
}

function lookupNode(world: World, id: string): Found | null {
  const index = world.nodeIndex.get(id);
  if (index === undefined) return null;
  const node = world.nodes[index];
  const clock = world.clocks[index];
  return node && clock ? { node, index, clock } : null;
}

function findNode(ctx: Ctx): Found {
  const found = lookupNode(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('There is no node with this id.');
  return found;
}

function budgetPerMin(node: AdminNode): number {
  return node.role === 'anchor' ? 240 : node.profile === 'light' ? 12 : 60;
}

function timezoneFor(longitude: number | null): string {
  if (longitude === null) return 'Etc/UTC';
  const offset = Math.round(longitude / 15);
  // The signs of the Etc zones are reversed: Etc/GMT-2 is two hours ahead of UTC.
  return offset === 0 ? 'Etc/UTC' : `Etc/GMT${offset > 0 ? '-' : '+'}${Math.abs(offset)}`;
}

function fingerprint(rng: Rng): string {
  return `SHA256:${Array.from({ length: 16 }, () => rng.hex(2)).join(':')}`;
}

function policyTrace(world: World, now: number, node: AdminNode): AdminNodeDetail['policy_trace'] {
  const policies = recordRows(world, now, 'policies');
  const from = (
    index: number,
  ): { policy_id: string | null; policy_name: string; priority: number } => {
    const policy = policies[index];
    return {
      // The built-in default is no stored policy.
      policy_id: index === 0 || !policy ? null : policy.id,
      policy_name: String(policy?.name ?? 'Built-in default'),
      priority: Number(policy?.priority ?? 0),
    };
  };
  const anchor = node.role === 'anchor';
  const light = node.profile === 'light';
  const mobile = node.network_type === 'MOB';
  const reduced = node.trust_level === 'reduced';
  return [
    {
      setting: 'profile',
      value: anchor ? 'full' : node.profile,
      ...from(anchor ? 3 : light ? 1 : 0),
    },
    {
      setting: 'max_measurements_per_min',
      value: budgetPerMin(node),
      ...from(anchor ? 3 : light ? 1 : 0),
    },
    {
      setting: 'max_traffic_mb_day',
      value: mobile ? 200 : anchor ? 4000 : 1000,
      ...from(mobile ? 2 : anchor ? 3 : 0),
    },
    {
      setting: 'update_channel',
      value: node.agent_channel,
      ...from(node.agent_channel === 'beta' ? 4 : 0),
    },
    { setting: 'reference_targets', value: !reduced, ...from(reduced ? 5 : 0) },
    { setting: 'heartbeat_interval_sec', value: 45, ...from(0) },
  ];
}

function nodeDetail(world: World, found: Found, now: number): AdminNodeDetail {
  const { node } = found;
  const rng = rngFor(world.seed, 'node-detail', node.id);
  const latest = AGENT_VERSIONS[0]?.version ?? node.agent_version;
  const rawSockets = node.agent_runtime === 'binary' || rng.chance(0.8);
  const types: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'ntp'];
  if (rawSockets) types.push('traceroute');
  const budget = budgetPerMin(node);
  const ownLimit = node.ownership === 'community' && rng.chance(0.3);
  const localLimits = {
    max_measurements_per_min: ownLimit ? Math.round(budget / 2) : null,
    max_traffic_mb_day: ownLimit ? 500 : null,
    max_concurrency: node.profile === 'light' ? 4 : 16,
    quiet_hours: ownLimit && rng.chance(0.4) ? '23:00 to 06:00' : null,
  };
  const trace = policyTrace(world, now, node);
  const trafficPolicy = Number(
    trace.find((entry) => entry.setting === 'max_traffic_mb_day')?.value ?? 1000,
  );
  const reporting = isReporting(node.status);
  const planSerial = Math.floor(world.dayStart / (6 * HOUR));
  const base = node.trust_score / 100;
  const component = (): number => round(clamp(base + rng.normal(0, 0.07), 0, 1), 2);

  const identities: AdminNodeDetail['identities'] = [
    {
      id: rng.uuid(),
      fingerprint: fingerprint(rng),
      created_at: node.registered_at,
      last_used_at: node.last_heartbeat_at,
      revoked_at: node.status === 'revoked' ? node.last_heartbeat_at : null,
    },
  ];
  const registered = Date.parse(node.registered_at);
  const history: AdminNodeDetail['name_history'] = [];
  if (rng.chance(0.12) && world.dayStart - registered > 30 * DAY) {
    const changed = iso(registered + rng.int(2, 20) * DAY);
    const parts = node.name.split('-');
    history.push({
      name: [parts[0], parts[1], 'UNK', parts[3]].join('-'),
      valid_from: node.registered_at,
      valid_to: changed,
      reason: 'Registration',
    });
    history.push({
      name: node.name,
      valid_from: changed,
      valid_to: null,
      reason: 'The network type was classified.',
    });
  } else {
    history.push({
      name: node.name,
      valid_from: node.registered_at,
      valid_to: null,
      reason: 'Registration',
    });
  }

  return {
    ...node,
    capabilities: {
      measurement_types: types,
      raw_sockets: rawSockets,
      ipv4: node.has_ipv4,
      ipv6: node.has_ipv6,
      os: node.agent_os,
      arch: node.agent_arch,
      runtime: node.agent_runtime,
      max_concurrency: localLimits.max_concurrency,
    },
    local_limits: localLimits,
    effective_limits: {
      max_measurements_per_min: Math.min(budget, localLimits.max_measurements_per_min ?? budget),
      max_traffic_mb_day: Math.min(trafficPolicy, localLimits.max_traffic_mb_day ?? trafficPolicy),
      max_concurrency: localLimits.max_concurrency,
      quiet_hours: localLimits.quiet_hours,
    },
    missing_capabilities: rawSockets
      ? {}
      : {
          traceroute:
            'Raw sockets are not available. The container runs without the capability NET_RAW.',
        },
    prefix_v4: node.ipv4 ? `${node.ipv4.split('.').slice(0, 3).join('.')}.0/24` : null,
    prefix_v6: node.ipv6 ? `${node.ipv6.split(':').slice(0, 3).join(':')}::/48` : null,
    timezone: timezoneFor(node.longitude),
    geo_accuracy_km:
      node.latitude === null
        ? null
        : node.geo_source === 'operator'
          ? 1
          : node.geo_source === 'latency'
            ? rng.int(60, 300)
            : rng.int(5, 50),
    location_override: node.geo_source === 'operator',
    plan_version: `plan-${planSerial}`,
    plan_version_reported: `plan-${node.plan_in_sync ? planSerial : planSerial - 2}`,
    plan_generated_at: reporting ? iso(planSerial * 6 * HOUR + rng.int(0, 240) * 1000) : null,
    identities,
    name_history: history,
    groups: NODE_GROUPS.filter((group) => group.match(node)).map(({ id, name, source }) => ({
      id,
      name,
      source,
    })),
    policy_trace: trace,
    trust: {
      score: node.trust_score,
      level: node.trust_level,
      computed_at: node.trust_level === 'pending' ? null : iso(world.dayStart - 10 * MINUTE),
      components:
        node.trust_level === 'pending' || node.trust_level === 'revoked'
          ? {}
          : {
              result_agreement: component(),
              uptime: component(),
              clock_accuracy: component(),
              age: component(),
              identity_stability: component(),
            },
    },
    update: {
      installed: node.agent_version,
      available: node.agent_version === latest ? null : latest,
      channel: node.agent_channel,
      auto_update: rng.chance(0.85),
    },
  };
}

export function node(ctx: Ctx): Reply<AdminNodeDetail> {
  return {
    data: nodeDetail(ctx.world, findNode(ctx), ctx.now),
    meta: { freshness: freshness(ctx) },
  };
}

// ---------------------------------------------------------------------------
// Nodes: actions
// ---------------------------------------------------------------------------

function addEvent(
  world: World,
  node: AdminNode,
  now: number,
  kind: string,
  severity: NodeEvent['severity'],
  message: string,
  details: Record<string, unknown> = {},
): void {
  const list = world.nodeEvents.get(node.id) ?? [];
  list.unshift({
    id: nextId(world, 'evt'),
    at: iso(now),
    kind,
    severity,
    message,
    details,
    actor: DEMO_LOGIN_EMAIL,
  });
  world.nodeEvents.set(node.id, list);
}

function setStatus(
  world: World,
  found: Found,
  status: NodeStatus,
  reason: string,
  now: number,
): void {
  const { node, clock } = found;
  node.status = status;
  node.status_reason = reason;
  if (!isReporting(status)) {
    node.live = emptyLive();
    node.online_since = null;
    node.health = 'unknown';
    if (node.last_heartbeat_at === null) node.last_heartbeat_at = iso(now);
    return;
  }
  const measures = status === 'online' || status === 'degraded' || status === 'quarantined';
  const stale = clock.live.uptime_sec === null || clock.live.measurements_per_min === null;
  if (stale || (status === 'online' && (clock.live.error_rate ?? 0) > 0.1)) {
    clock.live = buildLive(rngFor(world.seed, 'live', node.id), 'online', node.profile);
  }
  node.live = measures
    ? { ...clock.live }
    : {
        ...clock.live,
        measurements_per_min: null,
        error_rate: null,
        traffic_bytes_day: null,
        queue_results: 0,
        assignments: 0,
      };
  node.last_heartbeat_at = iso(now);
  if (status === 'online') {
    node.health = 'ok';
    if (node.online_since === null) node.online_since = iso(now);
  }
}

function requiredReason(body: Record<string, unknown>): string {
  const reason = stringField(body, 'reason');
  if (reason === '') throw invalid('reason', 'Enter a reason.');
  if (reason.length > 280) throw invalid('reason', 'The reason has more than 280 characters.');
  return reason;
}

const ALWAYS_ALLOWED = new Set(['rename', 'set_tags']);

function applyAction(
  world: World,
  found: Found,
  body: Record<string, unknown>,
  now: number,
): NodeActionResult {
  const { node } = found;
  const action = stringField(body, 'action');
  if ((node.status === 'revoked' || node.status === 'retired') && !ALWAYS_ALLOWED.has(action)) {
    throw conflict(`The node is ${node.status}. Only its name and tags can still change.`);
  }

  switch (action) {
    case 'rename': {
      const name = stringField(body, 'display_name');
      if (name.length > 64) throw invalid('display_name', 'The name has more than 64 characters.');
      node.display_name = name;
      addEvent(
        world,
        node,
        now,
        'renamed',
        'info',
        name === '' ? 'Display name removed.' : `Display name changed to "${name}".`,
      );
      break;
    }
    case 'set_tags': {
      if (!Array.isArray(body.tags)) throw invalid('tags', 'A list of tags is required.');
      const tags = [...new Set(strings(body.tags).map((tag) => tag.trim().toLowerCase()))].filter(
        (tag) => tag !== '',
      );
      if (tags.length > 12) throw invalid('tags', 'A node has at most 12 tags.');
      if (tags.some((tag) => !/^[a-z0-9][a-z0-9_-]{0,31}$/.test(tag))) {
        throw invalid(
          'tags',
          'A tag has up to 32 lowercase letters, digits, hyphens or underscores.',
        );
      }
      node.tags = tags;
      addEvent(
        world,
        node,
        now,
        'tags_changed',
        'info',
        tags.length === 0 ? 'Tags removed.' : `Tags set: ${tags.join(', ')}.`,
      );
      break;
    }
    case 'pause': {
      if (node.paused) throw conflict('The node is already paused.');
      const reason = stringField(body, 'reason');
      if (reason.length > 200) throw invalid('reason', 'The reason has more than 200 characters.');
      node.paused = true;
      addEvent(
        world,
        node,
        now,
        'paused',
        'info',
        reason === '' ? 'Measurements paused.' : `Measurements paused: ${reason}`,
      );
      break;
    }
    case 'resume':
      if (!node.paused) throw conflict('The node is not paused.');
      node.paused = false;
      addEvent(world, node, now, 'resumed', 'info', 'Measurements resumed.');
      break;
    case 'maintenance': {
      if (typeof body.enabled !== 'boolean') throw invalid('enabled', 'true or false is required.');
      if (body.enabled) {
        if (node.status !== 'online' && node.status !== 'degraded') {
          throw conflict('Maintenance can start only on a node that is online or degraded.');
        }
        setStatus(world, found, 'maintenance', 'Maintenance was set by an operator.', now);
        addEvent(world, node, now, 'maintenance_started', 'info', 'Maintenance switched on.');
      } else {
        if (node.status !== 'maintenance') throw conflict('The node is not in maintenance.');
        setStatus(world, found, 'online', '', now);
        addEvent(world, node, now, 'maintenance_ended', 'info', 'Maintenance switched off.');
      }
      break;
    }
    case 'quarantine': {
      const reason = requiredReason(body);
      if (node.status === 'quarantined') throw conflict('The node is already quarantined.');
      setStatus(world, found, 'quarantined', reason, now);
      node.trust_level = 'quarantined';
      node.trust_score = Math.min(node.trust_score, 30);
      node.health = 'suspicious';
      addEvent(world, node, now, 'quarantined', 'critical', `Quarantined: ${reason}`);
      break;
    }
    case 'release_quarantine':
      if (node.status !== 'quarantined') throw conflict('The node is not quarantined.');
      setStatus(world, found, 'online', '', now);
      node.trust_level = 'reduced';
      node.trust_score = Math.max(node.trust_score, 50);
      addEvent(
        world,
        node,
        now,
        'quarantine_released',
        'info',
        'Quarantine lifted. Trust starts at the reduced level.',
      );
      break;
    case 'approve':
      if (node.status !== 'pending')
        throw conflict('Only a node that waits for approval can be approved.');
      setStatus(world, found, 'online', '', now);
      node.trust_level = 'reduced';
      node.trust_score = 60;
      addEvent(
        world,
        node,
        now,
        'approved',
        'info',
        'The node was approved. It receives its first plan with the next heartbeat.',
      );
      break;
    case 'revoke': {
      const reason = requiredReason(body);
      setStatus(world, found, 'revoked', `The identity was revoked: ${reason}`, now);
      node.trust_level = 'revoked';
      node.trust_score = 0;
      addEvent(world, node, now, 'revoked', 'critical', `Identity revoked: ${reason}`);
      break;
    }
    case 'retire':
      setStatus(world, found, 'retired', 'The node was retired by an operator.', now);
      addEvent(
        world,
        node,
        now,
        'retired',
        'info',
        'The node was retired. Its results stay in the archive.',
      );
      break;
    case 'refresh_plan':
      node.plan_in_sync = true;
      if (node.health === 'stale_config') node.health = 'ok';
      addEvent(world, node, now, 'plan_refreshed', 'info', 'A new plan was generated and signed.');
      break;
    case 'set_location': {
      const code = stringField(body, 'country').toUpperCase();
      const country = countryByCode(code);
      const errors: { field: string; message: string }[] = [];
      if (!country) errors.push({ field: 'country', message: 'The country code is not known.' });
      const { latitude, longitude } = body;
      if (typeof latitude !== 'number' || !(latitude >= -90 && latitude <= 90)) {
        errors.push({ field: 'latitude', message: 'The latitude lies between -90 and 90.' });
      }
      if (typeof longitude !== 'number' || !(longitude >= -180 && longitude <= 180)) {
        errors.push({ field: 'longitude', message: 'The longitude lies between -180 and 180.' });
      }
      if (errors.length > 0 || !country) throw validation(errors);
      const city = stringField(body, 'city');
      node.country = country.code;
      node.continent = country.continent;
      node.city = city;
      node.region_name = city === '' ? node.region_name : city;
      node.latitude = round(latitude as number, 4);
      node.longitude = round(longitude as number, 4);
      node.geo_source = 'operator';
      node.geo_confidence = 1;
      addEvent(
        world,
        node,
        now,
        'location_set',
        'info',
        `Location set by hand: ${city === '' ? country.name : `${city}, ${country.name}`}.`,
      );
      break;
    }
    case 'set_role': {
      if (body.role !== 'probe' && body.role !== 'anchor')
        throw invalid('role', 'The role is probe or anchor.');
      node.role = body.role;
      addEvent(world, node, now, 'role_changed', 'info', `Role set to ${body.role}.`);
      break;
    }
    case 'diagnostic': {
      const type = stringField(body, 'measurement_type') as MeasurementType;
      if (!MEASUREMENT_TYPES.includes(type))
        throw invalid('measurement_type', 'The measurement type is not known.');
      const target = world.targetById.get(stringField(body, 'target_id'));
      if (!target) throw invalid('target_id', 'There is no target with this id.');
      if (target.admin.status !== 'approved')
        throw conflict('Only approved targets can be measured.');
      if (node.live.measurements_per_min === null)
        throw conflict('The node does not measure at the moment.');
      const job = queueDiagnosticJob(world, now, node, target.admin, type);
      addEvent(
        world,
        node,
        now,
        'diagnostic_queued',
        'info',
        `Diagnostic ${type} to ${target.admin.name} queued.`,
        {
          measurement_type: type,
          target_id: target.admin.id,
          job_id: job.id,
        },
      );
      touch(world);
      return { node, job_id: job.id };
    }
    default:
      throw invalid(
        'action',
        action === '' ? 'An action is required.' : `The action "${action}" is not known.`,
      );
  }
  touch(world);
  return { node, job_id: null };
}

export function nodeAction(ctx: Ctx): Reply<NodeActionResult> {
  return { data: applyAction(ctx.world, findNode(ctx), bodyObject(ctx), ctx.now) };
}

/** Actions that work on one node at a time, as in the API. */
const SINGLE_ONLY = new Set(['rename', 'set_location', 'diagnostic']);

/** All nodes or none, like the transaction of the API: a node that cannot take the action fails the request. */
export function nodesBulk(ctx: Ctx): Reply<BulkNodeResult> {
  const { world } = ctx;
  const body = bodyObject(ctx);
  if (!Array.isArray(body.ids) || body.ids.length === 0 || body.ids.length > 500) {
    throw invalid('ids', 'A bulk action takes 1 to 500 nodes.');
  }
  const ids = [...new Set(strings(body.ids))];
  if (!isRecord(body.action)) throw invalid('action', 'An action is required.');
  const action = stringField(body.action, 'action');
  if (SINGLE_ONLY.has(action))
    throw invalid('action.action', `The action ${action} works on one node at a time.`);
  const found = ids.map((id) => {
    const entry = lookupNode(world, id);
    if (!entry) throw notFound(`There is no node with the id ${id}.`);
    return entry;
  });
  const before = found.map((entry) => ({
    node: structuredClone(entry.node),
    events: world.nodeEvents.get(entry.node.id)?.slice(),
  }));
  try {
    for (const entry of found) applyAction(world, entry, body.action, ctx.now);
  } catch (error) {
    found.forEach((entry, index) => {
      const saved = before[index];
      if (!saved) return;
      Object.assign(entry.node, saved.node);
      if (saved.events) world.nodeEvents.set(entry.node.id, saved.events);
      else world.nodeEvents.delete(entry.node.id);
    });
    touch(world);
    if (error instanceof ApiError && error.problem.code === 'conflict') {
      throw conflict(`${error.problem.detail ?? error.problem.title} No node was changed.`);
    }
    throw error;
  }
  return {
    data: {
      action: action as BulkNodeResult['action'],
      applied: found.length,
      node_ids: found.map((entry) => entry.node.id),
    },
  };
}

// ---------------------------------------------------------------------------
// Nodes: events, assignments, measurements, metrics
// ---------------------------------------------------------------------------

function pastEvents(world: World, node: AdminNode): NodeEvent[] {
  const rng = rngFor(world.seed, 'node-events', node.id);
  const registered = Date.parse(node.registered_at);
  const lastSeen = node.last_heartbeat_at
    ? Math.min(Date.parse(node.last_heartbeat_at), world.dayStart)
    : world.dayStart;
  const span = Math.max(HOUR, lastSeen - registered);
  const events: NodeEvent[] = [];
  const add = (
    at: number,
    kind: string,
    severity: NodeEvent['severity'],
    message: string,
    actor: string | null = null,
    details: Record<string, unknown> = {},
  ): void => {
    events.push({ id: `evt-${rng.hex(12)}`, at: iso(at), kind, severity, message, details, actor });
  };

  add(registered, 'registered', 'info', 'The node registered with an enrollment token.', null, {
    agent_version: AGENT_VERSIONS[AGENT_VERSIONS.length - 1]?.version ?? node.agent_version,
  });
  if (node.status !== 'pending') {
    const byRule = node.ownership === 'community';
    add(
      registered + Math.min(span / 2, rng.int(2, 2000) * MINUTE),
      'approved',
      'info',
      byRule ? 'Approved by rule: the enrollment token allows it.' : 'The node was approved.',
      byRule ? null : DEMO_LOGIN_EMAIL,
    );
    const outages = rng.int(1, 4);
    for (let i = 0; i < outages; i += 1) {
      const at = registered + span * rng.float(0.15, 0.95);
      const minutes = rng.int(4, 240);
      add(at, 'offline', 'warning', 'No heartbeat for 3 intervals.');
      add(
        Math.min(lastSeen, at + minutes * MINUTE),
        'online',
        'info',
        `Heartbeats arrive again after ${minutes} minutes.`,
      );
    }
    add(
      registered + span * rng.float(0.5, 0.98),
      'agent_updated',
      'info',
      `The agent updated to ${node.agent_version}.`,
      null,
      {
        agent_version: node.agent_version,
      },
    );
  }
  switch (node.status) {
    case 'offline':
      add(lastSeen + 3 * MINUTE, 'offline', 'warning', 'No heartbeat for 3 intervals.');
      break;
    case 'degraded':
      add(world.dayStart - rng.int(20, 600) * MINUTE, 'degraded', 'warning', node.status_reason);
      break;
    case 'quarantined':
      add(world.dayStart - rng.int(2, 90) * HOUR, 'quarantined', 'critical', node.status_reason);
      break;
    case 'revoked':
      add(lastSeen, 'revoked', 'critical', node.status_reason, DEMO_LOGIN_EMAIL);
      break;
    case 'retired':
      add(lastSeen, 'retired', 'info', node.status_reason);
      break;
    case 'maintenance':
      add(
        world.dayStart - rng.int(1, 30) * HOUR,
        'maintenance_started',
        'info',
        node.status_reason,
      );
      break;
    case 'updating':
      add(world.dayStart - rng.int(1, 9) * MINUTE, 'update_started', 'info', node.status_reason);
      break;
    default:
      break;
  }
  return events.sort((a, b) => (a.at < b.at ? 1 : a.at > b.at ? -1 : 0));
}

const EVENT_LIST: ListSpec<NodeEvent> = {
  filters: {
    kind: (item, values) => oneOf(item.kind, values),
    severity: (item, values) => oneOf(item.severity, values),
  },
  search: (item) => [item.kind, item.message, item.actor],
};

export function nodeEvents(ctx: Ctx): Reply<NodeEvent[]> {
  const { node } = findNode(ctx);
  const events = [...(ctx.world.nodeEvents.get(node.id) ?? []), ...pastEvents(ctx.world, node)];
  return listReply(events, ctx.query, EVENT_LIST);
}

function measuringTargets(world: World): DemoTarget[] {
  return world.targets.filter(
    (target) => target.admin.status === 'approved' && target.admin.enabled && target.nodes > 0,
  );
}

function planFor(world: World, target: DemoTarget): MeasurementPlan | undefined {
  const fits = (plan: MeasurementPlan): boolean =>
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

function buildAssignment(
  world: World,
  rng: Rng,
  node: AdminNode,
  target: DemoTarget,
  plan: Pick<
    MeasurementPlan,
    'id' | 'name' | 'measurement_type' | 'interval_sec' | 'bucket' | 'priority'
  >,
  now: number,
): NodeAssignment {
  const { admin } = target;
  const distance =
    admin.anycast ||
    admin.latitude === null ||
    admin.longitude === null ||
    node.latitude === null ||
    node.longitude === null
      ? null
      : Math.round(distanceKm(node.latitude, node.longitude, admin.latitude, admin.longitude));
  const near =
    distance === null ? rng.float(0.2, 0.4) : clamp(0.45 - distance / 20_000, 0.02, 0.45);
  const diversity = rng.float(0.1, 0.35);
  const share = rng.float(0.05, 0.2);
  const measures = node.live.measurements_per_min !== null;
  const failure = Math.min(
    0.9,
    (node.live.error_rate ?? 0.01) + (target.state === 'degraded' ? 0.08 : 0),
  );
  const success = !rng.chance(failure);
  return {
    id: `asg-${rng.hex(12)}`,
    target: { id: admin.id, name: admin.name, host: admin.host, category: admin.category },
    plan: { id: plan.id, name: plan.name },
    measurement_type: plan.measurement_type,
    ip_version:
      admin.ip_version !== 0 ? admin.ip_version : node.has_ipv6 && rng.chance(0.3) ? 6 : 4,
    interval_sec: plan.interval_sec,
    bucket: plan.bucket,
    priority: plan.priority,
    distance_km: distance,
    score: round(near + diversity + share, 2),
    reasons: [
      distance === null
        ? {
            code: 'anycast',
            text: 'The target is measured from every region.',
            weight: round(near, 2),
          }
        : {
            code: 'distance',
            text: `The node is ${distance} km from the target.`,
            weight: round(near, 2),
          },
      {
        code: 'asn_diversity',
        text:
          node.asn === null
            ? 'Adds a network to the nodes that measure this target.'
            : `Adds AS${node.asn} to the networks that measure this target.`,
        weight: round(diversity, 2),
      },
      {
        code: 'bucket_share',
        text: `Fits the share of the bucket "${plan.bucket}".`,
        weight: round(share, 2),
      },
    ],
    last_result: measures
      ? {
          at: iso(now - rng.int(3, plan.interval_sec) * 1000),
          success,
          latency_ms:
            success && target.latency !== null
              ? round(target.latency * rng.float(0.6, 1.9), 1)
              : null,
          error_class: success ? '' : 'timeout',
        }
      : null,
    success_rate_1h: measures ? round(clamp(1 - failure * rng.float(0.6, 1.3), 0, 1), 4) : null,
  };
}

const ASSIGNMENT_LIST: ListSpec<NodeAssignment> = {
  filters: {
    measurement_type: (item, values) => oneOf(item.measurement_type, values),
    bucket: (item, values) => oneOf(item.bucket, values),
    category: (item, values) => oneOf(item.target.category, values),
  },
  search: (item) => [item.target.name, item.target.host, item.plan.name],
  sort: { target: (item) => item.target.name, plan: (item) => item.plan.name },
};

export function nodeAssignments(ctx: Ctx): Reply<NodeAssignment[]> {
  const { node } = findNode(ctx);
  return listReply(assignmentsOfNode(ctx.world, node, ctx.now), ctx.query, ASSIGNMENT_LIST);
}

/** The assignments the scheduler holds for a node now. Empty while the emergency stop is active. */
export function assignmentsOfNode(world: World, node: AdminNode, now: number): NodeAssignment[] {
  // A plan with a distance limit hands a target only to nodes within reach.
  const pairs = measuringTargets(world).flatMap((target) => {
    const plan = planFor(world, target);
    if (!plan) return [];
    const { admin } = target;
    const limited =
      plan.max_distance_km !== null &&
      !admin.anycast &&
      admin.latitude !== null &&
      admin.longitude !== null &&
      node.latitude !== null &&
      node.longitude !== null &&
      distanceKm(node.latitude, node.longitude, admin.latitude, admin.longitude) >
        plan.max_distance_km;
    return limited ? [] : [{ target, plan }];
  });
  const rows: NodeAssignment[] = [];
  if (!world.scheduler.emergency_stop) {
    for (let i = 0; i < node.live.assignments && pairs.length > 0; i += 1) {
      const rng = rngFor(world.seed, `assignment:${node.id}`, i);
      const { target, plan } = rng.pick(pairs);
      rows.push(buildAssignment(world, rng, node, target, plan, now));
    }
  }
  return rows;
}

const MEASUREMENT_LIST: ListSpec<MeasurementRow> = {
  filters: {
    node: (item, values) => oneOf(item.node.id, values) || oneOf(item.node.name, values),
    target: (item, values) => oneOf(item.target.id, values) || oneOf(item.target.name, values),
    type: (item, values) => oneOf(item.type, values),
    success: (item, values) => values.includes(String(item.success)),
    ip_version: (item, values) => oneOf(item.ip_version, values),
    error_class: (item, values) => oneOf(item.error_class, values),
  },
  search: (item) => [item.node.name, item.target.name, item.type, item.error_class],
  sort: { node: (item) => item.node.name, target: (item) => item.target.name },
};

export function nodeMeasurementList(ctx: Ctx): Reply<MeasurementRow[]> {
  const { node } = findNode(ctx);
  return {
    ...listReply(nodeMeasurements(ctx.world, node, ctx.now), ctx.query, MEASUREMENT_LIST),
    meta: { freshness: freshness(ctx) },
  };
}

export function nodeMetricSeries(ctx: Ctx): Reply<Series[]> {
  const { node, clock } = findNode(ctx);
  const live = node.live.uptime_sec === null ? clock.live : node.live;
  return { data: nodeMetrics(ctx.world, node, live, parseRange(ctx.query, '24h'), ctx.now) };
}

const MAX_MEASUREMENT_WINDOW = 24 * HOUR;

export function measurements(ctx: Ctx): Reply<MeasurementRow[]> {
  const { world, now, query } = ctx;
  // The window of the server: ?to= (default now), ?from= (default one hour before to), at most 24 hours.
  const wantedTo = query.time('to');
  const to = wantedTo !== null && wantedTo < now ? wantedTo : now;
  const from = query.time('from') ?? to - HOUR;
  if (to - from <= 0) throw invalid('from', 'must be before to and not in the future');
  if (to - from > MAX_MEASUREMENT_WINDOW)
    throw invalid('from', 'the window may span at most 24 hours');

  // Results of one node come from its own history, so the filter finds more than the last minutes.
  const wanted = query.text('node');
  const single =
    wanted === null
      ? undefined
      : world.nodes.find((entry) => entry.id === wanted || entry.name === wanted);
  const rows = single
    ? nodeMeasurements(world, single, to, 200)
    : wantedTo === null && query.text('from') === null
      ? recentMeasurements(world, now, 400)
      : windowMeasurements(world, from, to, 400);
  const inWindow = rows.filter((row) => {
    const at = Date.parse(row.started_at);
    return at >= from && at < to;
  });
  const nodeOf = (row: MeasurementRow): AdminNode | undefined => {
    const index = world.nodeIndex.get(row.node.id);
    return index === undefined ? undefined : world.nodes[index];
  };
  const spec: ListSpec<MeasurementRow> = {
    ...MEASUREMENT_LIST,
    filters: {
      ...MEASUREMENT_LIST.filters,
      country: (item, values) => oneOf(nodeOf(item)?.country, values),
      asn: (item, values) => oneOf(nodeOf(item)?.asn, values),
    },
  };
  return { ...listReply(inWindow, query, spec), meta: { freshness: freshness(ctx) } };
}

export function coverage(ctx: Ctx): Reply<CoverageReport> {
  return { data: coverageReport(ctx.world), meta: aggregateMeta(ctx) };
}

// ---------------------------------------------------------------------------
// Plans
// ---------------------------------------------------------------------------

const TRUST_RANK: Record<TrustLevel, number> = {
  revoked: 0,
  quarantined: 1,
  pending: 1,
  reduced: 2,
  trusted: 3,
};

function planTargets(world: World, selector: MeasurementPlan['target_selector']): DemoTarget[] {
  const { categories, target_ids: ids, tags, countries } = selector;
  return world.targets.filter(
    ({ admin }) =>
      admin.status === 'approved' &&
      admin.enabled &&
      (!categories?.length || categories.includes(admin.category)) &&
      (!ids?.length || ids.includes(admin.id)) &&
      (!tags?.length || tags.some((tag) => admin.tags.includes(tag))) &&
      (!countries?.length || (admin.country !== null && countries.includes(admin.country))),
  );
}

function planNodes(
  world: World,
  selector: MeasurementPlan['node_selector'],
  ipVersions: (4 | 6)[],
): AdminNode[] {
  const {
    group_ids: groups,
    countries,
    network_types: types,
    min_trust: minTrust,
    require_ipv6: v6,
  } = selector;
  const wantedGroups = NODE_GROUPS.filter((group) => groups?.includes(group.id));
  const onlyV6 = v6 === true || (ipVersions.length === 1 && ipVersions[0] === 6);
  return world.nodes.filter(
    (entry) =>
      entry.live.measurements_per_min !== null &&
      entry.status !== 'quarantined' &&
      !entry.paused &&
      (!countries?.length || (entry.country !== null && countries.includes(entry.country))) &&
      (!types?.length || types.includes(entry.network_type)) &&
      (!minTrust || TRUST_RANK[entry.trust_level] >= TRUST_RANK[minTrust]) &&
      (!onlyV6 || entry.has_ipv6) &&
      (!groups?.length || wantedGroups.some((group) => group.match(entry))),
  );
}

export function planLive(world: World, plan: MeasurementPlan): MeasurementPlan['live'] {
  if (plan.status !== 'active')
    return { targets: 0, nodes: 0, assignments: 0, requests_per_min: 0 };
  const targets = planTargets(world, plan.target_selector).length;
  const assignments = targets * plan.nodes_per_target;
  return {
    targets,
    nodes: Math.min(derive(world).online, Math.round(assignments * 0.6)),
    assignments,
    requests_per_min: Math.round((assignments * 60) / plan.interval_sec),
  };
}

const PLAN_LIST: ListSpec<MeasurementPlan> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    measurement_type: (item, values) => oneOf(item.measurement_type, values),
    type: (item, values) => oneOf(item.measurement_type, values),
    bucket: (item, values) => oneOf(item.bucket, values),
    built_in: (item, values) => values.includes(String(item.built_in)),
  },
  search: (item) => [item.name, item.description, item.measurement_type],
  sort: {
    targets: (item) => item.live.targets,
    assignments: (item) => item.live.assignments,
    requests_per_min: (item) => item.live.requests_per_min,
  },
};

export function plans(ctx: Ctx): Reply<MeasurementPlan[]> {
  return listReply(ctx.world.plans, ctx.query, PLAN_LIST);
}

function findPlan(ctx: Ctx): MeasurementPlan {
  const found = ctx.world.plans.find((entry) => entry.id === param(ctx, 'id'));
  if (!found) throw notFound('There is no plan with this id.');
  return found;
}

export function plan(ctx: Ctx): Reply<MeasurementPlan> {
  return { data: findPlan(ctx) };
}

function setPlanStatus(ctx: Ctx, status: 'active' | 'paused'): Reply<MeasurementPlan> {
  const found = findPlan(ctx);
  if (found.status === 'archived') throw conflict('An archived plan cannot change its status.');
  if (found.status === status) throw conflict(`The plan is already ${status}.`);
  if (status === 'paused' && found.status !== 'active')
    throw conflict('Only an active plan can be paused.');
  found.status = status;
  found.updated_at = iso(ctx.now);
  found.live = planLive(ctx.world, found);
  return { data: found };
}

export const activatePlan = (ctx: Ctx): Reply<MeasurementPlan> => setPlanStatus(ctx, 'active');
export const pausePlan = (ctx: Ctx): Reply<MeasurementPlan> => setPlanStatus(ctx, 'paused');

const BYTES_PER_REQUEST: Record<MeasurementType, number> = {
  ping: 400,
  dns: 300,
  http: 6000,
  tcp: 300,
  tls: 5000,
  traceroute: 4000,
  ntp: 200,
  quic: 6000,
  throughput: 5_000_000,
};

export function simulatePlan(ctx: Ctx): Reply<PlanSimulation> {
  const { world, now } = ctx;
  const body = bodyObject(ctx);
  const type = (
    typeof body.measurement_type === 'string' ? body.measurement_type : 'ping'
  ) as MeasurementType;
  if (!MEASUREMENT_TYPES.includes(type))
    throw invalid('measurement_type', 'The measurement type is not known.');
  const interval = numberField(body, 'interval_sec', 300, 10);
  const perTarget = Math.floor(numberField(body, 'nodes_per_target', 20, 1));
  const minAsns = Math.floor(numberField(body, 'min_distinct_asns', 3, 1));
  const bucket = BUCKETS.find((entry) => entry === body.bucket) ?? 'regional';
  const rawTargets = isRecord(body.target_selector) ? body.target_selector : {};
  const rawNodes = isRecord(body.node_selector) ? body.node_selector : {};
  const versions = Array.isArray(body.ip_versions)
    ? body.ip_versions.filter((entry): entry is 4 | 6 => entry === 4 || entry === 6)
    : [4 as const, 6 as const];

  const targets = planTargets(world, {
    categories: strings(rawTargets.categories) as TargetCategory[],
    target_ids: strings(rawTargets.target_ids),
    tags: strings(rawTargets.tags),
    countries: strings(rawTargets.countries),
  });
  const candidates = planNodes(
    world,
    {
      group_ids: strings(rawNodes.group_ids),
      countries: strings(rawNodes.countries),
      network_types: strings(rawNodes.network_types) as NetworkType[],
      ...(typeof rawNodes.min_trust === 'string' && rawNodes.min_trust in TRUST_RANK
        ? { min_trust: rawNodes.min_trust as TrustLevel }
        : {}),
      require_ipv6: rawNodes.require_ipv6 === true,
    },
    versions,
  );

  const nodesEach = Math.min(perTarget, candidates.length);
  const assignments = targets.length * nodesEach;
  const perTargetRate = round((nodesEach * 60) / interval, 1);
  const used = Math.min(candidates.length, assignments);
  const perNodeRate = used === 0 ? 0 : (assignments / used) * (60 / interval);
  const requests = round((assignments * 60) / interval, 1);
  const simulated = {
    id: typeof body.id === 'string' ? body.id : 'simulation',
    name: stringField(body, 'name') || 'Simulated plan',
    measurement_type: type,
    interval_sec: interval,
    bucket,
    priority: Math.floor(numberField(body, 'priority', 5, 0)),
  };

  const warnings: string[] = [];
  if (targets.length === 0) warnings.push('No approved target matches the target selector.');
  if (candidates.length === 0) warnings.push('No measuring node matches the node selector.');
  if (candidates.length > 0 && candidates.length < perTarget) {
    warnings.push(
      `The plan asks for ${perTarget} nodes per target. ${candidates.length} nodes match the selector.`,
    );
  }
  const asns = new Set(candidates.map((entry) => entry.asn)).size;
  if (candidates.length > 0 && asns < minAsns) {
    warnings.push(
      `The plan asks for ${minAsns} networks per target. The matching nodes are in ${asns}.`,
    );
  }
  if (world.scheduler.emergency_stop)
    warnings.push('The emergency stop is active. No plan is handed to agents.');

  const sampleSize = Math.min(8, assignments);
  const sample: NodeAssignment[] = [];
  for (let i = 0; i < sampleSize; i += 1) {
    const target = targets[i % targets.length];
    const candidate = candidates[(i * 37) % candidates.length];
    if (target && candidate) {
      sample.push(
        buildAssignment(
          world,
          rngFor(world.seed, 'simulation', i),
          candidate,
          target,
          simulated,
          now,
        ),
      );
    }
  }

  return {
    data: {
      targets: targets.length,
      nodes: used,
      assignments,
      requests_per_min: requests,
      estimated_bytes_day: Math.round(requests * 1440 * BYTES_PER_REQUEST[type]),
      per_target_max_requests_per_min: perTargetRate,
      targets_over_budget: targets
        .filter(
          ({ admin }) => admin.live.requests_per_min + perTargetRate > admin.max_requests_per_min,
        )
        .map(({ admin }) => ({
          target_id: admin.id,
          name: admin.name,
          requested_per_min: round(admin.live.requests_per_min + perTargetRate, 1),
          budget_per_min: admin.max_requests_per_min,
        })),
      nodes_over_budget: candidates
        .slice(0, used)
        .filter(
          (entry) => (entry.live.measurements_per_min ?? 0) + perNodeRate > budgetPerMin(entry),
        )
        .slice(0, 20)
        .map((entry) => ({
          node_id: entry.id,
          name: entry.name,
          reason: `Would run ${Math.round((entry.live.measurements_per_min ?? 0) + perNodeRate)} measurements per minute. Its limit is ${budgetPerMin(entry)}.`,
        })),
      sample,
      warnings,
    },
  };
}

// ---------------------------------------------------------------------------
// Scheduler
// ---------------------------------------------------------------------------

const RUN_INTERVAL = 5 * MINUTE;

function activeAssignments(world: World): number {
  if (world.scheduler.emergency_stop) return 0;
  return world.plans.reduce((sum, entry) => sum + entry.live.assignments, 0);
}

function schedulerRuns(world: World, now: number): SchedulerStatus['last_runs'] {
  const derived = derive(world);
  const considered = derived.status.online + derived.status.degraded;
  const targets = measuringTargets(world).length;
  const stoppedAt = world.scheduler.stopped_at;
  const run = (
    startedAt: number,
    trigger: string,
    key: string,
  ): SchedulerStatus['last_runs'][number] => {
    const rng = rngFor(world.seed, 'scheduler-run', key);
    const stopped = stoppedAt !== null && startedAt >= stoppedAt;
    return {
      id: `run-${key}`,
      started_at: iso(startedAt),
      finished_at: iso(startedAt + (stopped ? 40 : rng.int(4, 19) * 1000)),
      trigger,
      status: stopped ? 'stopped' : 'ok',
      nodes_considered: stopped ? 0 : considered,
      targets_considered: stopped ? 0 : targets,
      assignments_total: stopped
        ? 0
        : world.plans.reduce((sum, entry) => sum + entry.live.assignments, 0),
      assignments_added: stopped ? 0 : rng.int(0, 40),
      assignments_removed: stopped ? 0 : rng.int(0, 40),
      rate_limited: stopped ? 0 : rng.int(0, 6),
    };
  };
  const last = Math.floor((now - 2000) / RUN_INTERVAL);
  const runs = Array.from({ length: 12 }, (_, index) =>
    run((last - index) * RUN_INTERVAL + 2000, 'interval', String(last - index)),
  );
  for (const at of world.scheduler.manual) runs.push(run(at, 'manual', `m${at}`));
  return runs
    .sort((a, b) => (a.started_at < b.started_at ? 1 : a.started_at > b.started_at ? -1 : 0))
    .slice(0, 12);
}

export function scheduler(ctx: Ctx): Reply<SchedulerStatus> {
  const { world, now } = ctx;
  const stopped = world.scheduler.emergency_stop;
  const byBucket: Record<SchedulerBucket, number> = {
    regional: 0,
    global_reference: 0,
    supra_regional: 0,
    diagnostic: 0,
    node_to_node: 0,
  };
  const byType: Partial<Record<MeasurementType, number>> = {};
  if (!stopped) {
    for (const entry of world.plans) {
      byBucket[entry.bucket] += entry.live.assignments;
      if (entry.live.assignments > 0) {
        byType[entry.measurement_type] =
          (byType[entry.measurement_type] ?? 0) + entry.live.assignments;
      }
    }
  }
  const busiest = stopped
    ? []
    : world.nodes
        .filter((entry) => entry.live.measurements_per_min !== null)
        .sort((a, b) => b.live.assignments - a.live.assignments)
        .slice(0, 20);
  return {
    data: {
      enabled: world.scheduler.enabled,
      emergency_stop: stopped,
      bucket_shares: {
        regional: 0.45,
        global_reference: 0.25,
        supra_regional: 0.2,
        diagnostic: 0.05,
        node_to_node: 0.05,
      },
      last_runs: schedulerRuns(world, now),
      assignments_by_bucket: byBucket,
      assignments_by_type: byType,
      node_load: busiest.map((entry) => ({
        node_id: entry.id,
        name: entry.name,
        assignments: entry.live.assignments,
        requests_per_min: entry.live.measurements_per_min ?? 0,
        budget_used: round((entry.live.measurements_per_min ?? 0) / budgetPerMin(entry), 2),
      })),
    },
  };
}

export function schedulerRun(ctx: Ctx): Reply<SchedulerRunStarted> {
  const state = ctx.world.scheduler;
  if (state.emergency_stop)
    throw conflict('The emergency stop is active. Resume the scheduler first.');
  state.manual.unshift(ctx.now);
  state.manual.length = Math.min(state.manual.length, 12);
  return { data: { run_id: `run-m${ctx.now}` } };
}

/** The reason of the last emergency stop, kept for the audit trail of the demo. */
export const emergencyReasons = new WeakMap<World, string>();

export function schedulerStop(ctx: Ctx): Reply<SchedulerStatus> {
  const reason = stringField(bodyObject(ctx), 'reason');
  if (reason.length < 3 || reason.length > 200) {
    throw validation(
      [{ field: 'reason', message: 'must have 3 to 200 characters' }],
      'An emergency stop needs a reason.',
    );
  }
  const state = ctx.world.scheduler;
  // A second stop is not refused: it reaches nodes that enrolled since.
  if (!state.emergency_stop) {
    state.emergency_stop = true;
    state.stopped_at = ctx.now;
  }
  emergencyReasons.set(ctx.world, reason);
  return scheduler(ctx);
}

export function schedulerResume(ctx: Ctx): Reply<SchedulerStatus> {
  const state = ctx.world.scheduler;
  if (!state.emergency_stop) throw conflict('The emergency stop is not active.');
  state.emergency_stop = false;
  state.stopped_at = null;
  emergencyReasons.delete(ctx.world);
  return scheduler(ctx);
}

// ---------------------------------------------------------------------------
// Targets
// ---------------------------------------------------------------------------

const TARGET_LIST: ListSpec<AdminTarget> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    category: (item, values) => oneOf(item.category, values),
    country: (item, values) => oneOf(item.country, values),
    validation_status: (item, values) => oneOf(item.validation_status, values),
    enabled: (item, values) => values.includes(String(item.enabled)),
    provider: (item, values) => oneOf(item.provider?.id, values),
    asn: (item, values) => oneOf(item.asn, values),
    protocol: (item, values) => item.protocols.some((protocol) => oneOf(protocol, values)),
    tag: (item, values) => item.tags.some((tag) => oneOf(tag, values)),
    source: (item, values) => oneOf(item.source?.id, values),
    scope: (item, values) => oneOf(item.scope, values),
    anchor: (item, values) => values.includes(String(item.is_anchor)),
  },
  search: (item) => [
    item.name,
    item.slug,
    item.host,
    item.provider?.name,
    item.asn === null ? null : `AS${item.asn}`,
    item.city,
  ],
  sort: {
    provider: (item) => item.provider?.name,
    nodes_assigned: (item) => item.live.nodes_assigned,
    requests_per_min: (item) => item.live.requests_per_min,
    success_rate_1h: (item) => item.live.success_rate_1h,
    median_latency_ms: (item) => item.live.median_latency_ms,
  },
  defaultSort: 'name',
};

export function targets(ctx: Ctx): Reply<AdminTarget[]> {
  return listReply(
    ctx.world.targets.map((target) => target.admin),
    ctx.query,
    TARGET_LIST,
  );
}

export function pendingTargets(ctx: Ctx): Reply<AdminTarget[]> {
  const pending = ctx.world.targets.filter((target) => target.admin.status === 'pending_review');
  return listReply(
    pending.map((target) => target.admin),
    ctx.query,
    { ...TARGET_LIST, defaultSort: 'created_at' },
  );
}

function findTarget(ctx: Ctx): DemoTarget {
  const id = param(ctx, 'id');
  const found = ctx.world.targetById.get(id) ?? ctx.world.targetBySlug.get(id);
  if (!found) throw notFound('There is no target with this id.');
  return found;
}

export function target(ctx: Ctx): Reply<AdminTarget> {
  return { data: findTarget(ctx).admin };
}

/** The review actions of the API: the status each one sets and the statuses it may start from. */
const REVIEW_ACTIONS: Record<
  string,
  { status: AdminTarget['status']; from: AdminTarget['status'][]; needsNote: boolean }
> = {
  approve: {
    status: 'approved',
    from: ['pending_review', 'rejected', 'disabled'],
    needsNote: false,
  },
  reject: { status: 'rejected', from: ['pending_review'], needsNote: true },
  disable: { status: 'disabled', from: ['pending_review', 'approved'], needsNote: true },
  opt_out: {
    status: 'opted_out',
    from: ['pending_review', 'approved', 'rejected', 'disabled'],
    needsNote: true,
  },
};

export const APPROVAL_BASES = [
  'public_service',
  'operator_documented',
  'own_infrastructure',
  'explicit_permission',
  'community_submitted',
];

/** Reviews written in this session, newest first, for the history of a target. */
export const targetReviews = new WeakMap<
  World,
  Map<string, { at: string; action: string; note: string; details: Record<string, unknown> }[]>
>();

export function recordReview(
  world: World,
  targetId: string,
  at: number,
  action: string,
  note: string,
  details: Record<string, unknown>,
): void {
  let byTarget = targetReviews.get(world);
  if (!byTarget) {
    byTarget = new Map();
    targetReviews.set(world, byTarget);
  }
  const list = byTarget.get(targetId) ?? [];
  list.unshift({ at: iso(at), action, note, details });
  byTarget.set(targetId, list);
}

export function reviewTarget(ctx: Ctx): Reply<AdminTarget> {
  const found = findTarget(ctx);
  const body = bodyObject(ctx);
  const action = stringField(body, 'action');
  const note = stringField(body, 'note');
  const basis = stringField(body, 'approval_basis');
  const act = REVIEW_ACTIONS[action];
  if (!act) throw invalid('action', 'must be one of: approve, reject, disable, opt_out');
  if (act.needsNote && note.length < 3) throw invalid('note', 'must have 3 to 500 characters');
  if (note.length > 500) throw invalid('note', 'must have 3 to 500 characters');
  if (basis !== '' && (action !== 'approve' || !APPROVAL_BASES.includes(basis))) {
    throw invalid(
      'approval_basis',
      `is set with an approval and must be one of: ${APPROVAL_BASES.join(', ')}`,
    );
  }
  const { admin } = found;
  if (!act.from.includes(admin.status)) {
    throw conflict(`A target with the status ${admin.status} cannot take the action ${action}.`);
  }
  const details: Record<string, unknown> = { status: { from: admin.status, to: act.status } };
  if (action === 'approve') {
    const next = basis || admin.approval_basis;
    if (next === '') throw invalid('approval_basis', 'is required to approve this target');
    if (admin.is_anchor && next !== 'own_infrastructure')
      throw invalid('approval_basis', 'must be own_infrastructure for an anchor');
    if (next !== admin.approval_basis)
      details.approval_basis = { from: admin.approval_basis, to: next };
    admin.approval_basis = next;
    admin.enabled = true;
    // An approved target has no results until the next scheduler run assigns nodes.
    found.state = 'insufficient_data';
  }
  admin.status = act.status;
  admin.updated_at = iso(ctx.now);
  recordReview(ctx.world, admin.id, ctx.now, act.status, note, details);
  for (const entry of ctx.world.plans) entry.live = planLive(ctx.world, entry);
  return { data: admin };
}

export function validateTarget(ctx: Ctx): Reply<TargetValidation> {
  const { admin } = findTarget(ctx);
  const result: TargetValidation = { checked_at: iso(ctx.now), status: 'ok', detail: '' };
  if (admin.status === 'opted_out') {
    result.status = 'failing';
    result.detail = 'The target is covered by an opt-out.';
  }
  admin.last_validated_at = result.checked_at;
  admin.validation_status = result.status as AdminTarget['validation_status'];
  admin.validation_detail = result.detail;
  admin.updated_at = iso(ctx.now);
  recordReview(ctx.world, admin.id, ctx.now, 'validated', result.detail, {
    validation_status: result.status,
  });
  return { data: result };
}

// ---------------------------------------------------------------------------
// Incidents
// ---------------------------------------------------------------------------

export function incidents(ctx: Ctx): Reply<IncidentSummary[]> {
  return incidentList(ctx, true);
}

export function incident(ctx: Ctx): Reply<IncidentDetail> {
  const found = findIncident(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('There is no incident with this id.');
  return { data: incidentDetail(ctx.world, found, ctx.now), meta: aggregateMeta(ctx) };
}

// ---------------------------------------------------------------------------
// Saved views
// ---------------------------------------------------------------------------

function viewState(value: unknown): SavedViewState {
  if (!isRecord(value)) throw invalid('state', 'The state of the view is required.');
  const state: SavedViewState = {};
  if (typeof value.q === 'string') state.q = value.q;
  if (typeof value.sort === 'string') state.sort = value.sort;
  if (typeof value.dense === 'boolean') state.dense = value.dense;
  if (Array.isArray(value.columns)) state.columns = strings(value.columns);
  if (isRecord(value.filters)) {
    state.filters = Object.fromEntries(
      Object.entries(value.filters).map(([key, entry]) => [key, strings(entry)]),
    );
  }
  return state;
}

function viewName(
  body: Record<string, unknown>,
  views: SavedView[],
  resource: string,
  self?: SavedView,
): string {
  const name = stringField(body, 'name');
  if (name === '') throw invalid('name', 'Enter a name.');
  if (name.length > 80) throw invalid('name', 'The name has more than 80 characters.');
  if (
    views.some(
      (view) =>
        view !== self &&
        view.resource === resource &&
        view.name.toLowerCase() === name.toLowerCase(),
    )
  ) {
    throw invalid('name', 'A view with this name exists.');
  }
  return name;
}

export function savedViews(ctx: Ctx): Reply<SavedView[]> {
  const resource = ctx.query.text('resource');
  return {
    data: ctx.world.savedViews.filter((view) => resource === null || view.resource === resource),
  };
}

export function createSavedView(ctx: Ctx): Reply<SavedView> {
  const { world } = ctx;
  const body = bodyObject(ctx);
  const resource = stringField(body, 'resource');
  if (!/^[a-z][a-z0-9/_-]{0,63}$/.test(resource))
    throw invalid('resource', 'Name the table the view belongs to.');
  const view: SavedView = {
    id: nextId(world, 'view'),
    resource,
    name: viewName(body, world.savedViews, resource),
    shared: body.shared === true,
    owner: { id: rngFor(world.seed, 'operator').uuid(), label: 'Demo Operator' },
    state: viewState(body.state),
    created_at: iso(ctx.now),
    updated_at: iso(ctx.now),
  };
  world.savedViews.push(view);
  return { data: view };
}

function findView(ctx: Ctx): SavedView {
  const found = ctx.world.savedViews.find((view) => view.id === param(ctx, 'id'));
  if (!found) throw notFound('There is no saved view with this id.');
  return found;
}

export function updateSavedView(ctx: Ctx): Reply<SavedView> {
  const view = findView(ctx);
  const body = bodyObject(ctx);
  if (body.name !== undefined)
    view.name = viewName(body, ctx.world.savedViews, view.resource, view);
  if (typeof body.shared === 'boolean') view.shared = body.shared;
  if (body.state !== undefined) view.state = viewState(body.state);
  view.updated_at = iso(ctx.now);
  return { data: view };
}

export function deleteSavedView(ctx: Ctx): Reply<undefined> {
  const view = findView(ctx);
  ctx.world.savedViews.splice(ctx.world.savedViews.indexOf(view), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

const PER_KIND = 6;

export function search(ctx: Ctx): Reply<SearchResult[]> {
  const { world } = ctx;
  const q = (ctx.query.text('q') ?? '').toLowerCase();
  if (q.length < 2) return { data: [] };
  const hit = (...values: (string | number | null | undefined)[]): boolean =>
    values.some(
      (value) => value !== null && value !== undefined && String(value).toLowerCase().includes(q),
    );
  const out: SearchResult[] = [];
  const take = <T>(
    items: readonly T[],
    test: (item: T) => boolean,
    map: (item: T) => SearchResult,
  ): void => {
    let found = 0;
    for (const item of items) {
      if (found >= PER_KIND) return;
      if (!test(item)) continue;
      out.push(map(item));
      found += 1;
    }
  };

  take(
    ADMIN_PAGES,
    (page) => hit(page.label),
    (page) => ({
      kind: 'page',
      id: page.href,
      label: page.label,
      detail: page.detail,
      href: page.href,
    }),
  );
  take(
    world.nodes,
    (entry) => hit(entry.name, entry.display_name, entry.public_id, entry.id),
    (entry) => ({
      kind: 'node',
      id: entry.id,
      label: entry.display_name === '' ? entry.name : `${entry.name} (${entry.display_name})`,
      detail:
        entry.asn === null ? entry.status : `${entry.status}, AS${entry.asn} ${entry.as_name}`,
      href: `/nodes/${entry.id}`,
    }),
  );
  take(
    world.targets,
    ({ admin }) => hit(admin.name, admin.slug, admin.host),
    ({ admin }) => ({
      kind: 'target',
      id: admin.id,
      label: admin.name,
      detail: admin.host,
      href: `/targets/${admin.id}`,
    }),
  );
  take(
    world.incidents,
    ({ summary }) => hit(summary.title, summary.public_id),
    ({ summary }) => ({
      kind: 'incident',
      id: summary.id,
      label: summary.title,
      detail: `${summary.public_id}, ${summary.status}`,
      href: `/incidents/${summary.public_id}`,
    }),
  );
  take(
    world.networks,
    (network) => hit(network.name, network.org_name, `AS${network.asn}`),
    (network) => ({
      kind: 'network',
      id: String(network.asn),
      label: network.name,
      detail: `AS${network.asn}, ${network.country}`,
      href: `/nodes?asn=${network.asn}`,
    }),
  );
  take(
    world.countries,
    (country) => hit(country.name) || country.code.toLowerCase() === q,
    (country) => ({
      kind: 'country',
      id: country.code,
      label: country.name,
      detail: `${country.code}, ${derive(world).perCountry.get(country.code)?.nodes ?? 0} nodes`,
      href: `/nodes?country=${country.code}`,
    }),
  );
  take(
    world.community.contributors,
    (contributor) =>
      hit(contributor.profile.handle, contributor.profile.display_name, contributor.email),
    (contributor) => ({
      kind: 'contributor',
      id: contributor.user_id,
      label: contributor.profile.display_name || (contributor.profile.handle ?? contributor.email),
      detail: contributor.profile.handle ?? contributor.email,
      href: `/community/contributors/${contributor.user_id}`,
    }),
  );
  return { data: out };
}

// ---------------------------------------------------------------------------
// Overview and system health
// ---------------------------------------------------------------------------

const DISCOVERY_DETAIL = 'The source "PeeringDB" answers with HTTP 429. The last 12 syncs failed.';

function alertLevel(severity: Severity): 'info' | 'warning' | 'critical' {
  if (SEVERITY_RANK[severity] >= SEVERITY_RANK.major) return 'critical';
  return SEVERITY_RANK[severity] >= SEVERITY_RANK.moderate ? 'warning' : 'info';
}

const LEVEL_RANK = { critical: 0, warning: 1, info: 2 };

function alerts(world: World): AdminOverview['alerts'] {
  const derived = derive(world);
  const out: AdminOverview['alerts'] = [];
  // A problem of the platform stands before an incident of the same level: it may explain the incident.
  if (world.scheduler.emergency_stop) {
    out.push({
      level: 'critical',
      scope: 'platform',
      title: 'The emergency stop is active',
      detail: 'Agents receive empty plans until the scheduler is resumed.',
      href: '/scheduler',
    });
  }
  for (const { summary } of openIncidents(world)) {
    out.push({
      level: alertLevel(summary.severity),
      scope: 'internet',
      title: summary.title,
      detail:
        summary.nodes_observing > 0
          ? `${summary.public_id}: ${summary.nodes_affected} of ${summary.nodes_observing} observing nodes are affected. Status: ${summary.status}.`
          : `${summary.public_id}: seen in routing data, no node measures it. Status: ${summary.status}.`,
      href: `/incidents/${summary.public_id}`,
    });
  }
  out.push({
    level: 'warning',
    scope: 'platform',
    title: 'Discovery source fails',
    detail: DISCOVERY_DETAIL,
    href: '/discovery',
  });
  const { quarantined, pending } = derived.status;
  if (quarantined > 0) {
    out.push({
      level: 'warning',
      scope: 'platform',
      title: `${quarantined} ${quarantined === 1 ? 'node is' : 'nodes are'} quarantined`,
      detail: 'Their results do not count until an operator decides.',
      href: '/nodes?status=quarantined',
    });
  }
  if (pending > 0) {
    out.push({
      level: 'info',
      scope: 'platform',
      title: `${pending} ${pending === 1 ? 'node waits' : 'nodes wait'} for approval`,
      detail: 'A pending node sends heartbeats and receives no plan.',
      href: '/nodes?status=pending',
    });
  }
  const review = world.targets.filter((entry) => entry.admin.status === 'pending_review').length;
  if (review > 0) {
    out.push({
      level: 'info',
      scope: 'platform',
      title: `${review} ${review === 1 ? 'target waits' : 'targets wait'} for review`,
      detail: 'Discovery found them. Nothing is measured before the review.',
      href: '/targets/pending',
    });
  }
  return out.sort((a, b) => LEVEL_RANK[a.level] - LEVEL_RANK[b.level]).slice(0, 7);
}

const numberOrNull = (value: unknown): number | null => (typeof value === 'number' ? value : null);

export function overview(ctx: Ctx): Reply<AdminOverview> {
  const { world, now } = ctx;
  const derived = derive(world);
  const stats = overviewStats(world, now);
  const pipeline = documentData(ctx, 'pipeline');
  const storage = documentData(ctx, 'storage');
  const runs = schedulerRuns(world, now);

  let rate = 0;
  let failed = 0;
  let traffic = 0;
  let trafficKnown = 0;
  for (const entry of world.nodes) {
    const perMin = entry.live.measurements_per_min;
    if (perMin !== null && entry.live.error_rate !== null) {
      rate += perMin;
      failed += perMin * entry.live.error_rate;
    }
    if (entry.live.traffic_bytes_day !== null) {
      traffic += entry.live.traffic_bytes_day;
      trafficKnown += 1;
    }
  }

  const bySeverity: Partial<Record<Severity, number>> = {};
  const open = openIncidents(world);
  for (const { summary } of open)
    bySeverity[summary.severity] = (bySeverity[summary.severity] ?? 0) + 1;

  const feeds: AdminOverview['feeds'] = recordRows(world, now, 'discovery/sources').map(
    (source) => ({
      id: source.id,
      name: String(source.name),
      health: String(source.status),
      last_success_at: typeof source.last_success_at === 'string' ? source.last_success_at : null,
    }),
  );
  feeds.push({
    id: 'routing-collectors',
    name: 'Route collectors',
    health: 'ok',
    last_success_at: iso(
      now - (3 + Math.floor(noise(world.seed, 'feed-routing', Math.floor(now / 5000)) * 20)) * 1000,
    ),
  });

  return {
    data: {
      nodes: {
        ...derived.status,
        total: derived.total,
        platform: derived.platform,
        community: derived.community,
        anchors: derived.anchors,
      },
      agent_versions: derived.versions,
      measurements: {
        per_sec: stats.measurements_per_sec,
        today: stats.measurements_today,
        failed_share_1h: rate > 0 ? round(failed / rate, 4) : null,
      },
      scheduler: {
        last_run_at: runs[0]?.started_at ?? null,
        last_run_status: runs[0]?.status ?? 'unknown',
        assignments_active: activeAssignments(world),
        jobs_queued: recordRows(world, now, 'jobs').filter((job) => job.status === 'queued').length,
        backlog: 0,
      },
      pipeline: {
        queue_depth: numberOrNull(pipeline.queue_depth),
        ingest_lag_sec: numberOrNull(pipeline.ingest_lag_sec),
        rejected_1h: numberOrNull(pipeline.rejected_last_hour) ?? 0,
        duplicates_1h: numberOrNull(pipeline.duplicates_last_hour) ?? 0,
      },
      storage: {
        postgres_bytes: numberOrNull(storage.postgres_bytes),
        clickhouse_bytes: numberOrNull(storage.clickhouse_bytes),
        clickhouse_rows: numberOrNull(storage.clickhouse_rows),
        compression_ratio: numberOrNull(storage.compression_ratio),
      },
      incidents: { open: open.length, by_severity: bySeverity },
      feeds,
      traffic: { estimated_bytes_day: trafficKnown > 0 ? traffic : null },
      coverage: {
        score: coverageReport(world).score,
        countries: derived.countriesCovered,
        asns: derived.asnsOnline,
      },
      alerts: alerts(world),
    },
    meta: { freshness: freshness(ctx) },
  };
}

export function health(ctx: Ctx): Reply<SystemHealth> {
  const { world, now } = ctx;
  const derived = derive(world);
  const slot = Math.floor(now / 15_000);
  const checkedAt = iso(slot * 15_000);
  const wobble = (key: string, low: number, high: number, digits = 0): number =>
    round(low + noise(world.seed, `health:${key}`, slot) * (high - low), digits);
  const pipeline = documentData(ctx, 'pipeline');
  const storage = documentData(ctx, 'storage');
  const runs = schedulerRuns(world, now);
  const lastRun = runs[0]
    ? Math.max(0, Math.round((now - Date.parse(runs[0].started_at)) / 1000))
    : null;
  const stopped = world.scheduler.emergency_stop;
  const ok = 'operational' as const;

  const components: SystemHealth['components'] = [
    {
      id: 'api',
      name: 'API',
      state: ok,
      detail: '',
      metrics: {
        requests_per_sec: wobble('api-rate', 180, 260),
        p95_ms: wobble('api-p95', 38, 71),
        error_share: wobble('api-errors', 0.0002, 0.0011, 4),
      },
      checked_at: checkedAt,
    },
    {
      id: 'scheduler',
      name: 'Scheduler',
      state: stopped ? 'degraded' : ok,
      detail: stopped ? 'The emergency stop is active. Agents receive empty plans.' : '',
      metrics: {
        last_run_sec_ago: lastRun,
        last_run_status: runs[0]?.status ?? null,
        assignments_active: activeAssignments(world),
      },
      checked_at: checkedAt,
    },
    {
      id: 'ingest',
      name: 'Ingestion',
      state: ok,
      detail: '',
      metrics: {
        results_per_sec: numberOrNull(pipeline.results_per_sec),
        lag_sec: numberOrNull(pipeline.ingest_lag_sec),
        queue_depth: numberOrNull(pipeline.queue_depth),
      },
      checked_at: checkedAt,
    },
    {
      id: 'intelligence',
      name: 'Incident detection',
      state: ok,
      detail: '',
      metrics: {
        open_incidents: openIncidents(world).length,
        anomalies_last_hour: 14,
        last_run_sec_ago: Math.floor((now % MINUTE) / 1000),
      },
      checked_at: checkedAt,
    },
    {
      id: 'routing',
      name: 'Routing collectors',
      state: ok,
      detail: '',
      metrics: {
        collectors_connected: 5,
        collectors_total: 5,
        updates_per_sec: wobble('routing-rate', 900, 1700),
      },
      checked_at: checkedAt,
    },
    {
      id: 'discovery',
      name: 'Discovery',
      state: 'degraded',
      detail: DISCOVERY_DETAIL,
      metrics: {
        sources_failing: 1,
        sources_total: 5,
        last_failure_at: iso(world.dayStart - HOUR),
      },
      checked_at: checkedAt,
    },
    {
      id: 'postgres',
      name: 'PostgreSQL',
      state: ok,
      detail: '',
      metrics: {
        connections_used: wobble('pg-connections', 22, 41),
        connections_max: 100,
        size_bytes: numberOrNull(storage.postgres_bytes),
      },
      checked_at: checkedAt,
    },
    {
      id: 'clickhouse',
      name: 'ClickHouse',
      state: ok,
      detail: '',
      metrics: {
        insert_rows_per_sec: Math.round(derived.perMin / 60),
        parts_active: wobble('ch-parts', 310, 380),
        size_bytes: numberOrNull(storage.clickhouse_bytes),
      },
      checked_at: checkedAt,
    },
    {
      id: 'nats',
      name: 'NATS JetStream',
      state: ok,
      detail: '',
      metrics: {
        streams: 5,
        consumers: 9,
        messages_pending: numberOrNull(pipeline.queue_depth),
        slow_consumers: 0,
      },
      checked_at: checkedAt,
    },
  ];

  return {
    data: {
      state: components.some((component) => component.state !== ok) ? 'degraded' : ok,
      components,
      version: '0.9.0',
      commit: rngFor(world.seed, 'commit').hex(10),
      started_at: iso(world.dayStart - 6 * DAY - 3 * HOUR - 12 * MINUTE),
    },
  };
}
