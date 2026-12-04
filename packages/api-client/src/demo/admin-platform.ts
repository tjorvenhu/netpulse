/**
 * Demo handlers of the admin API. Operations: releases, rollouts, pipeline, queues, storage, logs.
 * Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts before the
 * older handlers, so they win where both match.
 *
 * The rules follow backend/internal/adminapi/intel/releases.go, pipeline.go, storage.go and
 * manage/logs.go: the same status values, transitions, limits and messages. Changes live in the
 * memory of the world for as long as the demo runs.
 */

import type { Point } from '../types';
import type {
  LogEntry,
  Pipeline,
  PostgresTable,
  Release,
  ReleaseArtifact,
  RetentionChange,
  RetentionResult,
  RetentionSetting,
  Rollout,
  Storage,
  StorageDay,
  ClickHouseTable,
} from '../types-admin-ops';
import { derive } from './aggregates';
import { AGENT_VERSIONS } from './catalog';
import { DEMO_LOGIN_EMAIL } from './contract';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  problem,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import { listReply, oneOf, paginate } from './lists';
import type { World } from './model';
import { demoGroupScope } from './ops-nodes';
import { NODE_GROUPS } from './records';
import { DAY, HOUR, iso, MINUTE, noise, rngFor, round, type Rng } from './rng';
import { freshness } from './routes-public';

const ADMIN = '/api/admin/v1';

// ---------------------------------------------------------------------------
// Rules of the backend
// ---------------------------------------------------------------------------

const CHANNELS = ['stable', 'beta', 'canary'];
const RELEASE_STATUSES = ['available', 'withdrawn'];
const ROLLOUT_STATUSES = ['draft', 'running', 'paused', 'completed', 'aborted'];
const ROLLOUT_NEXT: Record<string, string[]> = {
  draft: ['running', 'aborted'],
  running: ['paused', 'completed', 'aborted'],
  paused: ['running', 'aborted'],
};
const PROTOCOL_MIN = 1;
const PROTOCOL_MAX = 1;
const MAX_ARTIFACTS = 32;
/** protocol.MaxReleaseBytes */
const MAX_ARTIFACT_BYTES = 256 * 1024 * 1024;
/** releases.MinFinished: finished updates before the failure share can pause a rollout. */
const MIN_FINISHED = 5;
const MAX_NOTES = 20000;
const SEMVER =
  /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-((0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?(\+[0-9a-zA-Z-]+(\.[0-9a-zA-Z-]+)*)?$/;
const PLATFORM = /^[a-z0-9]{1,16}$/;
const SHA256 = /^[0-9a-f]{64}$/;
const KEY_ID = /^[0-9a-f]{0,64}$/;

interface RetentionDef {
  key: string;
  table: string;
  def: number;
  min: number;
  max: number;
  /** Member of the rollup chain: not kept longer than the next member. */
  chain?: boolean;
  /** 0 days removes the TTL. */
  unlimited?: boolean;
  /** A PostgreSQL table: the cleanup job applies the setting, no TTL is altered. */
  postgres?: boolean;
}

/** retentionDefs of storage.go: the chain from the finest to the coarsest data, then the tables that stand alone. */
const RETENTION: readonly RetentionDef[] = [
  { key: 'retention.raw_days', table: 'measurements', def: 7, min: 1, max: 90, chain: true },
  { key: 'retention.agg_1m_days', table: 'agg_1m', def: 30, min: 1, max: 365, chain: true },
  { key: 'retention.agg_5m_days', table: 'agg_5m', def: 90, min: 1, max: 1095, chain: true },
  { key: 'retention.agg_1h_days', table: 'agg_1h', def: 730, min: 30, max: 3650, chain: true },
  { key: 'retention.agg_1d_days', table: 'agg_1d', def: 0, min: 0, max: 36500, chain: true, unlimited: true },
  { key: 'retention.traceroute_days', table: 'traceroutes', def: 30, min: 1, max: 365 },
  { key: 'retention.node_metrics_days', table: 'node_metrics', def: 30, min: 1, max: 365 },
  { key: 'retention.agg_node_1h_days', table: 'agg_node_1h', def: 730, min: 30, max: 3650 },
  { key: 'retention.routing_raw_days', table: 'routing_events', def: 7, min: 1, max: 90 },
  { key: 'retention.audit_log_days', table: 'audit_logs', def: 730, min: 90, max: 3650, postgres: true },
];

function daysText(days: number): string {
  return days === 0 ? 'unlimited' : `${days} days`;
}

/** chainViolation of storage.go: the first pair of chain members whose order is broken, or null. */
function chainViolation(days: readonly number[]): [fine: number, coarse: number] | null {
  let prev = -1;
  for (let i = 0; i < RETENTION.length; i += 1) {
    const def = RETENTION[i];
    if (!def?.chain) continue;
    if (prev >= 0) {
      const fineUnlimited = Boolean(RETENTION[prev]?.unlimited) && days[prev] === 0;
      const coarseUnlimited = Boolean(def.unlimited) && days[i] === 0;
      if (!coarseUnlimited && (fineUnlimited || (days[prev] ?? 0) > (days[i] ?? 0))) return [prev, i];
    }
    prev = i;
  }
  return null;
}

const DAILY_TABLES = ['measurements', 'traceroutes', 'node_metrics', 'agg_1m', 'routing_events'];
const NO_REWRITE_NOTE =
  'The tables were altered with materialize_ttl_after_modify = 0: existing parts are not rewritten now. Rows older than the new retention disappear when ClickHouse next merges their part.';
const QUEUES_DETAIL = 'The message bus is not connected to this server (adminapi.Deps.Queues is not set).';
const LOG_NOTES = [
  'This view merges the audit log and node events. Application logs of the server processes are not available through the API: read them where the deployment collects them.',
];

// ---------------------------------------------------------------------------
// State per world
// ---------------------------------------------------------------------------

interface StoredRetention {
  days: number;
  at: string;
  by: string;
}

interface PlatformState {
  releases: Release[];
  rollouts: Rollout[];
  retention: Map<string, StoredRetention>;
}

const states = new WeakMap<World, PlatformState>();

const OPERATOR_ID = 'operator';

function signature(rng: Rng): string {
  let bytes = '';
  for (let i = 0; i < 64; i += 1) bytes += String.fromCharCode(rng.int(0, 255));
  return btoa(bytes);
}

function artifacts(rng: Rng, version: string, keyId: string): ReleaseArtifact[] {
  return [
    ['linux', 'amd64'],
    ['linux', 'arm64'],
    ['linux', 'armv7'],
  ].map(([os = '', arch = '']) => {
    const sha256 = rng.hex(64);
    const size = rng.int(9_000_000, 14_000_000);
    return {
      os,
      arch,
      url: `https://downloads.netpulse.example/agent/${version}/netpulse-agent-${os}-${arch}`,
      sha256,
      size,
      manifest: btoa(JSON.stringify({ version, os, arch, sha256, size })),
      signature: signature(rng),
      key_id: keyId,
    };
  });
}

/**
 * releases.SignatureStatus. The demo installation counts as one with a release key: it cannot
 * check an Ed25519 signature without the key pair, so a well-formed signed manifest that
 * describes its artifact counts as verified.
 */
function signatureStatus(release: Release): string {
  const list = artifactList(release);
  if (list.length === 0) return 'no_artifacts';
  if (list.some((art) => !art.manifest || !art.signature)) return 'unsigned';
  return list.every((art) => manifestProblem(release.version, art) === null) ? 'verified' : 'invalid';
}

function artifactList(release: Release): ReleaseArtifact[] {
  const list = (release.manifest as { artifacts?: unknown }).artifacts;
  return Array.isArray(list) ? (list as ReleaseArtifact[]) : [];
}

/** protocol.CheckReleaseManifest: the signed manifest names exactly this artifact. */
function manifestProblem(version: string, art: ReleaseArtifact): string | null {
  let parsed: unknown;
  try {
    parsed = JSON.parse(atob(art.manifest ?? ''));
  } catch {
    return 'is not a signed manifest in base64';
  }
  const m = (typeof parsed === 'object' && parsed !== null ? parsed : {}) as Record<string, unknown>;
  const same =
    m.version === version && m.os === art.os && m.arch === art.arch && m.sha256 === art.sha256 && m.size === art.size;
  return same ? null : 'does not describe this artifact: version, os, arch, sha256 and size must be the signed ones';
}

function base64Bytes(value: string): number {
  try {
    return /^[A-Za-z0-9+/]*={0,2}$/.test(value) && value.length % 4 === 0 ? atob(value).length : -1;
  } catch {
    return -1;
  }
}

const RELEASE_SEEDS: [version: string, channel: string, ageDays: number, notes: string][] = [
  ['1.6.0-dev.3', 'canary', 1, 'Path MTU discovery as a new measurement module. For test nodes only.'],
  ['1.5.0-beta.2', 'beta', 6, 'QUIC handshake measurements behind a capability flag.'],
  ...AGENT_VERSIONS.map(
    (entry, index): [string, string, number, string] => [
      entry.version,
      'stable',
      index * 46 + 12,
      [
        'Shorter DNS timeouts, fix for hosts with IPv6 only.',
        'Plan signature check moved before parsing.',
        'Clock offset from the heartbeat instead of NTP.',
        'Last release of the 1.2 line.',
      ][index] ?? '',
    ],
  ),
];

/**
 * agent_rollouts.stats as the controller writes them from the update reports (releases.Counts),
 * for a seeded rollout of the demo world. Empty until the first node fetched the release.
 */
function seededStats(
  rng: Rng,
  scope: number,
  percent: number,
  status: string,
  maxFailure: number,
  at: number,
): Record<string, unknown> {
  if (status === 'draft' || scope === 0 || percent === 0) return {};
  const nodes = Math.max(1, Math.round((scope * percent) / 100));
  let fetched = 0;
  let staged = 0;
  let updated = 0;
  let failed = 0;
  const errors: Record<string, number> = {};
  if (status === 'aborted') {
    const finished = Math.min(nodes, Math.max(MIN_FINISHED, Math.round(nodes * 0.5)));
    failed = Math.min(finished, Math.max(1, Math.ceil((finished * (maxFailure + 8)) / 100)));
    updated = finished - failed;
    fetched = nodes - finished;
    errors.start = failed > 1 ? failed - 1 : failed;
    if (failed > 1) errors.install = 1;
  } else if (status === 'completed') {
    failed = Math.min(rng.int(0, 2), Math.floor((nodes * maxFailure) / 200));
    updated = nodes - failed;
    if (failed > 0) errors.download = failed;
  } else {
    failed = nodes >= 8 ? 1 : 0;
    updated = Math.floor((nodes - failed) * 0.6);
    staged = Math.min(nodes - failed - updated, rng.int(0, 2));
    fetched = nodes - failed - updated - staged;
    if (failed > 0) errors.download = failed;
  }
  const finished = updated + failed;
  const failurePct = finished === 0 ? null : Math.round((failed * 1000) / finished) / 10;
  const stats: Record<string, unknown> = {
    nodes,
    fetched,
    staged,
    updated,
    failed,
    finished,
    failure_pct: failurePct,
    errors,
    updated_at: iso(at),
  };
  if (status === 'aborted') {
    stats.auto_paused = { at: iso(at), failed, finished, failure_pct: failurePct, max_failure_pct: maxFailure };
  }
  return stats;
}

function buildState(world: World): PlatformState {
  const keyId = rngFor(world.seed, 'platform-release-key').hex(16);
  const releases: Release[] = RELEASE_SEEDS.map(([version, channel, ageDays, notes], index) => {
    const rng = rngFor(world.seed, 'platform-release', index);
    const released = world.dayStart - ageDays * DAY + rng.int(8, 16) * HOUR;
    return {
      id: rng.uuid(),
      version,
      channel,
      min_protocol: 1,
      released_at: iso(released),
      notes,
      manifest: { artifacts: artifacts(rng, version, keyId) },
      manifest_signature: '',
      signature_status: '',
      status: version === '1.2.9' ? 'withdrawn' : 'available',
      created_at: iso(released - 2 * HOUR),
      rollouts: 0,
      nodes: 0,
    };
  });
  const byVersion = (version: string) => releases.find((release) => release.version === version);
  const beta = NODE_GROUPS.find((group) => group.id === 'grp-beta');
  const seeds: [version: string, group: boolean, status: string, percent: number, startedDays: number | null, finishedDays: number | null][] = [
    ['1.6.0-dev.3', false, 'draft', 5, null, null],
    ['1.5.0-beta.2', true, 'running', 25, 2, null],
    ['1.4.2', false, 'completed', 100, 11, 4],
    ['1.4.1', false, 'aborted', 40, 57, 55],
    ['1.4.1', false, 'completed', 100, 54, 48],
  ];
  const rollouts: Rollout[] = [];
  seeds.forEach(([version, group, status, percent, startedDays, finishedDays], index) => {
    const release = byVersion(version);
    if (!release) return;
    const rng = rngFor(world.seed, 'platform-rollout', index);
    const created = startedDays === null ? world.dayStart - 3 * HOUR : world.dayStart - startedDays * DAY - HOUR;
    const scope = group && beta ? world.nodes.filter(beta.match).length : world.nodes.length;
    const reported = finishedDays === null ? world.dayStart - HOUR : world.dayStart - finishedDays * DAY - 2 * HOUR;
    rollouts.push({
      id: rng.uuid(),
      release_id: release.id,
      release_version: release.version,
      release_channel: release.channel,
      group_id: group && beta ? beta.id : null,
      group_name: group && beta ? beta.name : null,
      group_missing: false,
      status,
      percent,
      max_failure_pct: 10,
      started_at: startedDays === null ? null : iso(world.dayStart - startedDays * DAY),
      finished_at: finishedDays === null ? null : iso(world.dayStart - finishedDays * DAY),
      stats: seededStats(rng, scope, percent, status, 10, reported),
      created_by: OPERATOR_ID,
      created_at: iso(created),
    });
  });
  rollouts.sort((a, b) => (a.created_at < b.created_at ? 1 : -1));
  return { releases, rollouts, retention: new Map() };
}

function state(world: World): PlatformState {
  let current = states.get(world);
  if (!current) {
    current = buildState(world);
    states.set(world, current);
  }
  return current;
}

/** A release with its live counts, as the select of the backend computes them. */
function withCounts(world: World, s: PlatformState, release: Release): Release {
  return {
    ...release,
    rollouts: s.rollouts.filter((rollout) => rollout.release_id === release.id).length,
    nodes: derive(world).versions.find((entry) => entry.version === release.version)?.nodes ?? 0,
    signature_status: signatureStatus(release),
  };
}

/** The group of a rollout as the select of the backend joins it: renamed, or missing once deleted. */
function withGroup(ctx: Ctx, rollout: Rollout): Rollout {
  if (rollout.group_id === null) return rollout;
  const group = demoGroupScope(ctx.world, ctx.now, rollout.group_id);
  if (!group) return { ...rollout, group_id: null, group_name: null, group_missing: true };
  return { ...rollout, group_name: group.name };
}

// ---------------------------------------------------------------------------
// Body checks
// ---------------------------------------------------------------------------

type Fields = { field: string; message: string }[];

function intField(body: Record<string, unknown>, key: string): number | null | undefined {
  const value = body[key];
  if (value === undefined || value === null) return value;
  return typeof value === 'number' && Number.isInteger(value) ? value : Number.NaN;
}

function checkPercent(fields: Fields, key: string, value: number): void {
  if (!Number.isInteger(value) || value < 0 || value > 100) fields.push({ field: key, message: 'must be an integer between 0 and 100' });
}

function checkMinProtocol(fields: Fields, value: number): void {
  if (!Number.isInteger(value) || value < PROTOCOL_MIN || value > PROTOCOL_MAX) {
    fields.push({ field: 'min_protocol', message: `must be a protocol version this controller speaks (${PROTOCOL_MIN} to ${PROTOCOL_MAX})` });
  }
}

function cleanManifest(fields: Fields, version: string, value: unknown): { artifacts: ReleaseArtifact[] } | null {
  const out: ReleaseArtifact[] = [];
  if (value === undefined || value === null) return { artifacts: out };
  const list = typeof value === 'object' ? (value as { artifacts?: unknown }).artifacts : undefined;
  const items = Array.isArray(list) ? (list as unknown[]) : [];
  if (items.length > MAX_ARTIFACTS) {
    fields.push({ field: 'manifest.artifacts', message: `accepts at most ${MAX_ARTIFACTS} artifacts` });
    return null;
  }
  const seen = new Set<string>();
  items.forEach((raw, index) => {
    const at = `manifest.artifacts[${index}].`;
    const before = fields.length;
    const item = (typeof raw === 'object' && raw !== null ? raw : {}) as Record<string, unknown>;
    const os = typeof item.os === 'string' ? item.os : '';
    const arch = typeof item.arch === 'string' ? item.arch : '';
    const url = typeof item.url === 'string' ? item.url : '';
    const sha256 = typeof item.sha256 === 'string' ? item.sha256.trim().toLowerCase() : '';
    const size = typeof item.size === 'number' ? item.size : 0;
    if (!PLATFORM.test(os)) fields.push({ field: `${at}os`, message: 'must be an operating system name such as linux' });
    if (!PLATFORM.test(arch)) fields.push({ field: `${at}arch`, message: 'must be an architecture name such as amd64' });
    if (seen.has(`${os}/${arch}`)) fields.push({ field: `${at}arch`, message: `there is already an artifact for ${os}/${arch}` });
    seen.add(`${os}/${arch}`);
    let httpsUrl = false;
    try {
      const parsed = new URL(url);
      httpsUrl = parsed.protocol === 'https:' && parsed.host !== '' && parsed.username === '' && parsed.hash === '' && url.length <= 2000;
    } catch {
      httpsUrl = false;
    }
    if (!httpsUrl) fields.push({ field: `${at}url`, message: 'must be an https URL without credentials' });
    if (!SHA256.test(sha256)) fields.push({ field: `${at}sha256`, message: 'must be the SHA-256 of the file as 64 hexadecimal characters' });
    if (!Number.isInteger(size) || size < 1 || size > MAX_ARTIFACT_BYTES) {
      fields.push({ field: `${at}size`, message: `must be the size of the file in bytes, at most ${MAX_ARTIFACT_BYTES}` });
    }
    const art: ReleaseArtifact = {
      os,
      arch,
      url,
      sha256,
      size,
      manifest: typeof item.manifest === 'string' ? item.manifest.trim() : '',
      signature: typeof item.signature === 'string' ? item.signature.trim() : '',
      key_id: typeof item.key_id === 'string' ? item.key_id.trim().toLowerCase() : '',
    };
    if (fields.length === before) checkArtifactSignature(fields, version, art, at);
    out.push(art);
  });
  return { artifacts: out };
}

/** checkArtifactSignature in releases.go, without the Ed25519 check (see signatureStatus). */
function checkArtifactSignature(fields: Fields, version: string, art: ReleaseArtifact, at: string): void {
  if (!art.manifest) {
    fields.push({
      field: `${at}manifest`,
      message:
        'is required: the manifest signed with the release key, base64, as netpulse-release sign prints it. Agents refuse an unsigned build',
    });
    return;
  }
  if (base64Bytes(art.signature ?? '') !== 64) {
    fields.push({ field: `${at}signature`, message: 'must be an Ed25519 signature: 64 bytes in base64 with padding' });
    return;
  }
  if (!KEY_ID.test(art.key_id ?? '')) {
    fields.push({ field: `${at}key_id`, message: 'must be the key ID of the release key in hexadecimal' });
    return;
  }
  if (!SEMVER.test(version)) return;
  const problemText = manifestProblem(version, art);
  if (problemText !== null) fields.push({ field: `${at}manifest`, message: problemText });
}

/** The deprecated release-wide signature: optional, and when given, 64 bytes in base64. */
function checkSignature(fields: Fields, sig: string): void {
  if (sig !== '' && base64Bytes(sig) !== 64) {
    fields.push({ field: 'manifest_signature', message: 'must be an Ed25519 signature: 64 bytes in base64 with padding' });
  }
}

function timeField(fields: Fields, body: Record<string, unknown>, key: string): string | null | undefined {
  const value = body[key];
  if (value === undefined || value === null) return value;
  const ms = typeof value === 'string' ? Date.parse(value) : Number.NaN;
  if (!Number.isFinite(ms)) {
    fields.push({ field: key, message: 'must be an RFC 3339 timestamp' });
    return undefined;
  }
  return iso(ms);
}

// ---------------------------------------------------------------------------
// Releases
// ---------------------------------------------------------------------------

function findRelease(ctx: Ctx, s: PlatformState): Release {
  const release = s.releases.find((entry) => entry.id === param(ctx, 'id'));
  if (!release) throw notFound('Release not found.');
  return release;
}

/** The ranks the server sorts by, not the alphabet. */
const RELEASE_CHANNEL_ORDER = ['stable', 'beta', 'canary'];
const ROLLOUT_STATUS_ORDER = ['draft', 'running', 'paused', 'completed', 'aborted'];

function rank(order: readonly string[], value: string): number {
  return order.indexOf(value) + 1;
}

function listReleases(ctx: Ctx): Reply<Release[]> {
  const s = state(ctx.world);
  const items = s.releases.map((release) => withCounts(ctx.world, s, release));
  return listReply(items, ctx.query, {
    filters: {
      channel: (item, values) => oneOf(item.channel, values),
      status: (item, values) => oneOf(item.status, values),
    },
    search: (item) => [item.version, item.notes],
    sortable: ['released_at', 'created_at', 'channel', 'status', 'min_protocol', 'nodes'],
    sort: { channel: (item) => rank(RELEASE_CHANNEL_ORDER, item.channel) },
    defaultSort: '-released_at',
  });
}

function getRelease(ctx: Ctx): Reply<Release> {
  const s = state(ctx.world);
  return { data: withCounts(ctx.world, s, findRelease(ctx, s)) };
}

function createRelease(ctx: Ctx): Reply<Release> {
  const s = state(ctx.world);
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const version = typeof body.version === 'string' ? body.version.trim() : '';
  if (version.length > 64 || !SEMVER.test(version)) {
    fields.push({ field: 'version', message: 'must be a semantic version such as 1.4.2 or 2.0.0-rc.1, without a leading v' });
  }
  const channel = typeof body.channel === 'string' && body.channel !== '' ? body.channel : 'stable';
  if (!CHANNELS.includes(channel)) fields.push({ field: 'channel', message: `must be one of: ${CHANNELS.join(', ')}` });
  const minProtocol = intField(body, 'min_protocol');
  if (minProtocol !== undefined && minProtocol !== null) checkMinProtocol(fields, minProtocol);
  const releasedAt = timeField(fields, body, 'released_at');
  const notes = typeof body.notes === 'string' ? body.notes.trim() : '';
  if (notes.length > MAX_NOTES) fields.push({ field: 'notes', message: `must have at most ${MAX_NOTES} characters` });
  const manifest = cleanManifest(fields, version, body.manifest);
  const sig = typeof body.manifest_signature === 'string' ? body.manifest_signature.trim() : '';
  checkSignature(fields, sig);
  if (fields.length > 0) throw validation(fields, 'The release is not valid.');
  if (s.releases.some((release) => release.version === version)) {
    throw conflict(`A release with the version ${version} exists already.`);
  }
  const rng = rngFor(ctx.world.seed, 'platform-release-new', ctx.world.counter++);
  const release: Release = {
    id: rng.uuid(),
    version,
    channel,
    min_protocol: minProtocol ?? PROTOCOL_MIN,
    released_at: releasedAt ?? iso(ctx.now),
    notes,
    manifest: manifest ?? { artifacts: [] },
    manifest_signature: sig,
    signature_status: '',
    status: 'available',
    created_at: iso(ctx.now),
    rollouts: 0,
    nodes: 0,
  };
  s.releases.push(release);
  return { data: withCounts(ctx.world, s, release) };
}

function patchRelease(ctx: Ctx): Reply<Release> {
  const s = state(ctx.world);
  const old = findRelease(ctx, s);
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const next: Release = { ...old };
  if (typeof body.channel === 'string') {
    next.channel = body.channel;
    if (!CHANNELS.includes(next.channel)) fields.push({ field: 'channel', message: `must be one of: ${CHANNELS.join(', ')}` });
  }
  const minProtocol = intField(body, 'min_protocol');
  if (minProtocol !== undefined && minProtocol !== null) {
    next.min_protocol = minProtocol;
    checkMinProtocol(fields, minProtocol);
  }
  const releasedAt = timeField(fields, body, 'released_at');
  if (releasedAt) next.released_at = releasedAt;
  if (typeof body.notes === 'string') {
    next.notes = body.notes.trim();
    if (next.notes.length > MAX_NOTES) fields.push({ field: 'notes', message: `must have at most ${MAX_NOTES} characters` });
  }
  if (typeof body.status === 'string') {
    next.status = body.status;
    if (!RELEASE_STATUSES.includes(next.status)) fields.push({ field: 'status', message: `must be one of: ${RELEASE_STATUSES.join(', ')}` });
  }
  if (body.manifest !== undefined && body.manifest !== null) {
    const cleaned = cleanManifest(fields, next.version, body.manifest);
    if (cleaned) next.manifest = cleaned;
  }
  if (typeof body.manifest_signature === 'string') {
    next.manifest_signature = body.manifest_signature.trim();
    checkSignature(fields, next.manifest_signature);
  }
  if (fields.length > 0) throw validation(fields, 'The release was not changed.');

  const artifactsChanged =
    JSON.stringify(next.manifest) !== JSON.stringify(old.manifest) || next.manifest_signature !== old.manifest_signature;
  if (artifactsChanged && s.rollouts.some((rollout) => rollout.release_id === old.id && rollout.started_at !== null)) {
    throw conflict('The artifacts of a release that has been rolled out cannot be changed. Publish a new version.');
  }
  if (old.status !== 'withdrawn' && next.status === 'withdrawn') {
    for (const rollout of s.rollouts) {
      if (rollout.release_id === old.id && (rollout.status === 'running' || rollout.status === 'paused')) {
        rollout.status = 'aborted';
        rollout.finished_at = iso(ctx.now);
      }
    }
  }
  Object.assign(old, next);
  for (const rollout of s.rollouts) if (rollout.release_id === old.id) rollout.release_channel = old.channel;
  return { data: withCounts(ctx.world, s, old) };
}

function deleteRelease(ctx: Ctx): Reply<undefined> {
  const s = state(ctx.world);
  const release = findRelease(ctx, s);
  const used = s.rollouts.filter((rollout) => rollout.release_id === release.id).length;
  if (used > 0) throw conflict(`The release is used by ${used} rollout(s). Delete them first, or withdraw the release.`);
  s.releases = s.releases.filter((entry) => entry.id !== release.id);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Rollouts
// ---------------------------------------------------------------------------

function findRollout(ctx: Ctx, s: PlatformState): Rollout {
  const rollout = s.rollouts.find((entry) => entry.id === param(ctx, 'id'));
  if (!rollout) throw notFound('Rollout not found.');
  return rollout;
}

function releaseAvailable(s: PlatformState, id: string): Release {
  const release = s.releases.find((entry) => entry.id === id);
  if (!release) throw validation([{ field: 'release_id', message: 'must be the ID of a release' }], 'The rollout is not valid.');
  if (release.status !== 'available') throw conflict('The release is withdrawn and cannot be rolled out.');
  return release;
}

function listRollouts(ctx: Ctx): Reply<Rollout[]> {
  const s = state(ctx.world);
  const releasedAt = new Map(s.releases.map((release) => [release.id, release.released_at]));
  return listReply(
    s.rollouts.map((rollout) => withGroup(ctx, rollout)),
    ctx.query,
    {
      filters: {
        status: (item, values) => oneOf(item.status, values),
        release: (item, values) => oneOf(item.release_id, values),
        group: (item, values) => oneOf(item.group_id, values),
      },
      sortable: ['created_at', 'started_at', 'finished_at', 'status', 'percent', 'max_failure_pct', 'release', 'group'],
      sort: {
        status: (item) => rank(ROLLOUT_STATUS_ORDER, item.status),
        release: (item) => releasedAt.get(item.release_id) ?? null,
        group: (item) => item.group_name,
      },
      defaultSort: '-created_at',
    },
  );
}

function getRollout(ctx: Ctx): Reply<Rollout> {
  return { data: withGroup(ctx, findRollout(ctx, state(ctx.world))) };
}

function createRollout(ctx: Ctx): Reply<Rollout> {
  const s = state(ctx.world);
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const releaseId = typeof body.release_id === 'string' ? body.release_id : '';
  if (releaseId === '') fields.push({ field: 'release_id', message: 'must be the ID of a release' });
  const groupId = typeof body.group_id === 'string' ? body.group_id : null;
  const percent = intField(body, 'percent') ?? 0;
  const maxFailure = intField(body, 'max_failure_pct') ?? 10;
  checkPercent(fields, 'percent', percent);
  checkPercent(fields, 'max_failure_pct', maxFailure);
  const status = typeof body.status === 'string' && body.status !== '' ? body.status : 'draft';
  if (status !== 'draft' && status !== 'running') fields.push({ field: 'status', message: 'must be one of: draft, running' });
  if (fields.length > 0) throw validation(fields, 'The rollout is not valid.');
  const release = releaseAvailable(s, releaseId);
  const group = groupId === null ? null : demoGroupScope(ctx.world, ctx.now, groupId);
  if (group === null && groupId !== null) {
    throw validation([{ field: 'group_id', message: 'must be the ID of a node group' }], 'The rollout is not valid.');
  }
  const rng = rngFor(ctx.world.seed, 'platform-rollout-new', ctx.world.counter++);
  const rollout: Rollout = {
    id: rng.uuid(),
    release_id: release.id,
    release_version: release.version,
    release_channel: release.channel,
    group_id: groupId,
    group_name: group?.name ?? null,
    group_missing: false,
    status,
    percent,
    max_failure_pct: maxFailure,
    started_at: status === 'running' ? iso(ctx.now) : null,
    finished_at: null,
    stats: {},
    created_by: OPERATOR_ID,
    created_at: iso(ctx.now),
  };
  s.rollouts.unshift(rollout);
  return { data: withGroup(ctx, rollout) };
}

function patchRollout(ctx: Ctx): Reply<Rollout> {
  const s = state(ctx.world);
  const old = findRollout(ctx, s);
  const body = bodyObject(ctx);
  const fields: Fields = [];
  const percent = intField(body, 'percent');
  const maxFailure = intField(body, 'max_failure_pct');
  if (percent !== undefined && percent !== null) checkPercent(fields, 'percent', percent);
  if (maxFailure !== undefined && maxFailure !== null) checkPercent(fields, 'max_failure_pct', maxFailure);
  const status = typeof body.status === 'string' ? body.status : null;
  if (status !== null && !ROLLOUT_STATUSES.includes(status)) {
    fields.push({ field: 'status', message: `must be one of: ${ROLLOUT_STATUSES.join(', ')}` });
  }
  if (fields.length > 0) throw validation(fields, 'The rollout was not changed.');

  const next = {
    percent: percent ?? old.percent,
    max_failure_pct: maxFailure ?? old.max_failure_pct,
    status: status ?? old.status,
  };
  if (next.percent === old.percent && next.max_failure_pct === old.max_failure_pct && next.status === old.status) {
    return { data: withGroup(ctx, old) };
  }
  const allowed = ROLLOUT_NEXT[old.status] ?? [];
  if (allowed.length === 0) throw conflict(`The rollout is ${old.status} and cannot be changed.`);
  if (next.status !== old.status) {
    if (!allowed.includes(next.status)) {
      throw conflict(`A rollout that is ${old.status} cannot become ${next.status}. Allowed: ${allowed.join(', ')}.`);
    }
    if (next.status === 'running') {
      releaseAvailable(s, old.release_id);
      old.started_at ??= iso(ctx.now);
    }
    if (next.status === 'completed' || next.status === 'aborted') old.finished_at = iso(ctx.now);
  }
  Object.assign(old, next);
  return { data: withGroup(ctx, old) };
}

function deleteRollout(ctx: Ctx): Reply<undefined> {
  const s = state(ctx.world);
  const rollout = findRollout(ctx, s);
  if (rollout.status === 'running' || rollout.status === 'paused') {
    throw conflict(`The rollout is ${rollout.status}. Abort it before deleting it.`);
  }
  s.rollouts = s.rollouts.filter((entry) => entry.id !== rollout.id);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Pipeline and queues
// ---------------------------------------------------------------------------

function pipeline(ctx: Ctx): Reply<Pipeline> {
  const { world, now } = ctx;
  const fresh = freshness(ctx);
  const perMin = derive(world).perMin;
  const to = Math.floor(now / MINUTE) * MINUTE + MINUTE;
  const points: Point[] = [];
  let rows = 0;
  for (let t = to - HOUR; t < to; t += MINUTE) {
    const share = t + MINUTE > now ? (now - t) / MINUTE : 1;
    const v = Math.round(perMin * (0.92 + 0.16 * noise(world.seed, 'pipeline-rows', t / MINUTE)) * share);
    rows += v;
    points.push({ t: iso(t), v });
  }
  return {
    data: {
      freshness: fresh,
      ingest_lag_sec: fresh.lag_sec,
      rows_per_minute: points,
      rows_1h: rows,
      rejected_1h: null,
      duplicates_1h: null,
      queue_depth: null,
      notes: [
        'No table records rejected results: rejected_1h is null.',
        'No table records duplicate results: duplicates_1h is null.',
        'The message bus is not connected to this server: queue_depth is null.',
      ],
    },
    meta: { freshness: fresh },
  };
}

/** Mirrors the server: the bus is not wired to the admin API, so the route answers 503. */
function queues(): Reply<never> {
  throw problem(503, 'unavailable', 'Unavailable', QUEUES_DETAIL);
}

// ---------------------------------------------------------------------------
// Storage
// ---------------------------------------------------------------------------

function retentionSettings(s: PlatformState): RetentionSetting[] {
  return RETENTION.map((def) => {
    const stored = s.retention.get(def.key);
    const days = stored?.days ?? def.def;
    return {
      key: def.key,
      days,
      default_days: def.def,
      min_days: def.min,
      max_days: def.max,
      stored: stored !== undefined,
      table: def.table,
      // The demo applies every change in full, so ClickHouse and the cleanup job follow the setting.
      applied_days: days,
      updated_at: stored?.at ?? null,
      updated_by: stored ? stored.by : null,
    };
  });
}

/** The retention as GET /settings shows it: stored value or null, with the time of the change. */
export function storedRetention(world: World): { key: string; days: number | null; at: string | null; by: string | null }[] {
  const s = state(world);
  return RETENTION.map((def) => {
    const stored = s.retention.get(def.key);
    return { key: def.key, days: stored?.days ?? null, at: stored?.at ?? null, by: stored?.by ?? null };
  });
}

const POSTGRES_TABLES: [name: string, rows: number, kb: number][] = [
  ['node_events', 1_840_000, 612_000],
  ['audit_logs', 420_000, 198_000],
  ['measurement_assignments', 260_000, 141_000],
  ['notification_deliveries', 96_000, 48_000],
  ['nodes', 5_000, 9_800],
  ['targets', 2_400, 3_900],
  ['registry_entities', 11_200, 7_400],
  ['sessions', 1_300, 1_100],
  ['users', 340, 420],
  ['system_settings', 64, 96],
];

const CLICKHOUSE_TABLES: [name: string, share: number, ttl: number | null][] = [
  ['measurements', 0.58, null],
  ['traceroutes', 0.17, 30],
  ['node_metrics', 0.06, 30],
  ['agg_1m', 0.09, null],
  ['agg_5m', 0.04, null],
  ['agg_1h', 0.03, null],
  ['agg_1d', 0.01, null],
  ['agg_node_1h', 0.01, null],
  ['routing_events', 0.01, null],
];

function storage(ctx: Ctx): Reply<Storage> {
  const { world } = ctx;
  const s = state(world);
  const rng = rngFor(world.seed, 'platform-storage');
  const retention = retentionSettings(s);
  // A table without TTL is what 0 days of an unlimited setting means.
  const ttlOf = (table: string): number | null => {
    const days = retention.find((entry) => entry.table === table)?.days;
    return days === undefined || days === 0 ? null : days;
  };

  const postgres: PostgresTable[] = POSTGRES_TABLES.map(([name, rows, kb]) => {
    const total = Math.round(kb * 1024 * rng.float(0.9, 1.1));
    const index = Math.round(total * rng.float(0.25, 0.4));
    return { name, rows_estimate: name === 'system_settings' ? null : rows, total_bytes: total, table_bytes: total - index, index_bytes: index };
  });

  // The overview of the demo draws the same totals, so both pages show the same sizes.
  const totals = rngFor(world.seed, 'storage');
  const clickhouseBytes = totals.int(310, 380) * 1e9;
  const postgresBytes = totals.int(18, 26) * 1e8;
  let assigned = 0;
  const tables: ClickHouseTable[] = CLICKHOUSE_TABLES.map(([name, share, ttl], index) => {
    const last = index === CLICKHOUSE_TABLES.length - 1;
    const bytes = last ? clickhouseBytes - assigned : Math.round(clickhouseBytes * share);
    assigned += bytes;
    const ratio = round(rng.float(8.5, 14.5), 2);
    return {
      name,
      rows: Math.round(bytes / rng.float(5.5, 7.5)),
      bytes_on_disk: bytes,
      uncompressed_bytes: Math.round(bytes * ratio),
      compression_ratio: ratio,
      parts: rng.int(12, 240),
      ttl_days: ttlOf(name) ?? ttl,
    };
  });
  const sum = (pick: (table: ClickHouseTable) => number) => tables.reduce((total, table) => total + pick(table), 0);
  const bytesOnDisk = sum((table) => table.bytes_on_disk);
  const uncompressed = sum((table) => table.uncompressed_bytes);

  const growth: StorageDay[] = [];
  for (let i = 13; i >= 0; i -= 1) {
    const day = world.dayStart - i * DAY;
    const partial = i === 0 ? ((ctx.now - world.dayStart) / DAY) : 1;
    const factor = (0.85 + 0.3 * noise(world.seed, 'platform-growth', day / DAY)) * partial;
    const dayBytes = Math.round((bytesOnDisk / 240) * factor);
    growth.push({ day: iso(day).slice(0, 10), rows: Math.round(dayBytes / 6.4), bytes_on_disk: dayBytes });
  }

  return {
    data: {
      postgres: {
        database: 'netpulse',
        database_bytes: postgresBytes,
        tables: postgres,
      },
      clickhouse: {
        database: 'netpulse',
        rows: sum((table) => table.rows),
        bytes_on_disk: bytesOnDisk,
        uncompressed_bytes: uncompressed,
        compression_ratio: round(uncompressed / bytesOnDisk, 2),
        tables,
        growth,
      },
      retention,
      notes: [
        `growth lists the rows and bytes each day of data occupies now, from the daily partitions of ${DAILY_TABLES.join(', ')}. A day beyond the retention of a table no longer counts its rows.`,
        'The retention settings control measurements, agg_1m, agg_5m, agg_1h, agg_1d, traceroutes, node_metrics, agg_node_1h, routing_events and the PostgreSQL audit log. The other tables keep the TTL of the schema (ttl_days).',
      ],
    },
  };
}

function patchRetention(ctx: Ctx): Reply<RetentionResult> {
  const { world } = ctx;
  const s = state(world);
  const body = bodyObject(ctx);
  const keys = Object.keys(body);
  if (keys.length === 0) throw validation([], 'Nothing to change. Send at least one of the retention settings.');
  const want = new Map<string, number>();
  const fields: Fields = [];
  for (const key of keys) {
    const def = RETENTION.find((entry) => entry.key === key);
    if (!def) {
      fields.push({ field: key, message: 'is not a retention setting' });
      continue;
    }
    const value = body[key];
    if (typeof value !== 'number' || !Number.isInteger(value) || value < def.min || value > def.max) {
      fields.push({ field: key, message: `must be a whole number of days between ${def.min} and ${def.max}` });
      continue;
    }
    want.set(key, value);
  }
  fields.sort((a, b) => (a.field < b.field ? -1 : 1));
  if (fields.length > 0) throw validation(fields, 'The retention was not changed.');

  const current = retentionSettings(s);
  const target = RETENTION.map((def, index) => want.get(def.key) ?? current[index]?.days ?? def.def);
  const violation = chainViolation(target);
  if (violation) {
    const [f, c] = violation;
    const fine = RETENTION[f];
    const coarse = RETENTION[c];
    if (fine && coarse) {
      const field = want.has(coarse.key) ? coarse.key : fine.key;
      throw validation(
        [
          {
            field,
            message: `${fine.key} (${daysText(target[f] ?? 0)}) must not be longer than ${coarse.key} (${daysText(target[c] ?? 0)}): a coarser rollup must not expire before a finer one`,
          },
        ],
        'The retention was not changed.',
      );
    }
  }
  // The order in which the server alters the tables: longer retentions from the coarsest table
  // down, shorter ones from the finest table up.
  const longer = (index: number): boolean => {
    const def = RETENTION[index];
    const from = current[index]?.days ?? def?.def ?? 0;
    const to = target[index] ?? 0;
    if (def?.unlimited && (to === 0 || from === 0)) return to === 0 && from !== 0;
    return to > from;
  };
  const order: number[] = [];
  for (let i = RETENTION.length - 1; i >= 0; i -= 1) if (want.has(RETENTION[i]?.key ?? '') && longer(i)) order.push(i);
  for (let i = 0; i < RETENTION.length; i += 1) if (want.has(RETENTION[i]?.key ?? '') && !longer(i)) order.push(i);
  const changed: RetentionChange[] = [];
  for (const index of order) {
    const def = RETENTION[index];
    const to = target[index];
    if (!def || to === undefined) continue;
    changed.push({ key: def.key, table: def.table, from_days: current[index]?.days ?? def.def, to_days: to });
    s.retention.set(def.key, { days: to, at: iso(ctx.now), by: OPERATOR_ID });
  }
  return {
    data: {
      retention: retentionSettings(s),
      changed,
      notes: [NO_REWRITE_NOTE, 'A longer retention does not bring back rows that were already removed.'],
    },
  };
}

// ---------------------------------------------------------------------------
// Logs
// ---------------------------------------------------------------------------

const AUDIT_LINES: [action: string, entity: string][] = [
  ['node.pause', 'node'],
  ['node.approve', 'node'],
  ['target.review', 'target'],
  ['plan.activate', 'plan'],
  ['incident.update', 'incident'],
  ['settings.update', 'system_settings'],
  ['release.create', 'agent_release'],
  ['rollout.update', 'agent_rollout'],
  ['user.login', 'user'],
];

const NODE_LINES: [kind: string, severity: string, message: string][] = [
  ['status_change', 'info', 'Status changed from offline to online.'],
  ['heartbeat_missed', 'warning', 'No heartbeat for 3 minutes.'],
  ['status_change', 'warning', 'Status changed from online to offline.'],
  ['plan_fetched', 'info', 'Fetched plan version 412.'],
  ['clock_skew', 'warning', 'Clock offset of 2.4 seconds.'],
  ['measurements_failing', 'critical', 'More than half of the measurements of the last 15 minutes failed.'],
  ['ip_change', 'info', 'The public address changed. The identity stays.'],
];

const LOG_SLOT = 40 * 1000;
const LOG_COUNT = 400;

function logEntries(world: World, now: number): LogEntry[] {
  const out: LogEntry[] = [];
  const newest = Math.floor(now / LOG_SLOT);
  for (let index = 0; index < LOG_COUNT; index += 1) {
    const slot = newest - index;
    const rng = rngFor(world.seed, 'platform-log', slot);
    const at = iso(slot * LOG_SLOT + rng.int(0, LOG_SLOT - 1000));
    const node = world.nodes[rng.int(0, world.nodes.length - 1)];
    if (rng.chance(0.3)) {
      const [action, entity] = rng.pick(AUDIT_LINES);
      const entityId = entity === 'node' && node ? node.id : rng.uuid();
      out.push({
        id: rng.uuid(),
        at,
        source: 'audit',
        severity: 'info',
        kind: action,
        message: `${entity} ${entityId}`,
        actor: rng.chance(0.6) ? DEMO_LOGIN_EMAIL : 'keiko.arai@example.org',
        node_id: entity === 'node' && node ? node.id : null,
        node_name: null,
        details: {},
      });
    } else if (node) {
      const [kind, severity, message] = rng.pick(NODE_LINES);
      out.push({
        id: rng.uuid(),
        at,
        source: 'node',
        severity,
        kind,
        message,
        actor: '',
        node_id: node.id,
        node_name: node.name,
        details: {},
      });
    }
  }
  return out;
}

function logs(ctx: Ctx): Reply<{ entries: LogEntry[]; notes: string[] }> {
  const { query } = ctx;
  const sources = query.list('source');
  const severities = query.list('severity');
  for (const value of sources ?? []) {
    if (!['audit', 'node'].includes(value)) throw validation([{ field: 'source', message: 'must be one of: audit, node' }]);
  }
  for (const value of severities ?? []) {
    if (!['info', 'warning', 'critical'].includes(value)) {
      throw validation([{ field: 'severity', message: 'must be one of: info, warning, critical' }]);
    }
  }
  const node = query.text('node');
  const from = query.time('from');
  const to = query.time('to');
  const wantAudit = (!sources || sources.includes('audit')) && (!severities || severities.includes('info'));
  const wantNode = !sources || sources.includes('node');
  const items = logEntries(ctx.world, ctx.now).filter((entry) => {
    if (entry.source === 'audit' ? !wantAudit : !wantNode) return false;
    if (entry.source === 'node' && severities && !severities.includes(entry.severity)) return false;
    if (node && entry.node_id !== node) return false;
    const at = Date.parse(entry.at);
    if (from !== null && at < from) return false;
    if (to !== null && at >= to) return false;
    return true;
  });
  const { data, page } = paginate(items, query);
  return { data: { entries: data, notes: LOG_NOTES }, page };
}

export const PLATFORM_ROUTES: DemoRoute[] = [
  ['GET', `${ADMIN}/releases`, listReleases],
  ['POST', `${ADMIN}/releases`, createRelease],
  ['GET', `${ADMIN}/releases/:id`, getRelease],
  ['PATCH', `${ADMIN}/releases/:id`, patchRelease],
  ['DELETE', `${ADMIN}/releases/:id`, deleteRelease],
  ['GET', `${ADMIN}/rollouts`, listRollouts],
  ['POST', `${ADMIN}/rollouts`, createRollout],
  ['GET', `${ADMIN}/rollouts/:id`, getRollout],
  ['PATCH', `${ADMIN}/rollouts/:id`, patchRollout],
  ['DELETE', `${ADMIN}/rollouts/:id`, deleteRollout],
  ['GET', `${ADMIN}/pipeline`, pipeline],
  ['GET', `${ADMIN}/queues`, queues],
  ['GET', `${ADMIN}/storage`, storage],
  ['PATCH', `${ADMIN}/storage/retention`, patchRetention],
  ['GET', `${ADMIN}/logs`, logs],
];
