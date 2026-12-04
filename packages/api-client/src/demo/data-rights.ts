/**
 * Demo handlers of the data rights (backend/internal/datarights, publicapi/account/delete.go and
 * erasures.go, adminapi/manage/datarights.go): the scheduled deletion of the own account and the
 * requests to delete stored measurements, of one node or about the targets of a blocklist entry.
 *
 * Nothing is deleted: the demo has no measurement store. A request advances with the clock of
 * the demo, pending for 20 seconds, then one table every 10 seconds, so the pages show every
 * state. The row counts are synthetic. The scheduled deletion lives in the memory of the world:
 * signing in again does not see it, the cancel link of the demo mail does.
 */

import type { AdminNode } from '../types';
import type {
  AccountDeletionOptions,
  AccountDeletionResult,
  DeletionStatus,
  MeasurementErasure,
  MeasurementErasureOrigin,
} from '../types-additions';
import { bodyObject, conflict, invalid, notFound, param, problem, stringField, validation, type Ctx, type DemoRoute, type Reply } from './http';
import { listReply, oneOf } from './lists';
import type { World } from './model';
import { blocklistCoverage } from './ops-targets';
import { DEMO_PASSKEY_DETAIL } from './passkeys';
import { DAY, HOUR, iso, MINUTE, rngFor, SECOND } from './rng';
import { retireMyNode } from './routes-community';
import { endWebSession } from './session';

const PUBLIC = '/api/v1';
const ADMIN = '/api/admin/v1';

/** NETPULSE_ACCOUNT_DELETION_GRACE_DAYS default of the server. */
export const DEMO_DELETION_GRACE_DAYS = 14;

/** datarights.NodeTables: every table with a node_id, in the order they are cleared. */
const NODE_TABLES = [
  'measurements',
  'traceroutes',
  'throughputs',
  'node_metrics',
  'agg_node_1h',
  'agg_node_target_1m',
  'agg_perspective_1m',
];
/** Tables with a target_id. */
const TARGET_TABLES = ['measurements', 'traceroutes', 'throughputs', 'agg_node_target_1m', 'agg_perspective_1m', 'agg_1m', 'agg_5m', 'agg_1h', 'agg_1d'];

const KINDS = ['node', 'network'];
const STATUSES = ['pending', 'running', 'done', 'failed'];

const PENDING_FOR = 20 * SECOND;
const PER_TABLE = 10 * SECOND;

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
/** auth.NewOneTimeCode: ten base32 letters, typed with or without the dash, in any case. */
const MAIL_CODE = /^[a-z2-7]{5}[\s-]?[a-z2-7]{5}$/i;
/** auth.NewToken: URL-safe base64. */
const LINK_TOKEN = /^[A-Za-z0-9_-]{20,}$/;

interface StoredErasure extends MeasurementErasure {
  /** The owner of the node when the request was made. null for a network. */
  owner_id: string | null;
  /** Rows the request deletes when it is done. */
  rows_total: number;
  /** A finished seed entry: its stored state is final. */
  settled: boolean;
}

interface DeletionRequest {
  requested_at: number;
  scheduled_at: number;
  erase: boolean;
}

interface RightsState {
  /** Newest first. */
  erasures: StoredErasure[];
  deletion: DeletionRequest | null;
  codeSent: boolean;
  counter: number;
}

const states = new WeakMap<World, RightsState>();

function stateOf(world: World): RightsState {
  let current = states.get(world);
  if (!current) {
    current = { erasures: seedErasures(world), deletion: null, codeSent: false, counter: 0 };
    states.set(world, current);
  }
  return current;
}

function seedErasures(world: World): StoredErasure[] {
  const out: StoredErasure[] = [];
  const me = world.community.me.user_id;
  const others = world.nodes.filter((node) => node.owner !== null && node.owner.id !== me);
  const retired = others.find((node) => node.status === 'retired') ?? others[0];
  const failing = others.find((node) => node !== retired && node.status !== 'retired');
  if (retired) {
    const created = world.dayStart - 9 * DAY - 3 * HOUR;
    out.push({
      ...base(world, `seed-${retired.id}`, created),
      kind: 'node',
      node_id: retired.id,
      origin: 'account_deletion',
      status: 'done',
      tables: [...NODE_TABLES],
      tables_done: [...NODE_TABLES],
      rows_deleted: 48213,
      rows_total: 48213,
      cutoff: null,
      attempts: 1,
      requested_by: null,
      started_at: iso(created + MINUTE),
      finished_at: iso(created + 6 * MINUTE),
      owner_id: retired.owner?.id ?? null,
      settled: true,
    });
  }
  if (failing) {
    const created = world.dayStart - 2 * DAY - 5 * HOUR;
    out.push({
      ...base(world, `seed-failed-${failing.id}`, created),
      kind: 'node',
      node_id: failing.id,
      origin: 'admin',
      status: 'failed',
      tables: [...NODE_TABLES],
      tables_done: NODE_TABLES.slice(0, 4),
      rows_deleted: 12640,
      rows_total: 12640,
      cutoff: iso(created),
      attempts: 12,
      last_error: 'agg_node_1h: mutation did not finish within 30m0s',
      requested_by: rngFor(world.seed, 'operator').uuid(),
      started_at: iso(created + MINUTE),
      finished_at: iso(created + 20 * HOUR),
      owner_id: failing.owner?.id ?? null,
      settled: true,
    });
  }
  return out.sort((a, b) => (a.created_at < b.created_at ? 1 : -1));
}

function base(world: World, what: string, created: number): StoredErasure {
  return {
    id: rngFor(world.seed, 'erasure', what).uuid(),
    kind: 'node',
    node_id: null,
    blocklist_id: null,
    scope_kind: '',
    scope_value: '',
    targets: 0,
    origin: 'owner',
    status: 'pending',
    tables: [],
    tables_done: [],
    rows_deleted: 0,
    cutoff: null,
    attempts: 0,
    last_error: '',
    requested_by: null,
    created_at: iso(created),
    started_at: null,
    finished_at: null,
    owner_id: null,
    rows_total: 0,
    settled: false,
  };
}

/** The request as it stands at the clock of the demo. */
function view(entry: StoredErasure, now: number): MeasurementErasure {
  const { owner_id: _owner, rows_total: _rows, settled: _settled, ...out } = entry;
  if (entry.settled) return out;
  const created = Date.parse(entry.created_at);
  const elapsed = now - created;
  if (elapsed < PENDING_FOR) return { ...out, status: 'pending', tables_done: [], rows_deleted: 0, started_at: null, finished_at: null };
  const done = Math.min(entry.tables.length, Math.floor((elapsed - PENDING_FOR) / PER_TABLE));
  const started = iso(created + PENDING_FOR);
  if (done < entry.tables.length) {
    return {
      ...out,
      status: 'running',
      attempts: 1,
      tables_done: entry.tables.slice(0, done),
      rows_deleted: Math.floor((entry.rows_total * done) / Math.max(1, entry.tables.length)),
      started_at: started,
      finished_at: null,
    };
  }
  return {
    ...out,
    status: 'done',
    attempts: 1,
    tables_done: [...entry.tables],
    rows_deleted: entry.rows_total,
    started_at: started,
    finished_at: iso(created + PENDING_FOR + entry.tables.length * PER_TABLE),
  };
}

function isOpen(entry: StoredErasure, now: number): boolean {
  const status = view(entry, now).status;
  return status === 'pending' || status === 'running';
}

/** For the owner: no error text and no staff member. */
function forOwner(entry: MeasurementErasure): MeasurementErasure {
  return { ...entry, last_error: '', requested_by: null };
}

function nextId(ctx: Ctx, s: RightsState, what: string): string {
  s.counter += 1;
  return rngFor(ctx.world.seed, `erasure-${what}`, s.counter).uuid();
}

function nodeById(world: World, id: string): AdminNode | undefined {
  return UUID.test(id) ? world.nodes.find((node) => node.id === id) : undefined;
}

/**
 * QueueNodeErasure: one open request per node. A new request for a node with an open one
 * returns that one. The cutoff is the time of the request while the node still measures.
 */
export function queueNodeErasure(
  ctx: Ctx,
  node: AdminNode,
  origin: MeasurementErasureOrigin,
  requestedBy: string | null,
): MeasurementErasure {
  const s = stateOf(ctx.world);
  const open = s.erasures.find((entry) => entry.kind === 'node' && entry.node_id === node.id && isOpen(entry, ctx.now));
  if (open) return view(open, ctx.now);
  const measuring = node.status !== 'retired' && node.status !== 'revoked';
  const rows = rngFor(ctx.world.seed, 'erasure-rows', node.id).int(2000, 90000);
  const entry: StoredErasure = {
    ...base(ctx.world, node.id, ctx.now),
    id: nextId(ctx, s, 'node'),
    kind: 'node',
    node_id: node.id,
    origin,
    tables: [...NODE_TABLES],
    cutoff: measuring ? iso(ctx.now) : null,
    requested_by: requestedBy,
    owner_id: node.owner?.id ?? null,
    rows_total: rows,
  };
  s.erasures.unshift(entry);
  return view(entry, ctx.now);
}

// ---------------------------------------------------------------------------
// Website: the own account
// ---------------------------------------------------------------------------

function myNodes(world: World): AdminNode[] {
  const me = world.community.me.user_id;
  return world.nodes.filter((node) => node.owner?.id === me);
}

function measuring(node: AdminNode): boolean {
  return node.status !== 'retired' && node.status !== 'revoked';
}

function deletionOptions(ctx: Ctx): Reply<AccountDeletionOptions> {
  const nodes = myNodes(ctx.world);
  return {
    data: {
      allowed: true,
      grace_days: DEMO_DELETION_GRACE_DAYS,
      has_password: true,
      active_nodes: nodes.filter(measuring).length,
      owned_nodes: nodes.length,
    },
  };
}

function deletionCode(ctx: Ctx): Reply<DeletionStatus> {
  stateOf(ctx.world).codeSent = true;
  return { data: { status: 'code_sent' } };
}

/** CheckStepUp: passkey, then mail code, then password. */
function checkProof(s: RightsState, body: Record<string, unknown>): void {
  if (body.credential !== undefined && body.credential !== null) {
    throw problem(503, 'unavailable', 'Unavailable', DEMO_PASSKEY_DETAIL);
  }
  const code = stringField(body, 'code');
  if (code !== '') {
    if (!s.codeSent || !MAIL_CODE.test(code)) {
      throw validation([{ field: 'code', message: 'is wrong, expired or was already used' }], 'The code is not valid.');
    }
    s.codeSent = false;
    return;
  }
  const password = typeof body.password === 'string' ? body.password : '';
  if (password === '') {
    throw validation([{ field: 'password', message: 'is required' }], 'Confirm with your password, a passkey or a code sent by mail.');
  }
  if (password.length < 8) throw validation([{ field: 'password', message: 'does not match' }], 'The password is wrong.');
}

function deleteAccount(ctx: Ctx): Reply<AccountDeletionResult> {
  const s = stateOf(ctx.world);
  const body = bodyObject(ctx);
  checkProof(s, body);
  const erase = body.erase_measurements === true;
  const nodes = myNodes(ctx.world);
  endWebSession(ctx.options);
  if (body.immediately === true) {
    s.deletion = null;
    const erasures = erase ? nodes.map((node) => queueNodeErasure(ctx, node, 'account_deletion', null)).length : 0;
    return { data: { status: 'deleted', scheduled_at: null, nodes_paused: 0, measurement_erasures: erasures } };
  }
  const scheduled = s.deletion?.scheduled_at ?? ctx.now + DEMO_DELETION_GRACE_DAYS * DAY;
  s.deletion = { requested_at: s.deletion?.requested_at ?? ctx.now, scheduled_at: scheduled, erase };
  return {
    data: {
      status: 'scheduled',
      scheduled_at: iso(scheduled),
      nodes_paused: nodes.filter(measuring).length,
      measurement_erasures: 0,
    },
  };
}

/** The link of the confirmation mail. Without a scheduled deletion every token is refused. */
function cancelDeletion(ctx: Ctx): Reply<DeletionStatus> {
  const s = stateOf(ctx.world);
  const token = stringField(bodyObject(ctx), 'token');
  if (token === '') throw invalid('token', 'is required');
  if (!LINK_TOKEN.test(token) || s.deletion === null) {
    throw validation([{ field: 'token', message: 'is not valid or was already used' }], 'The link is not valid or was already used.');
  }
  s.deletion = null;
  return { data: { status: 'cancelled' } };
}

function myErasures(ctx: Ctx): Reply<MeasurementErasure[]> {
  const me = ctx.world.community.me.user_id;
  const s = stateOf(ctx.world);
  return { data: s.erasures.filter((entry) => entry.owner_id === me).map((entry) => forOwner(view(entry, ctx.now))) };
}

/** Retired nodes stay owned and can still be erased. Foreign and unknown nodes are the same 404. */
function eraseMyNode(ctx: Ctx): Reply<MeasurementErasure> {
  const node = nodeById(ctx.world, param(ctx, 'id'));
  if (!node || node.owner?.id !== ctx.world.community.me.user_id) throw notFound('Node not found.');
  return { data: forOwner(queueNodeErasure(ctx, node, 'owner', null)) };
}

/** DELETE /me/contributor/nodes/{id}: with ?erase_measurements=true the erasure is queued as well. */
function retireMyNodeWithErasure(ctx: Ctx): Reply<undefined> {
  const erase = ctx.query.bool('erase_measurements') === true;
  const reply = retireMyNode(ctx);
  if (erase) {
    const node = nodeById(ctx.world, param(ctx, 'id'));
    if (node) queueNodeErasure(ctx, node, 'owner', null);
  }
  return reply;
}

// ---------------------------------------------------------------------------
// Operations center
// ---------------------------------------------------------------------------

function listErasures(ctx: Ctx): Reply<MeasurementErasure[]> {
  const kind = ctx.query.text('kind');
  if (kind !== null && !KINDS.includes(kind)) throw invalid('kind', `must be one of: ${KINDS.join(', ')}`);
  const statuses = ctx.query.list('status');
  if (statuses?.some((status) => !STATUSES.includes(status))) {
    throw invalid('status', `must be one of: ${STATUSES.join(', ')}`);
  }
  const nodeId = ctx.query.text('node');
  if (nodeId !== null && !UUID.test(nodeId)) throw invalid('node', 'must be a UUID');
  const rows = stateOf(ctx.world).erasures.map((entry) => view(entry, ctx.now));
  return listReply(rows, ctx.query, {
    filters: {
      kind: (entry, values) => oneOf(entry.kind, values),
      status: (entry, values) => oneOf(entry.status, values),
      node: (entry, values) => oneOf(entry.node_id, values),
    },
  });
}

function getErasure(ctx: Ctx): Reply<MeasurementErasure> {
  const id = param(ctx, 'id');
  const entry = stateOf(ctx.world).erasures.find((candidate) => candidate.id === id);
  if (!entry) throw notFound('Erasure not found.');
  return { data: view(entry, ctx.now) };
}

function eraseNode(ctx: Ctx): Reply<MeasurementErasure> {
  const node = nodeById(ctx.world, param(ctx, 'id'));
  if (!node) throw notFound('Node not found.');
  return { data: queueNodeErasure(ctx, node, 'admin', rngFor(ctx.world.seed, 'operator').uuid()) };
}

/**
 * QueueNetworkErasure: the targets the entry covers and, for a prefix, the addresses in it. An
 * entry that covers nothing is refused. Origin opt_out for an entry from an opt-out.
 */
function eraseBlocklisted(ctx: Ctx): Reply<MeasurementErasure> {
  const found = blocklistCoverage(ctx.world, param(ctx, 'id'));
  if (!found) throw notFound('Blocklist entry not found.');
  const { entry, targetIds } = found;
  const cidr = entry.kind === 'cidr';
  if (targetIds.length === 0 && !cidr) throw conflict('No stored measurements match this blocklist entry.');
  const s = stateOf(ctx.world);
  const open = s.erasures.find(
    (candidate) =>
      candidate.kind === 'network' &&
      candidate.scope_kind === entry.kind &&
      candidate.scope_value === entry.value &&
      isOpen(candidate, ctx.now),
  );
  if (open) return { data: view(open, ctx.now) };
  const tables = TARGET_TABLES.filter((table) => targetIds.length > 0 || (cidr && table === 'measurements'));
  const stored: StoredErasure = {
    ...base(ctx.world, entry.id, ctx.now),
    id: nextId(ctx, s, 'network'),
    kind: 'network',
    blocklist_id: entry.id,
    scope_kind: entry.kind,
    scope_value: entry.value,
    targets: targetIds.length,
    origin: entry.origin === 'opt_out' ? 'opt_out' : 'admin',
    tables,
    cutoff: iso(ctx.now),
    requested_by: rngFor(ctx.world.seed, 'operator').uuid(),
    rows_total: rngFor(ctx.world.seed, 'erasure-rows', entry.id).int(500, 40000) * Math.max(1, targetIds.length),
  };
  s.erasures.unshift(stored);
  return { data: view(stored, ctx.now) };
}

export const DATA_RIGHTS_ROUTES: DemoRoute[] = [
  ['GET', `${PUBLIC}/me/deletion`, deletionOptions],
  ['POST', `${PUBLIC}/me/deletion/code`, deletionCode],
  ['DELETE', `${PUBLIC}/me`, deleteAccount],
  ['POST', `${PUBLIC}/account/deletion/cancel`, cancelDeletion],
  ['GET', `${PUBLIC}/me/erasures`, myErasures],
  ['POST', `${PUBLIC}/me/nodes/:id/erase-measurements`, eraseMyNode],
  ['DELETE', `${PUBLIC}/me/contributor/nodes/:id`, retireMyNodeWithErasure],
  ['GET', `${ADMIN}/erasures`, listErasures],
  ['GET', `${ADMIN}/erasures/:id`, getErasure],
  ['POST', `${ADMIN}/nodes/:id/erase-measurements`, eraseNode],
  ['POST', `${ADMIN}/blocklist/:id/erase-measurements`, eraseBlocklisted],
];
