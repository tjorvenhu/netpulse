/**
 * Single measurement results. A row is a pure function of (seed, time slot), so the list of
 * recent results and the rows of the live stream are the same rows.
 */

import type { AdminNode, MeasurementRow, MeasurementType } from '../types';
import type { DemoTarget, World } from './model';
import { iso, rngFor, round, type Rng } from './rng';

export const MEASUREMENT_SLOT_MS = 2000;
const NODE_SLOT_MS = 30_000;
/** Results reach the controller in batches. Rows younger than this are still on their way. */
const UPLOAD_DELAY_SLOTS = 5;

const ERROR_CLASSES: Partial<Record<MeasurementType, string[]>> = {
  ping: ['timeout', 'unreachable'],
  dns: ['timeout', 'dns_servfail', 'dns_refused'],
  http: ['timeout', 'connection_refused', 'http_5xx'],
  tcp: ['timeout', 'connection_refused'],
  tls: ['timeout', 'tls_handshake', 'certificate_expired'],
  traceroute: ['timeout', 'unreachable'],
  ntp: ['timeout'],
};

function detail(rng: Rng, type: MeasurementType, success: boolean): Record<string, unknown> {
  switch (type) {
    case 'ping':
      return { sent: 4, received: success ? 4 : 0 };
    case 'dns':
      return success ? { rcode: 'NOERROR', answers: rng.int(1, 4) } : {};
    case 'http':
      return success ? { status: 200, ttfb_ms: rng.int(20, 400) } : {};
    case 'tls':
      return success ? { version: 'TLS 1.3', days_until_expiry: rng.int(12, 80) } : {};
    case 'traceroute':
      return { hops: rng.int(6, 18), reached: success };
    case 'ntp':
      return success ? { offset_ms: round(rng.normal(0, 6), 2), stratum: rng.int(1, 3) } : {};
    default:
      return {};
  }
}

function buildRow(
  world: World,
  rng: Rng,
  node: AdminNode,
  target: DemoTarget,
  startedAt: number,
): MeasurementRow {
  const type = rng.pick(target.admin.protocols);
  const v6 =
    node.has_ipv6 &&
    target.admin.ip_version !== 4 &&
    (target.admin.ip_version === 6 || rng.chance(0.35));
  const failure =
    Math.max(node.live.error_rate ?? 0.01, 0.008) + (target.state === 'degraded' ? 0.08 : 0);
  const success = !rng.chance(Math.min(0.9, failure));
  const base = target.latency ?? 40;
  return {
    result_id: rng.uuid(),
    started_at: iso(startedAt),
    received_at: iso(startedAt + rng.int(900, 8000)),
    node: { id: node.id, name: node.name },
    target: { id: target.admin.id, name: target.admin.name },
    type,
    ip_version: v6 ? 6 : 4,
    success,
    error_class: success ? '' : rng.pick(ERROR_CLASSES[type] ?? ['timeout']),
    // A failed measurement has no latency. It is not a slow success.
    latency_ms: success ? round(base * rng.float(0.6, 1.9), 1) : null,
    loss_pct: type === 'ping' ? (success ? (rng.chance(0.04) ? 25 : 0) : 100) : null,
    detail: detail(rng, type, success),
  };
}

function measuringTargets(world: World): DemoTarget[] {
  return world.targets.filter(
    (target) => target.admin.status === 'approved' && target.admin.enabled && target.nodes > 0,
  );
}

/** The result of one global slot, or null when the drawn node does not measure. */
export function measurementAt(
  world: World,
  slot: number,
  targets = measuringTargets(world),
): MeasurementRow | null {
  if (targets.length === 0) return null;
  const rng = rngFor(world.seed, 'measurement', slot);
  for (let attempt = 0; attempt < 8; attempt += 1) {
    const node = world.nodes[rng.int(0, world.nodes.length - 1)];
    if (!node || node.live.measurements_per_min === null) continue;
    return buildRow(
      world,
      rng,
      node,
      rng.pick(targets),
      slot * MEASUREMENT_SLOT_MS + rng.int(0, MEASUREMENT_SLOT_MS - 1),
    );
  }
  return null;
}

/** The newest slot whose result has arrived at the given time. */
export function arrivedSlot(now: number): number {
  return Math.floor(now / MEASUREMENT_SLOT_MS) - UPLOAD_DELAY_SLOTS;
}

export function recentMeasurements(world: World, now: number, count = 400): MeasurementRow[] {
  const targets = measuringTargets(world);
  const rows: MeasurementRow[] = [];
  const last = arrivedSlot(now);
  for (let slot = last; slot > last - count; slot -= 1) {
    const row = measurementAt(world, slot, targets);
    if (row) rows.push(row);
  }
  return rows;
}

/**
 * Results that arrived between from and to, newest first. A long window is sampled evenly, so a
 * page of results spans it instead of showing only its last minutes.
 */
export function windowMeasurements(
  world: World,
  from: number,
  to: number,
  count = 400,
): MeasurementRow[] {
  const targets = measuringTargets(world);
  const rows: MeasurementRow[] = [];
  const last = Math.min(arrivedSlot(to), Math.floor(to / MEASUREMENT_SLOT_MS));
  const first = Math.ceil(from / MEASUREMENT_SLOT_MS);
  const stride = Math.max(1, Math.ceil((last - first) / count));
  for (let slot = last; slot >= first && rows.length < count; slot -= stride) {
    const row = measurementAt(world, slot, targets);
    if (row) rows.push(row);
  }
  return rows;
}

/** Results of one node, newest first. A node that stopped reporting has results up to its last heartbeat. */
export function nodeMeasurements(
  world: World,
  node: AdminNode,
  now: number,
  count = 120,
): MeasurementRow[] {
  const targets = measuringTargets(world);
  if (targets.length === 0 || node.last_result_at === null) return [];
  const until =
    node.live.measurements_per_min === null ? Date.parse(node.last_result_at) : now - 10_000;
  const last = Math.floor(until / NODE_SLOT_MS);
  const rows: MeasurementRow[] = [];
  for (let slot = last; slot > last - count; slot -= 1) {
    const rng = rngFor(world.seed, `node-measurement:${node.id}`, slot);
    rows.push(
      buildRow(world, rng, node, rng.pick(targets), slot * NODE_SLOT_MS + rng.int(0, 9000)),
    );
  }
  return rows;
}
