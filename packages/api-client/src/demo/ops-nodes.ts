/**
 * Demo handlers of the node area of the operations center: node groups, policies, enrollment
 * tokens, registrations, regions and networks. Shapes follow types-ops.ts, which is generated
 * from the server.
 */

import type { AdminNode, NodeStatus } from '../types';
import type {
  AdminNetworkSummary,
  EnrollmentToken,
  EnrollmentTokenCreated,
  NodeCommand,
  NodeGroup,
  NodeGroupPreview,
  NodePolicy,
  PendingAccount,
  PendingNode,
  RegionSummary,
  Registrations,
} from '../types-ops';
import {
  bodyObject,
  conflict,
  invalid,
  notFound,
  param,
  validation,
  type Ctx,
  type Handler,
  type Reply,
} from './http';
import { filterAndSort, listReply, oneOf, paginate, type ListSpec } from './lists';
import type { World } from './model';
import { NODE_GROUPS, recordRows } from './records';
import { freshness } from './routes-public';
import { DAY, iso, rngFor } from './rng';
import { nextId } from './world';

const NODE_STATUSES: NodeStatus[] = [
  'pending',
  'online',
  'degraded',
  'offline',
  'maintenance',
  'updating',
  'quarantined',
  'revoked',
  'retired',
];

// ---------------------------------------------------------------------------
// Rule trees of dynamic groups
// ---------------------------------------------------------------------------

/** One node of a rule tree: {all}, {any}, {not} or a leaf {field, op, value}. */
export interface RuleNode {
  all?: RuleNode[];
  any?: RuleNode[];
  not?: RuleNode;
  field?: string;
  op?: string;
  value?: unknown;
}

type FieldKind = 'text' | 'code' | 'enum' | 'int' | 'tags' | 'version' | 'bool';

interface RuleField {
  kind: FieldKind;
  ops: string[];
  enum?: string[];
  read: (node: AdminNode) => string | number | boolean | string[] | null;
}

const OPS_TEXT = ['eq', 'neq', 'in', 'not_in', 'contains', 'exists'];
const OPS_CODE = ['eq', 'neq', 'in', 'not_in', 'exists'];
const OPS_ENUM = ['eq', 'neq', 'in', 'not_in'];
const OPS_ORDERED = ['eq', 'neq', 'in', 'not_in', 'gte', 'lte', 'exists'];
const OPS_SET = ['contains', 'in', 'not_in', 'exists'];
const BASE_TYPES = ['ping', 'dns', 'http', 'tcp', 'tls', 'ntp'];

const RULE_FIELDS: Record<string, RuleField> = {
  country: { kind: 'code', ops: OPS_CODE, read: (node) => node.country },
  continent: {
    kind: 'enum',
    ops: OPS_CODE,
    enum: ['AF', 'AN', 'AS', 'EU', 'NA', 'OC', 'SA'],
    read: (node) => node.continent,
  },
  region: { kind: 'text', ops: OPS_TEXT, read: (node) => node.region_code },
  asn: { kind: 'int', ops: OPS_ORDERED, read: (node) => node.asn },
  isp: { kind: 'text', ops: OPS_TEXT, read: (node) => node.isp },
  tags: { kind: 'tags', ops: OPS_SET, read: (node) => node.tags },
  network_type: {
    kind: 'enum',
    ops: OPS_ENUM,
    enum: ['DC', 'RES', 'MOB', 'ENT', 'EDU', 'UNK'],
    read: (node) => node.network_type,
  },
  agent_version: { kind: 'version', ops: OPS_ORDERED, read: (node) => node.agent_version },
  capabilities: {
    kind: 'tags',
    ops: OPS_SET,
    // The demo knows the capabilities of the detail only, so the raw socket types follow the runtime.
    read: (node) => (node.agent_runtime === 'binary' ? [...BASE_TYPES, 'traceroute'] : BASE_TYPES),
  },
  ownership: {
    kind: 'enum',
    ops: OPS_ENUM,
    enum: ['platform', 'community', 'enterprise'],
    read: (node) => node.ownership,
  },
  owner: { kind: 'code', ops: OPS_CODE, read: (node) => node.owner?.id ?? null },
  trust_level: {
    kind: 'enum',
    ops: OPS_ENUM,
    enum: ['pending', 'trusted', 'reduced', 'quarantined', 'revoked'],
    read: (node) => node.trust_level,
  },
  role: { kind: 'enum', ops: OPS_ENUM, enum: ['probe', 'anchor'], read: (node) => node.role },
  profile: {
    kind: 'enum',
    ops: OPS_ENUM,
    enum: ['minimal', 'balanced', 'high_performance', 'anchor', 'custom'],
    read: (node) => node.profile,
  },
  has_ipv6: { kind: 'bool', ops: ['eq', 'neq'], read: (node) => node.has_ipv6 },
};

const MAX_DEPTH = 8;
const MAX_RULE_NODES = 100;

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function scalarOk(field: RuleField, value: unknown): boolean {
  switch (field.kind) {
    case 'int':
      return typeof value === 'number' && Number.isInteger(value);
    case 'bool':
      return typeof value === 'boolean';
    case 'enum':
      return (
        typeof value === 'string' &&
        (field.enum ?? []).some((entry) => entry.toLowerCase() === value.toLowerCase())
      );
    case 'code':
    case 'text':
    case 'tags':
    case 'version':
      return typeof value === 'string' && value.trim() !== '' && value.length <= 200;
  }
}

/** Checks a rule tree the way the server does and returns it unchanged. Throws a validation problem. */
export function checkRules(raw: unknown): RuleNode {
  let count = 0;
  const walk = (node: unknown, path: string, depth: number): void => {
    count += 1;
    if (count > MAX_RULE_NODES) throw invalid('rules', `has more than ${MAX_RULE_NODES} nodes`);
    if (depth > MAX_DEPTH) throw invalid(path, `is nested deeper than ${MAX_DEPTH} levels`);
    if (!isObject(node)) throw invalid(path, 'must be an object');
    const keys = ['all', 'any', 'not', 'field'].filter((key) => key in node);
    if (keys.length !== 1) throw invalid(path, 'must have exactly one of all, any, not or field');
    if ('all' in node || 'any' in node) {
      const key = 'all' in node ? 'all' : 'any';
      const list = node[key];
      if (!Array.isArray(list) || list.length === 0)
        throw invalid(`${path}.${key}`, 'must be a list with at least one rule');
      list.forEach((child, index) => walk(child, `${path}.${key}[${index}]`, depth + 1));
      return;
    }
    if ('not' in node) {
      walk(node.not, `${path}.not`, depth + 1);
      return;
    }
    const name = typeof node.field === 'string' ? node.field : '';
    const field = RULE_FIELDS[name];
    if (!field)
      throw invalid(
        `${path}.field`,
        `must be one of: ${Object.keys(RULE_FIELDS).sort().join(', ')}`,
      );
    const op = typeof node.op === 'string' ? node.op : '';
    if (!field.ops.includes(op))
      throw invalid(`${path}.op`, `must be one of: ${field.ops.join(', ')}`);
    const value = node.value;
    if (op === 'exists') {
      if (value !== undefined && typeof value !== 'boolean')
        throw invalid(`${path}.value`, 'must be true or false');
      return;
    }
    if (op === 'in' || op === 'not_in') {
      if (!Array.isArray(value) || value.length === 0 || value.length > 200) {
        throw invalid(`${path}.value`, 'must be a list of 1 to 200 values');
      }
      value.forEach((entry, index) => {
        if (!scalarOk(field, entry))
          throw invalid(`${path}.value[${index}]`, `is not a valid value for ${name}`);
      });
      return;
    }
    if (!scalarOk(field, value)) throw invalid(`${path}.value`, `is not a valid value for ${name}`);
  };
  if (raw === undefined || raw === null) throw invalid('rules', 'is required');
  walk(raw, 'rules', 1);
  return raw as RuleNode;
}

function compareVersions(a: string, b: string): number {
  const left = a
    .replace(/^v/, '')
    .split(/[.-]/)
    .map((part) => Number.parseInt(part, 10) || 0);
  const right = b
    .replace(/^v/, '')
    .split(/[.-]/)
    .map((part) => Number.parseInt(part, 10) || 0);
  for (let index = 0; index < Math.max(left.length, right.length); index += 1) {
    const diff = (left[index] ?? 0) - (right[index] ?? 0);
    if (diff !== 0) return diff;
  }
  return 0;
}

function same(field: RuleField, actual: string | number | boolean, wanted: unknown): boolean {
  if (field.kind === 'version') return compareVersions(String(actual), String(wanted)) === 0;
  if (typeof actual === 'string' && typeof wanted === 'string')
    return actual.toLowerCase() === wanted.toLowerCase();
  return actual === wanted;
}

/** True when the node matches the rule tree. Missing data matches neq and not_in only. */
export function matchRules(rule: RuleNode, node: AdminNode): boolean {
  if (rule.all) return rule.all.every((child) => matchRules(child, node));
  if (rule.any) return rule.any.some((child) => matchRules(child, node));
  if (rule.not) return !matchRules(rule.not, node);
  const field = RULE_FIELDS[rule.field ?? ''];
  if (!field) return false;
  const actual = field.read(node);
  const missing =
    actual === null || actual === '' || (Array.isArray(actual) && actual.length === 0);
  const values = Array.isArray(rule.value) ? (rule.value as unknown[]) : [rule.value];
  switch (rule.op) {
    case 'exists':
      return rule.value === false ? missing : !missing;
    case 'neq':
    case 'not_in':
      if (missing) return true;
      if (Array.isArray(actual))
        return !actual.some((entry) => values.some((value) => same(field, entry, value)));
      return !values.some((value) => same(field, actual, value));
    default:
      break;
  }
  if (missing) return false;
  if (Array.isArray(actual))
    return actual.some((entry) => values.some((value) => same(field, entry, value)));
  switch (rule.op) {
    case 'eq':
    case 'in':
      return values.some((value) => same(field, actual, value));
    case 'contains':
      return String(actual).toLowerCase().includes(String(rule.value).toLowerCase());
    case 'gte':
    case 'lte': {
      const diff =
        field.kind === 'version'
          ? compareVersions(String(actual), String(rule.value))
          : Number(actual) - Number(rule.value);
      return rule.op === 'gte' ? diff >= 0 : diff <= 0;
    }
    default:
      return false;
  }
}

// ---------------------------------------------------------------------------
// Node groups
// ---------------------------------------------------------------------------

interface DemoGroup {
  id: string;
  slug: string;
  name: string;
  description: string;
  kind: 'static' | 'dynamic';
  rules: RuleNode | null;
  /** Members of a static group. */
  nodeIds: Set<string>;
  created_at: string;
  updated_at: string;
}

/** The rule trees behind the seeded groups of records.ts. */
const SEED_RULES: Record<string, RuleNode> = {
  'grp-anchors': { field: 'role', op: 'eq', value: 'anchor' },
  'grp-residential': { field: 'network_type', op: 'eq', value: 'RES' },
  'grp-mobile': { field: 'network_type', op: 'eq', value: 'MOB' },
  'grp-ipv6': { field: 'has_ipv6', op: 'eq', value: true },
  'grp-platform': { field: 'ownership', op: 'eq', value: 'platform' },
  'grp-low-trust': { field: 'trust_level', op: 'eq', value: 'reduced' },
};

const SEED_DESCRIPTIONS: Record<string, string> = {
  'grp-anchors': 'Platform anchors in data centers. Reference points for every plan.',
  'grp-residential': 'Nodes on residential lines. They get the light profile.',
  'grp-mobile': 'Nodes in mobile networks, with a daily traffic limit.',
  'grp-ipv6': 'Nodes with working IPv6, for the IPv6 plans.',
  'grp-beta': 'Nodes that test agent releases before the stable channel.',
  'grp-platform': 'Nodes the platform runs itself.',
  'grp-low-trust': 'Nodes whose results the trust engine weighs less.',
};

interface NodeOps {
  groups: DemoGroup[];
  policies: DemoPolicy[];
  tokens: EnrollmentToken[];
}

interface DemoPolicy extends Omit<NodePolicy, 'group' | 'nodes'> {
  groupId: string | null;
}

const opsByWorld = new WeakMap<World, NodeOps>();

function slugOf(id: string): string {
  return id.replace(/^grp-/, '');
}

function seedGroups(world: World): DemoGroup[] {
  return NODE_GROUPS.map((group, index) => {
    const created = iso(world.dayStart - (index * 23 + 40) * DAY);
    const updated = iso(world.dayStart - (index * 9 + 4) * DAY);
    const rules = SEED_RULES[group.id] ?? null;
    return {
      id: group.id,
      slug: slugOf(group.id),
      name: group.name,
      description: SEED_DESCRIPTIONS[group.id] ?? '',
      kind: rules ? 'dynamic' : 'static',
      rules,
      nodeIds: new Set(rules ? [] : world.nodes.filter(group.match).map((node) => node.id)),
      created_at: created,
      updated_at: updated,
    };
  });
}

const SEED_POLICIES: { group: string; description: string; settings: Record<string, unknown> }[] = [
  {
    group: 'grp-residential',
    description: 'Fewer measurements on home lines.',
    settings: { profile: 'light', max_measurements_per_min: 12 },
  },
  {
    group: 'grp-mobile',
    description: 'Mobile data is paid for by the volunteer.',
    settings: { max_traffic_mb_day: 200 },
  },
  {
    group: 'grp-anchors',
    description: 'Anchors run every plan at full rate.',
    settings: { profile: 'full', max_measurements_per_min: 240, max_traffic_mb_day: 4000 },
  },
  {
    group: 'grp-beta',
    description: 'Updates from the beta channel.',
    settings: { update_channel: 'beta' },
  },
  {
    group: 'grp-low-trust',
    description: 'No reference targets until trust recovers.',
    settings: { reference_targets: false },
  },
];

function seedPolicies(world: World, now: number): DemoPolicy[] {
  // The first record is the built-in default, which the server does not store as a policy.
  const records = recordRows(world, now, 'policies').slice(1);
  return records.map((record, index) => {
    const seed = SEED_POLICIES[index];
    return {
      id: record.id,
      name: String(record.name),
      description: seed?.description ?? '',
      enabled: true,
      groupId: seed?.group ?? null,
      priority: Number(record.priority),
      settings: seed?.settings ?? {},
      created_at: iso(world.dayStart - (index * 31 + 60) * DAY),
      updated_at: String(record.updated_at),
    };
  });
}

const TOKEN_SEEDS: {
  label: string;
  ownership: string;
  anchor: boolean;
  tags: string[];
  auto: boolean;
}[] = [
  {
    label: 'Community sign-up',
    ownership: 'community',
    anchor: false,
    tags: ['community'],
    auto: false,
  },
  {
    label: 'Platform anchors 2026',
    ownership: 'platform',
    anchor: true,
    tags: ['anchor'],
    auto: true,
  },
  {
    label: 'University partners',
    ownership: 'enterprise',
    anchor: false,
    tags: ['edu'],
    auto: true,
  },
  {
    label: 'Hackathon Berlin',
    ownership: 'community',
    anchor: false,
    tags: ['event'],
    auto: false,
  },
  {
    label: 'Mobile probes pilot',
    ownership: 'platform',
    anchor: false,
    tags: ['mobile', 'pilot'],
    auto: true,
  },
];

function seedTokens(world: World, now: number): EnrollmentToken[] {
  const records = recordRows(world, now, 'enrollment-tokens');
  return records.map((record, index) => {
    const seed = TOKEN_SEEDS[index] ?? TOKEN_SEEDS[0]!;
    const maxUses = record.max_uses === null ? null : Number(record.max_uses);
    const revoked = record.status === 'revoked';
    return {
      id: record.id,
      label: seed.label,
      state: 'active',
      ownership: seed.ownership,
      owner: null,
      auto_approve: seed.auto,
      is_anchor: seed.anchor,
      default_tags: seed.tags,
      max_uses: maxUses,
      uses: maxUses === null ? Number(record.uses) : Math.min(Number(record.uses), maxUses),
      expires_at: record.expires_at === null ? null : String(record.expires_at),
      revoked_at: revoked ? iso(world.dayStart - 3 * DAY) : null,
      created_by: 'operator@demo.example',
      created_at: String(record.created_at),
    };
  });
}

function nodeOps(world: World, now: number): NodeOps {
  let ops = opsByWorld.get(world);
  if (!ops) {
    ops = {
      groups: seedGroups(world),
      policies: seedPolicies(world, now),
      tokens: seedTokens(world, now),
    };
    opsByWorld.set(world, ops);
  }
  return ops;
}

function groupMembers(world: World, group: DemoGroup): AdminNode[] {
  if (group.kind === 'dynamic' && group.rules) {
    const rules = group.rules;
    return world.nodes.filter((node) => matchRules(rules, node));
  }
  return world.nodes.filter((node) => group.nodeIds.has(node.id));
}

/** A node group as rollouts see it: its name and members, or null once it is deleted. */
export function demoGroupScope(
  world: World,
  now: number,
  id: string,
): { name: string; members: AdminNode[] } | null {
  const group = nodeOps(world, now).groups.find((entry) => entry.id === id);
  return group ? { name: group.name, members: groupMembers(world, group) } : null;
}

function toGroup(world: World, ops: NodeOps, group: DemoGroup): NodeGroup {
  return {
    id: group.id,
    slug: group.slug,
    name: group.name,
    description: group.description,
    kind: group.kind,
    rules: group.kind === 'dynamic' ? group.rules : null,
    members: groupMembers(world, group).length,
    policies: ops.policies.filter((policy) => policy.groupId === group.id).length,
    created_at: group.created_at,
    updated_at: group.updated_at,
  };
}

function findGroup(ctx: Ctx): DemoGroup {
  const id = param(ctx, 'id');
  const found = nodeOps(ctx.world, ctx.now).groups.find((group) => group.id === id);
  if (!found) throw notFound('Node group not found.');
  return found;
}

function textField(body: Record<string, unknown>, field: string, min: number, max: number): string {
  const value = body[field];
  if (value !== undefined && value !== null && typeof value !== 'string')
    throw invalid(field, 'must be text');
  const text = typeof value === 'string' ? value.trim() : '';
  if (text.length < min || text.length > max)
    throw invalid(field, `must have ${min} to ${max} characters`);
  return text;
}

const SLUG = /^[a-z0-9][a-z0-9-]{1,62}$/;

function nodeIdsField(world: World, value: unknown): Set<string> {
  if (value === undefined || value === null) return new Set();
  if (!Array.isArray(value) || value.some((entry) => typeof entry !== 'string'))
    throw invalid('node_ids', 'must contain node IDs');
  if (value.length > 5000) throw invalid('node_ids', 'at most 5000 nodes');
  const ids = new Set(value as string[]);
  const unknown = [...ids].filter((id) => !world.nodeIndex.has(id)).length;
  if (unknown > 0)
    throw validation(
      [{ field: 'node_ids', message: `${unknown} of the IDs are not nodes` }],
      'Some nodes do not exist.',
    );
  return ids;
}

const GROUP_LIST: ListSpec<NodeGroup> = {
  filters: { kind: (item, values) => oneOf(item.kind, values) },
  search: (item) => [item.name, item.slug, item.description],
  sortable: ['slug', 'name', 'kind', 'members', 'policies', 'created_at', 'updated_at'],
  defaultSort: 'slug',
};

function listGroups(ctx: Ctx): Reply<NodeGroup[]> {
  const ops = nodeOps(ctx.world, ctx.now);
  return listReply(
    ops.groups.map((group) => toGroup(ctx.world, ops, group)),
    ctx.query,
    GROUP_LIST,
  );
}

function getGroup(ctx: Ctx): Reply<NodeGroup> {
  return { data: toGroup(ctx.world, nodeOps(ctx.world, ctx.now), findGroup(ctx)) };
}

function createGroup(ctx: Ctx): Reply<NodeGroup> {
  const body = bodyObject(ctx);
  const ops = nodeOps(ctx.world, ctx.now);
  const slug = (typeof body.slug === 'string' ? body.slug : '').trim().toLowerCase();
  if (!SLUG.test(slug))
    throw invalid('slug', 'has 2 to 63 characters of a-z, 0-9 and -, and does not start with -');
  const name = textField(body, 'name', 1, 100);
  const description = textField(body, 'description', 0, 500);
  const kind = body.kind === undefined || body.kind === '' ? 'static' : body.kind;
  if (kind !== 'static' && kind !== 'dynamic') throw invalid('kind', 'must be static or dynamic');
  let rules: RuleNode | null = null;
  let nodeIds = new Set<string>();
  if (kind === 'dynamic') {
    if (Array.isArray(body.node_ids) && body.node_ids.length > 0)
      throw invalid('node_ids', 'must be empty for a dynamic group');
    rules = checkRules(body.rules);
  } else {
    if (body.rules !== undefined && body.rules !== null)
      throw invalid('rules', 'must be absent for a static group');
    nodeIds = nodeIdsField(ctx.world, body.node_ids);
  }
  if (ops.groups.some((group) => group.slug === slug))
    throw conflict(`A node group with the slug ${slug} exists already.`);
  const at = iso(ctx.now);
  const group: DemoGroup = {
    id: nextId(ctx.world, 'grp'),
    slug,
    name,
    description,
    kind,
    rules,
    nodeIds,
    created_at: at,
    updated_at: at,
  };
  ops.groups.push(group);
  return { data: toGroup(ctx.world, ops, group) };
}

function updateGroup(ctx: Ctx): Reply<NodeGroup> {
  const body = bodyObject(ctx);
  const ops = nodeOps(ctx.world, ctx.now);
  const group = findGroup(ctx);
  const next = { ...group };
  if (body.name !== undefined && body.name !== null) next.name = textField(body, 'name', 1, 100);
  if (body.description !== undefined && body.description !== null)
    next.description = textField(body, 'description', 0, 500);
  if (body.rules !== undefined && body.rules !== null) {
    if (group.kind !== 'dynamic') throw invalid('rules', 'can only be set on a dynamic group');
    next.rules = checkRules(body.rules);
  }
  if (body.node_ids !== undefined && body.node_ids !== null) {
    if (group.kind !== 'static') throw invalid('node_ids', 'can only be set on a static group');
    next.nodeIds = nodeIdsField(ctx.world, body.node_ids);
  }
  next.updated_at = iso(ctx.now);
  Object.assign(group, next);
  return { data: toGroup(ctx.world, ops, group) };
}

function deleteGroup(ctx: Ctx): Reply<undefined> {
  const ops = nodeOps(ctx.world, ctx.now);
  const group = findGroup(ctx);
  const bound = ops.policies.filter((policy) => policy.groupId === group.id).length;
  if (bound > 0) {
    throw conflict(
      `${bound} policies are bound to this group. Delete them or bind them to another group first.`,
    );
  }
  ops.groups.splice(ops.groups.indexOf(group), 1);
  return { data: undefined };
}

const MEMBER_LIST: ListSpec<AdminNode> = {
  filters: {
    status: (item, values) => oneOf(item.status, values),
    country: (item, values) => oneOf(item.country, values),
  },
  search: (item) => [item.name, item.display_name, item.city, item.as_name, item.asn],
  defaultSort: 'name',
};

function listMembers(ctx: Ctx): Reply<AdminNode[]> {
  return listReply(groupMembers(ctx.world, findGroup(ctx)), ctx.query, MEMBER_LIST);
}

const PREVIEW_SAMPLE = 20;

function previewGroup(ctx: Ctx): Reply<NodeGroupPreview> {
  const rules = checkRules(bodyObject(ctx).rules);
  const matched = ctx.world.nodes.filter((node) => matchRules(rules, node));
  return {
    data: {
      count: matched.length,
      sample: matched.slice(0, PREVIEW_SAMPLE).map((node) => ({
        id: node.id,
        name: node.name,
        status: node.status,
        country: node.country,
        asn: node.asn,
        network_type: node.network_type,
      })),
    },
  };
}

// ---------------------------------------------------------------------------
// Policies
// ---------------------------------------------------------------------------

function toPolicy(world: World, ops: NodeOps, policy: DemoPolicy): NodePolicy {
  const { groupId, ...rest } = policy;
  const group = groupId ? ops.groups.find((entry) => entry.id === groupId) : undefined;
  return {
    ...rest,
    group: group ? { id: group.id, name: group.name } : null,
    nodes: group ? groupMembers(world, group).length : world.nodes.length,
  };
}

function findPolicy(ctx: Ctx): DemoPolicy {
  const id = param(ctx, 'id');
  const found = nodeOps(ctx.world, ctx.now).policies.find((policy) => policy.id === id);
  if (!found) throw notFound('Node policy not found.');
  return found;
}

const SETTING_KEY = /^[a-z][a-z0-9_]{0,62}$/;

function settingsField(value: unknown): Record<string, unknown> {
  if (!isObject(value)) throw invalid('settings', 'must be a JSON object');
  const keys = Object.keys(value);
  if (keys.length > 50) throw invalid('settings', 'must have at most 50 keys');
  for (const key of keys) {
    if (!SETTING_KEY.test(key))
      throw invalid('settings', `the key ${key} must be lower snake case`);
    const entry = value[key];
    if (key.startsWith('max_') && (typeof entry !== 'number' || entry < 0)) {
      throw invalid(`settings.${key}`, 'must be a number that is not negative');
    }
  }
  return value;
}

function priorityField(value: unknown): number {
  if (typeof value !== 'number' || !Number.isInteger(value) || value < 0 || value > 1000) {
    throw invalid('priority', 'must be between 0 and 1000');
  }
  return value;
}

function groupIdField(ops: NodeOps, value: unknown): string | null {
  if (value === null || value === undefined || value === '') return null;
  if (typeof value !== 'string' || !ops.groups.some((group) => group.id === value)) {
    throw invalid('group_id', 'must be the UUID of a node group, or null for all nodes');
  }
  return value;
}

const POLICY_LIST: ListSpec<DemoPolicy> = {
  filters: {
    group: (item, values) => oneOf(item.groupId, values),
    enabled: (item, values) => oneOf(String(item.enabled), values),
  },
  search: (item) => [item.name],
  sortable: ['priority', 'name', 'group', 'enabled', 'created_at', 'updated_at'],
  defaultSort: '-priority',
};

function listPolicies(ctx: Ctx): Reply<NodePolicy[]> {
  const ops = nodeOps(ctx.world, ctx.now);
  const groupName = (policy: DemoPolicy) =>
    ops.groups.find((group) => group.id === policy.groupId)?.name ?? null;
  const reply = listReply(ops.policies, ctx.query, { ...POLICY_LIST, sort: { group: groupName } });
  return { ...reply, data: reply.data.map((policy) => toPolicy(ctx.world, ops, policy)) };
}

function getPolicy(ctx: Ctx): Reply<NodePolicy> {
  return { data: toPolicy(ctx.world, nodeOps(ctx.world, ctx.now), findPolicy(ctx)) };
}

function createPolicy(ctx: Ctx): Reply<NodePolicy> {
  const body = bodyObject(ctx);
  const ops = nodeOps(ctx.world, ctx.now);
  const name = textField(body, 'name', 1, 100);
  const description = textField(body, 'description', 0, 500);
  const groupId = groupIdField(ops, body.group_id);
  const priority =
    body.priority === undefined || body.priority === null ? 100 : priorityField(body.priority);
  const settings = settingsField(body.settings);
  if (body.enabled !== undefined && body.enabled !== null && typeof body.enabled !== 'boolean') {
    throw invalid('enabled', 'must be true or false');
  }
  const at = iso(ctx.now);
  const policy: DemoPolicy = {
    id: nextId(ctx.world, 'pol'),
    name,
    description,
    enabled: body.enabled !== false,
    groupId,
    priority,
    settings,
    created_at: at,
    updated_at: at,
  };
  ops.policies.push(policy);
  return { data: toPolicy(ctx.world, ops, policy) };
}

function updatePolicy(ctx: Ctx): Reply<NodePolicy> {
  const body = bodyObject(ctx);
  const ops = nodeOps(ctx.world, ctx.now);
  const policy = findPolicy(ctx);
  const next = { ...policy };
  if (body.name !== undefined && body.name !== null) next.name = textField(body, 'name', 1, 100);
  if (body.description !== undefined && body.description !== null)
    next.description = textField(body, 'description', 0, 500);
  if ('group_id' in body) next.groupId = groupIdField(ops, body.group_id);
  if (body.priority !== undefined && body.priority !== null)
    next.priority = priorityField(body.priority);
  if (body.enabled !== undefined && body.enabled !== null) {
    if (typeof body.enabled !== 'boolean') throw invalid('enabled', 'must be true or false');
    next.enabled = body.enabled;
  }
  if (body.settings !== undefined && body.settings !== null)
    next.settings = settingsField(body.settings);
  next.updated_at = iso(ctx.now);
  Object.assign(policy, next);
  return { data: toPolicy(ctx.world, ops, policy) };
}

function deletePolicy(ctx: Ctx): Reply<undefined> {
  const ops = nodeOps(ctx.world, ctx.now);
  const policy = findPolicy(ctx);
  ops.policies.splice(ops.policies.indexOf(policy), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Enrollment tokens
// ---------------------------------------------------------------------------

function tokenState(token: EnrollmentToken, now: number): string {
  if (token.revoked_at !== null) return 'revoked';
  if (token.expires_at !== null && Date.parse(token.expires_at) <= now) return 'expired';
  if (token.max_uses !== null && token.uses >= token.max_uses) return 'exhausted';
  return 'active';
}

function withState(token: EnrollmentToken, now: number): EnrollmentToken {
  return { ...token, state: tokenState(token, now) };
}

function listTokens(ctx: Ctx): Reply<EnrollmentToken[]> {
  const tokens = nodeOps(ctx.world, ctx.now).tokens.map((token) => withState(token, ctx.now));
  return listReply(tokens, ctx.query, TOKEN_LIST);
}

const TOKEN_LIST: ListSpec<EnrollmentToken> = {
  filters: { state: (item, values) => oneOf(item.state, values) },
  sortable: ['created_at', 'label', 'state', 'uses', 'expires_at'],
  defaultSort: '-created_at',
};

const OWNERSHIPS = ['platform', 'community', 'enterprise'];

function cleanTags(value: unknown): string[] {
  if (value === undefined || value === null) return [];
  if (!Array.isArray(value) || value.some((entry) => typeof entry !== 'string'))
    throw invalid('default_tags', 'must be a list of tags');
  const tags = [
    ...new Set(
      (value as string[]).map((tag) => tag.trim().toLowerCase()).filter((tag) => tag !== ''),
    ),
  ];
  if (tags.length > 20) throw invalid('default_tags', 'at most 20 tags');
  for (const tag of tags) {
    if (!/^[a-z0-9][a-z0-9_.:-]{0,39}$/.test(tag))
      throw invalid('default_tags', `the tag ${tag} is not valid`);
  }
  return tags;
}

function createToken(ctx: Ctx): Reply<EnrollmentTokenCreated> {
  const body = bodyObject(ctx);
  const ops = nodeOps(ctx.world, ctx.now);
  const label = textField(body, 'label', 1, 100);
  const ownership =
    body.ownership === undefined || body.ownership === '' ? 'platform' : body.ownership;
  if (typeof ownership !== 'string' || !OWNERSHIPS.includes(ownership)) {
    throw invalid('ownership', 'must be platform, community or enterprise');
  }
  if (body.is_anchor === true && ownership !== 'platform') {
    throw validation(
      [{ field: 'is_anchor', message: 'needs ownership platform' }],
      'Only platform nodes can be anchors.',
    );
  }
  const tags = cleanTags(body.default_tags);
  const maxUses = body.max_uses;
  if (
    maxUses !== undefined &&
    maxUses !== null &&
    (typeof maxUses !== 'number' || !Number.isInteger(maxUses) || maxUses < 1 || maxUses > 100_000)
  ) {
    throw invalid('max_uses', 'must be between 1 and 100000, or null for no limit');
  }
  let expires: string | null = null;
  if (body.expires_at !== undefined && body.expires_at !== null) {
    const at = typeof body.expires_at === 'string' ? Date.parse(body.expires_at) : Number.NaN;
    if (!Number.isFinite(at) || at <= ctx.now)
      throw invalid('expires_at', 'must be in the future, or null for no expiry');
    expires = iso(at);
  }
  const ownerId =
    typeof body.owner_user_id === 'string' && body.owner_user_id !== '' ? body.owner_user_id : null;
  const owner = ownerId ? ctx.world.community.byUserId.get(ownerId) : undefined;
  if (ownerId && !owner) throw invalid('owner_user_id', 'must be the UUID of a user');
  const id = nextId(ctx.world, 'enr');
  const token: EnrollmentToken = {
    id,
    label,
    state: 'active',
    ownership,
    owner: owner ? { id: owner.user_id, name: owner.email } : null,
    auto_approve: body.auto_approve !== false,
    is_anchor: body.is_anchor === true,
    default_tags: tags,
    max_uses: typeof maxUses === 'number' ? maxUses : null,
    uses: 0,
    expires_at: expires,
    revoked_at: null,
    created_by: 'operator@demo.example',
    created_at: iso(ctx.now),
  };
  ops.tokens.push(token);
  const secret = `npe_demo_${rngFor(ctx.world.seed, 'enrollment-secret', id).hex(32)}`;
  return { data: { ...withState(token, ctx.now), token: secret } };
}

function revokeToken(ctx: Ctx): Reply<undefined> {
  const id = param(ctx, 'id');
  const token = nodeOps(ctx.world, ctx.now).tokens.find((entry) => entry.id === id);
  if (!token) throw notFound('Enrollment token not found.');
  token.revoked_at ??= iso(ctx.now);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Registrations
// ---------------------------------------------------------------------------

const PENDING_ACCOUNTS: [name: string, handle: string][] = [
  ['Mara Lindholm', 'mara.lindholm'],
  ['Felix Odum', 'felix.odum'],
  ['Ines Carvalho', 'ines.carvalho'],
];

function pendingAccounts(world: World): PendingAccount[] {
  return PENDING_ACCOUNTS.map(([name, handle], index) => {
    const rng = rngFor(world.seed, 'pending-account', index);
    return {
      id: `usr-${rng.hex(12)}`,
      email: `${handle}@example.org`,
      display_name: name,
      created_at: iso(world.dayStart - rng.int(1, 20) * DAY - rng.int(0, 23) * 3_600_000),
    };
  });
}

function pendingNode(world: World, node: AdminNode, claimable: Set<number>): PendingNode {
  const owner = node.owner ? world.community.byUserId.get(node.owner.id) : undefined;
  const index = world.nodeIndex.get(node.id) ?? -1;
  return {
    id: node.id,
    name: node.name,
    display_name: node.display_name,
    ownership: node.ownership,
    country: node.country,
    city: node.city,
    asn: node.asn,
    as_name: node.as_name,
    network_type: node.network_type,
    agent_version: node.agent_version,
    registered_at: node.registered_at,
    enrollment_token_label:
      node.ownership === 'community'
        ? 'Community sign-up'
        : node.role === 'anchor'
          ? 'Platform anchors 2026'
          : null,
    owner_email: owner?.email ?? null,
    claim_state: claimable.has(index) ? 'open' : 'none',
  };
}

/** Sort whitelist of the pending nodes of GET /registrations (adminapi/manage/community.go). */
export const REGISTRATION_SORT = ['registered_at', 'name', 'country', 'asn', 'network_type', 'ownership', 'agent_version'];

const REGISTRATION_LIST: ListSpec<AdminNode> = { sortable: REGISTRATION_SORT, defaultSort: '-registered_at' };

function registrations(ctx: Ctx): Reply<Registrations> {
  const claimable = new Set(ctx.world.community.claimable);
  const pending = ctx.world.nodes.filter((node) => node.status === 'pending');
  const { data, page } = paginate(filterAndSort(pending, ctx.query, REGISTRATION_LIST), ctx.query);
  return {
    data: {
      nodes: data.map((node) => pendingNode(ctx.world, node, claimable)),
      accounts: ctx.query.text('cursor') ? [] : pendingAccounts(ctx.world),
    },
    page,
  };
}

// ---------------------------------------------------------------------------
// Regions and networks
// ---------------------------------------------------------------------------

function emptyStatus(): Record<string, number> {
  return Object.fromEntries(NODE_STATUSES.map((status) => [status, 0]));
}

const NAMES_PER_SUMMARY = 10;

interface Bucket {
  nodes: AdminNode[];
  asns: Set<number>;
}

function summarize(nodes: AdminNode[]): {
  status: Record<string, number>;
  asns: number;
  ipv6: number;
  names: string[];
} {
  const status = emptyStatus();
  const asns = new Set<number>();
  let ipv6 = 0;
  for (const node of nodes) {
    status[node.status] = (status[node.status] ?? 0) + 1;
    if (node.asn !== null) asns.add(node.asn);
    if (node.has_ipv6) ipv6 += 1;
  }
  const names = nodes
    .map((node) => node.name)
    .sort()
    .slice(0, NAMES_PER_SUMMARY);
  return { status, asns: asns.size, ipv6, names };
}

/** The server's place key: country, region and city joined below every printable character. */
function placeOf(row: RegionSummary): string {
  return `${row.country ?? ''}\u0001${row.region_code}\u0001${row.city}`;
}

const REGION_LIST: ListSpec<RegionSummary> = {
  // Without a known country the key is '' on the server: the smallest value, never "no data".
  sort: { country: (row) => row.country ?? '\u0000' },
  sortable: ['country', 'nodes', 'asns', 'ipv6_nodes'],
  defaultSort: 'country',
  tieBreak: (a, b) => {
    const left = placeOf(a);
    const right = placeOf(b);
    return left < right ? -1 : left > right ? 1 : 0;
  },
};

const NETWORK_LIST: ListSpec<AdminNetworkSummary> = {
  sortable: ['asn', 'name', 'nodes', 'countries', 'ipv6_nodes'],
  defaultSort: '-nodes',
  // The server breaks ties on the negated number: largest first lists equal sizes by ascending number.
  tieBreak: (a, b) => b.asn - a.asn,
};

function regions(ctx: Ctx): Reply<RegionSummary[]> {
  const level = ctx.query.text('level') ?? 'country';
  if (level !== 'country' && level !== 'region' && level !== 'city')
    throw invalid('level', 'must be one of: country, region, city');
  const countries = ctx.query.list('country')?.map((code) => code.toUpperCase()) ?? null;
  const buckets = new Map<
    string,
    Bucket & {
      country: string;
      region: string;
      regionName: string;
      city: string;
      continent: string | null;
    }
  >();
  for (const node of ctx.world.nodes) {
    const country = node.country ?? '';
    if (countries && !countries.includes(country)) continue;
    const region = level === 'country' ? '' : node.region_code;
    const city = level === 'city' ? node.city : '';
    const key = `${country}|${region}|${city}`;
    let bucket = buckets.get(key);
    if (!bucket) {
      bucket = {
        nodes: [],
        asns: new Set(),
        country,
        region,
        regionName: node.region_name,
        city,
        continent: node.continent,
      };
      buckets.set(key, bucket);
    }
    bucket.nodes.push(node);
  }
  const rows = [...buckets.values()].map((bucket): RegionSummary => {
    const summary = summarize(bucket.nodes);
    return {
      level,
      country: bucket.country === '' ? null : bucket.country,
      continent: bucket.continent,
      region_code: bucket.region,
      region_name: level === 'country' ? '' : bucket.regionName,
      city: bucket.city,
      nodes: bucket.nodes.length,
      asns: summary.asns,
      ipv6_nodes: summary.ipv6,
      node_names: summary.names,
      status: summary.status,
    };
  });
  return { ...listReply(rows, ctx.query, REGION_LIST), meta: { freshness: freshness(ctx) } };
}

function networks(ctx: Ctx): Reply<AdminNetworkSummary[]> {
  const countries = ctx.query.list('country')?.map((code) => code.toUpperCase()) ?? null;
  const perAsn = new Map<number, AdminNode[]>();
  for (const node of ctx.world.nodes) {
    if (node.asn === null) continue;
    if (countries && !countries.includes(node.country ?? '')) continue;
    const list = perAsn.get(node.asn) ?? [];
    list.push(node);
    perAsn.set(node.asn, list);
  }
  const rows = [...perAsn.entries()].map(([asn, nodes]): AdminNetworkSummary => {
    const summary = summarize(nodes);
    const name =
      nodes
        .map((node) => node.as_name)
        .sort()
        .pop() ?? '';
    return {
      asn,
      name,
      nodes: nodes.length,
      countries: new Set(nodes.map((node) => node.country).filter((country) => country !== null))
        .size,
      ipv6_nodes: summary.ipv6,
      node_names: summary.names,
      status: summary.status,
    };
  });
  return { ...listReply(rows, ctx.query, NETWORK_LIST), meta: { freshness: freshness(ctx) } };
}

// ---------------------------------------------------------------------------
// Commands queued for a node
// ---------------------------------------------------------------------------

/** Node events of this session that queue a command for the agent, by event kind. */
const COMMAND_OF_EVENT: Record<string, string> = {
  paused: 'pause',
  resumed: 'resume',
  plan_refreshed: 'refresh_plan',
  revoked: 'revoked',
};

function nodeCommands(ctx: Ctx): Reply<NodeCommand[]> {
  const index = ctx.world.nodeIndex.get(param(ctx, 'id'));
  const node = index === undefined ? undefined : ctx.world.nodes[index];
  if (!node) throw notFound('There is no node with this id.');
  // A command waits until the next heartbeat after it was queued.
  const fetched =
    node.last_heartbeat_at === null ? Number.NEGATIVE_INFINITY : Date.parse(node.last_heartbeat_at);
  const queued: { at: number; command: NodeCommand }[] = [];
  // The events are stored newest first; the queue is oldest first.
  for (const event of [...(ctx.world.nodeEvents.get(node.id) ?? [])].reverse()) {
    const type = COMMAND_OF_EVENT[event.kind];
    const at = Date.parse(event.at);
    if (!type || at < fetched) continue;
    const reason =
      event.kind === 'paused'
        ? event.message.replace(/^Measurements paused:?\s*/, '').replace(/\.$/, '')
        : '';
    queued.push({
      at,
      command: { id: rngFor(ctx.world.seed, 'command', event.id).uuid(), type, reason },
    });
  }
  const stop = ctx.world.scheduler;
  if (
    stop.emergency_stop &&
    stop.stopped_at !== null &&
    stop.stopped_at >= fetched &&
    node.status !== 'revoked' &&
    node.status !== 'retired'
  ) {
    queued.push({
      at: stop.stopped_at,
      command: {
        id: rngFor(ctx.world.seed, 'command', 'stop', stop.stopped_at).uuid(),
        type: 'emergency_stop',
        reason: '',
      },
    });
  }
  const data = queued.sort((a, b) => a.at - b.at).map((entry) => entry.command);
  return { data, page: { next_cursor: null, total: data.length, limit: 32 } };
}

/** Routes of this file, registered by index.ts before the generic record lists. Paths below /api/admin/v1. */
export const OPS_NODES_ROUTES: [
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE',
  path: string,
  handler: Handler,
][] = [
  ['GET', '/node-groups', listGroups],
  ['POST', '/node-groups', createGroup],
  ['POST', '/node-groups/preview', previewGroup],
  ['GET', '/node-groups/:id', getGroup],
  ['PATCH', '/node-groups/:id', updateGroup],
  ['DELETE', '/node-groups/:id', deleteGroup],
  ['GET', '/node-groups/:id/members', listMembers],
  ['GET', '/policies', listPolicies],
  ['POST', '/policies', createPolicy],
  ['GET', '/policies/:id', getPolicy],
  ['PATCH', '/policies/:id', updatePolicy],
  ['DELETE', '/policies/:id', deletePolicy],
  ['GET', '/enrollment-tokens', listTokens],
  ['POST', '/enrollment-tokens', createToken],
  ['DELETE', '/enrollment-tokens/:id', revokeToken],
  ['GET', '/registrations', registrations],
  ['GET', '/regions', regions],
  ['GET', '/networks', networks],
  ['GET', '/nodes/:id/commands', nodeCommands],
];
