/**
 * Demo handlers of the admin API. Community administration: contributors with moderation and
 * awards, needs with their state, settings, recompute, stats, reserved handles, reports and the
 * trust overview. Typed after packages/api-client/src/types-admin-ops.ts. Registered in index.ts
 * before the older handlers of routes-community.ts, so they win where both match.
 *
 * Contributors, nodes and needs are the ones of the world, so the public site and the operations
 * center tell the same story. What only operators see (award history, moderation reasons,
 * reserved handles, reports, recompute runs) lives in a per-world state of this module.
 * Validation follows backend/internal/community and backend/internal/adminapi/manage/community.go.
 */

import type { AdminNode } from '../types';
import type {
  AdminAward,
  AdminCommunitySettings,
  AdminContributorDetail,
  AdminCoverageNeed,
  CommunityRecomputeStarted,
  CommunityRecomputeStatus,
  CommunityStats,
  Concentration,
  PrefixCluster,
  Report,
  ReservedHandle,
  SybilGroup,
  SybilMember,
  Trust,
} from '../types-admin-ops';
import type { AdminContributor, ContributorNode, CoverageNeed } from '../types-community';
import { achievementRules } from './achievements';
import { isOpenNeed, rankContributors, recomputeCommunity } from './community';
import {
  bodyObject,
  conflict,
  invalid,
  notFound,
  param,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import { listReply, oneOf, paginate, type ListSpec } from './lists';
import type { DemoContributor, World } from './model';
import { DAY, HOUR, iso, MINUTE, rngFor, round } from './rng';
import { contributorNode } from './routes-community';
import { dailySeries } from './timeseries';

const ADMIN = '/api/admin/v1';
const COMMUNITY = `${ADMIN}/community`;

// ---------------------------------------------------------------------------
// State
// ---------------------------------------------------------------------------

interface CommunityAdminState {
  reports: Report[] | null;
  reserved: ReservedHandle[];
  /** Every award row of a contributor, revoked ones included. Filled on first use. */
  awards: Map<string, AdminAward[]>;
  hiddenReason: Map<string, string>;
  excludedReason: Map<string, string>;
  recomputeIntervalSec: number;
  manualRuns: number;
  lastManualRun: { id: string; at: number } | null;
}

const states = new WeakMap<World, CommunityAdminState>();

/** The entries of migration 0008_community.sql. */
const SEED_HANDLES: [string, string][] = [
  ['admin', 'role'],
  ['administrator', 'role'],
  ['root', 'role'],
  ['system', 'role'],
  ['support', 'role'],
  ['netpulse', 'brand'],
  ['staff', 'role'],
  ['moderator', 'role'],
  ['official', 'role'],
  ['security', 'role'],
  ['api', 'route'],
  ['me', 'route'],
  ['new', 'route'],
  ['settings', 'route'],
  ['leaderboard', 'route'],
  ['anonymous', 'reserved'],
  ['null', 'reserved'],
  ['undefined', 'reserved'],
];
const SYSTEM_REASONS = new Set(['role', 'brand', 'route', 'reserved']);

function stateOf(world: World): CommunityAdminState {
  let state = states.get(world);
  if (!state) {
    state = {
      reports: null,
      reserved: SEED_HANDLES.map(([handle, reason]) => ({ handle, reason, system: true })).sort(byHandle),
      awards: new Map(),
      hiddenReason: new Map(),
      excludedReason: new Map(),
      recomputeIntervalSec: 900,
      manualRuns: 0,
      lastManualRun: null,
    };
    states.set(world, state);
  }
  return state;
}

function byHandle(a: ReservedHandle, b: ReservedHandle): number {
  return a.handle < b.handle ? -1 : a.handle > b.handle ? 1 : 0;
}

function operator(world: World): { id: string; name: string } {
  return { id: rngFor(world.seed, 'operator').uuid(), name: 'Demo Operator' };
}

// ---------------------------------------------------------------------------
// Contributors
// ---------------------------------------------------------------------------

/** The demo world names its signals differently from the backend. The view uses the backend codes. */
const FLAG_CODES: Record<string, { code: string; text?: string }> = {
  same_prefix_cluster: { code: 'prefix_cluster' },
  synchronized_enrollment: { code: 'enrollment_burst' },
  result_mismatch: { code: 'identical_capabilities', text: 'Several nodes report identical capabilities and versions.' },
  score_jump: { code: 'score_jump' },
};
export const FLAG_FILTERS = ['prefix_cluster', 'enrollment_burst', 'identical_capabilities', 'score_jump'] as const;

function flagsOf(contributor: DemoContributor): { code: string; text: string }[] {
  return contributor.flags.map((flag) => {
    const mapped = FLAG_CODES[flag.code];
    return mapped ? { code: mapped.code, text: mapped.text ?? flag.text } : flag;
  });
}

function ownNodes(world: World, contributor: DemoContributor): AdminNode[] {
  return contributor.nodes.flatMap((index) => world.nodes[index] ?? []);
}

function contributorRow(world: World, contributor: DemoContributor): AdminContributorDetail {
  const { community } = world;
  const state = stateOf(world);
  const nodes = ownNodes(world, contributor).filter((node) => node.status !== 'retired');
  const live = nodes.filter((node) => node.status !== 'revoked');
  const removed = contributor === community.me && community.profileRemoved;
  const hiddenReason = state.hiddenReason.get(contributor.user_id) ?? '';
  return {
    user_id: contributor.user_id,
    email: contributor.email,
    handle: removed ? null : contributor.profile.handle,
    display_name: contributor.profile.display_name,
    is_public: !removed && contributor.profile.is_public,
    on_leaderboard: !removed && contributor.profile.on_leaderboard,
    hidden_by_admin: contributor.profile.hidden_by_admin,
    member_number: contributor.profile.member_number,
    joined_at: contributor.joined_at,
    nodes_total: nodes.length,
    nodes_online: nodes.filter((node) => node.status === 'online' || node.status === 'degraded').length,
    nodes_quarantined: nodes.filter((node) => node.status === 'quarantined' || node.trust_level === 'quarantined').length,
    countries: new Set(live.flatMap((node) => node.country ?? [])).size,
    asns: new Set(live.flatMap((node) => node.asn ?? [])).size,
    score: round(contributor.score.score, 1),
    rank_overall: community.rankOverall.get(contributor.user_id) ?? null,
    achievements: contributor.achievements,
    flags: flagsOf(contributor),
    leaderboard_excluded: contributor.excluded,
    moderation_reason: hiddenReason !== '' ? hiddenReason : (state.excludedReason.get(contributor.user_id) ?? ''),
  };
}

const CONTRIBUTOR_SORTS: Record<string, (item: AdminContributor) => string | number | null> = {
  score: (item) => item.score,
  joined_at: (item) => item.joined_at,
  nodes: (item) => item.nodes_total,
  handle: (item) => item.handle,
  member_number: (item) => item.member_number,
};

const CONTRIBUTOR_LIST: ListSpec<AdminContributor> = {
  filters: {
    flag: (item, values) => (values.includes('any') ? item.flags.length > 0 : item.flags.some((flag) => oneOf(flag.code, values))),
  },
  search: (item) => [item.email, item.handle, item.display_name],
  sort: CONTRIBUTOR_SORTS,
  defaultSort: '-score',
};

function contributors(ctx: Ctx): Reply<AdminContributor[]> {
  const q = ctx.query.text('q');
  if (q !== null && q.length > 100) throw validation([{ field: 'q', message: 'The search text is too long.' }]);
  const flag = ctx.query.text('flag');
  if (flag !== null && flag !== 'any' && !(FLAG_FILTERS as readonly string[]).includes(flag)) {
    throw invalid('flag', 'Allowed values are any, prefix_cluster, enrollment_burst, identical_capabilities and score_jump.');
  }
  const sort = ctx.query.text('sort');
  if (sort !== null && !(sort.replace(/^-/, '') in CONTRIBUTOR_SORTS)) {
    throw invalid('sort', 'Allowed values are score, joined_at, nodes, handle and member_number, with an optional leading minus.');
  }
  const rows = ctx.world.community.contributors.map((contributor) => contributorRow(ctx.world, contributor));
  return listReply(rows, ctx.query, CONTRIBUTOR_LIST);
}

function findContributor(ctx: Ctx): DemoContributor {
  const found = ctx.world.community.byUserId.get(param(ctx, 'user_id'));
  if (!found) throw notFound('There is no contributor with this id.');
  return found;
}

function awardsOf(world: World, contributor: DemoContributor): AdminAward[] {
  const state = stateOf(world);
  let rows = state.awards.get(contributor.user_id);
  if (!rows) {
    rows = contributor.achievements.map((award) => ({
      ...award,
      origin: 'automatic',
      note: '',
      revoked_at: null,
      revoked_reason: '',
    }));
    state.awards.set(contributor.user_id, rows);
  }
  return [...rows].sort((a, b) => (a.awarded_at < b.awarded_at ? 1 : a.awarded_at > b.awarded_at ? -1 : a.key < b.key ? -1 : 1));
}

function contributorDetail(ctx: Ctx, contributor: DemoContributor): AdminContributorDetail {
  const { world } = ctx;
  const earlier: AdminNode[] = [];
  const nodes: ContributorNode[] = [];
  for (const index of contributor.nodes) {
    const node = world.nodes[index];
    if (!node || node.status === 'retired') continue;
    const view = contributorNode(world, index, earlier);
    if (view) nodes.push(view);
    earlier.push(node);
  }
  const score = contributor.score;
  return {
    ...contributorRow(world, contributor),
    eligible: score.eligible,
    ...(score.not_eligible_reason ? { not_eligible_reason: score.not_eligible_reason } : {}),
    components: score.components,
    nodes,
    history: [
      dailySeries(
        world,
        `contributor:${contributor.user_id}`,
        { key: 'score', label: 'Contribution score', unit: 'count', base: score.score, daily: 0, jitter: 0.008, effect: 0, min: 0, max: 1000, digits: 1 },
        90,
        ctx.now,
      ),
    ],
    all_awards: awardsOf(world, contributor),
  };
}

function contributor(ctx: Ctx): Reply<AdminContributorDetail> {
  return { data: contributorDetail(ctx, findContributor(ctx)) };
}

function plainText(value: unknown): string | null {
  if (value === undefined || value === null) return '';
  if (typeof value !== 'string') return null;
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(value)) return null;
  return value.trim();
}

function achievementAction(ctx: Ctx): Reply<AdminAward[]> {
  const target = findContributor(ctx);
  const body = bodyObject(ctx);
  const action = body.action;
  const key = typeof body.key === 'string' ? body.key : '';
  const grade = typeof body.grade === 'number' ? body.grade : Number.NaN;
  const definition = achievementRules(ctx.world.community.settings).find((entry) => entry.key === key);
  const errors: { field: string; message: string }[] = [];
  if (action !== 'award' && action !== 'revoke') errors.push({ field: 'action', message: 'Allowed values are award and revoke.' });
  if (!definition) {
    errors.push({ field: 'key', message: 'This distinction does not exist.' });
  } else {
    const valid = definition.grades <= 1 ? grade === 0 : Number.isInteger(grade) && grade >= 1 && grade <= definition.grades;
    if (!valid) {
      errors.push({ field: 'grade', message: 'The grade must be 0 for a distinction without grades, otherwise between 1 and the number of grades.' });
    }
  }
  const note = plainText(body.note);
  const reason = plainText(body.reason);
  if (note === null || note.length > 500 || reason === null || reason.length > 500) {
    errors.push({ field: 'note', message: 'Note and reason must be plain text with at most 500 characters.' });
  }
  if (action === 'revoke' && reason === '') errors.push({ field: 'reason', message: 'A reason is required to revoke a distinction.' });
  if (errors.length > 0) throw validation(errors, 'The action is not valid.');

  const state = stateOf(ctx.world);
  const rows = awardsOf(ctx.world, target);
  const row = rows.find((entry) => entry.key === key && entry.grade === grade);
  const now = iso(ctx.now);
  if (action === 'award') {
    if (row && row.revoked_at === null) throw conflict('The contributor already holds this distinction.');
    const next: AdminAward = { key, grade, awarded_at: now, context: {}, origin: 'manual', note: note ?? '', revoked_at: null, revoked_reason: '' };
    state.awards.set(target.user_id, [...rows.filter((entry) => entry !== row), next]);
    target.achievements = [{ key, grade, awarded_at: now, context: {} }, ...target.achievements];
  } else {
    if (!row || row.revoked_at !== null) throw notFound('The contributor does not hold this distinction.');
    const revoked: AdminAward = { ...row, revoked_at: now, revoked_reason: reason ?? '' };
    state.awards.set(target.user_id, rows.map((entry) => (entry === row ? revoked : entry)));
    target.achievements = target.achievements.filter((award) => !(award.key === key && award.grade === grade));
  }
  return { data: awardsOf(ctx.world, target) };
}

const MODERATION = new Set(['hide', 'unhide', 'reset_handle', 'exclude_from_leaderboard', 'include']);
const NEEDS_REASON = new Set(['hide', 'reset_handle', 'exclude_from_leaderboard']);

function moderation(ctx: Ctx): Reply<AdminContributorDetail> {
  const { community } = ctx.world;
  const target = findContributor(ctx);
  const body = bodyObject(ctx);
  const reason = plainText(body.reason);
  if (reason === null || reason.length > 500) {
    throw validation([{ field: 'reason', message: 'The reason must be plain text with at most 500 characters.' }], 'The action is not valid.');
  }
  const action = typeof body.action === 'string' ? body.action : '';
  if (!MODERATION.has(action)) {
    throw validation(
      [{ field: 'action', message: 'Allowed values are hide, unhide, reset_handle, exclude_from_leaderboard and include.' }],
      'The action is not valid.',
    );
  }
  if (NEEDS_REASON.has(action) && reason === '') {
    throw validation([{ field: 'reason', message: 'A reason is required.' }], 'The action is not valid.');
  }
  const state = stateOf(ctx.world);
  switch (action) {
    case 'hide':
    case 'unhide':
      target.profile.hidden_by_admin = action === 'hide';
      state.hiddenReason.set(target.user_id, reason);
      break;
    case 'exclude_from_leaderboard':
    case 'include':
      target.excluded = action === 'exclude_from_leaderboard';
      state.excludedReason.set(target.user_id, reason);
      break;
    case 'reset_handle': {
      if (target === community.me && community.profileRemoved) throw notFound('The contributor has no profile.');
      const handle = `contributor-${target.user_id.replace(/-/g, '').slice(20, 32)}`;
      community.byHandle.delete(target.profile.handle);
      target.profile.handle = handle;
      target.profile.display_name = '';
      community.byHandle.set(handle, target);
      break;
    }
  }
  rankContributors(community);
  return { data: contributorDetail(ctx, target) };
}

// ---------------------------------------------------------------------------
// Settings, needs, recompute, stats
// ---------------------------------------------------------------------------

function settings(ctx: Ctx): Reply<AdminCommunitySettings> {
  return { data: { ...ctx.world.community.settings, recompute_interval_sec: stateOf(ctx.world).recomputeIntervalSec } };
}

const SETTING_NAMES = [
  'leaderboard_enabled',
  'public_profiles_enabled',
  'founding_until',
  'founding_max_number',
  'early_adopter_until',
  'min_node_age_days',
  'min_account_age_days',
  'handle_change_interval_days',
  'recompute_interval_sec',
] as const;

function wholeIn(value: unknown, lo: number, hi: number): string | null {
  if (typeof value !== 'number' || !Number.isInteger(value)) return 'must be a whole number';
  if (value < lo || value > hi) return `must be between ${lo} and ${hi}`;
  return null;
}

function updateSettings(ctx: Ctx): Reply<AdminCommunitySettings> {
  const body = bodyObject(ctx);
  const state = stateOf(ctx.world);
  const next: AdminCommunitySettings = { ...ctx.world.community.settings, recompute_interval_sec: state.recomputeIntervalSec };
  const errors: { field: string; message: string }[] = [];
  let changed = 0;
  for (const [name, value] of Object.entries(body)) {
    if (!(SETTING_NAMES as readonly string[]).includes(name)) {
      errors.push({ field: name, message: 'Unknown setting.' });
      continue;
    }
    let problem: string | null = null;
    switch (name) {
      case 'leaderboard_enabled':
      case 'public_profiles_enabled':
        if (typeof value !== 'boolean') problem = 'must be true or false';
        else next[name] = value;
        break;
      case 'founding_until':
      case 'early_adopter_until':
        if (value === null) next[name] = null;
        else if (typeof value !== 'string' || !Number.isFinite(Date.parse(value))) problem = 'must be an RFC 3339 time or null';
        else next[name] = new Date(Date.parse(value)).toISOString();
        break;
      case 'founding_max_number':
        if (value === null) next.founding_max_number = null;
        else if ((problem = wholeIn(value, 1, 1_000_000)) === null) next.founding_max_number = value as number;
        break;
      case 'min_node_age_days':
      case 'min_account_age_days':
      case 'handle_change_interval_days':
        if ((problem = wholeIn(value, 0, 365)) === null) next[name] = value as number;
        break;
      case 'recompute_interval_sec':
        if ((problem = wholeIn(value, 60, 86_400)) === null) next.recompute_interval_sec = value as number;
        break;
    }
    if (problem !== null) errors.push({ field: name, message: `The value ${problem}.` });
    else changed += 1;
  }
  if (errors.length > 0) throw validation(errors, 'The settings are not valid.');
  if (changed === 0) throw validation([], 'The request does not change anything.');
  const { recompute_interval_sec: interval, ...rest } = next;
  ctx.world.community.settings = rest;
  if (interval !== undefined) state.recomputeIntervalSec = interval;
  return { data: next };
}

function scopeKey(need: CoverageNeed): string {
  switch (need.scope_type) {
    case 'asn':
      return `asn:${need.asn ?? ''}`;
    case 'region':
      return `region:${need.country ?? ''}:${need.region_name.toLowerCase().replace(/\s+/g, '-')}`;
    case 'access_type':
      return `access_type:${need.country ?? ''}:${need.network_type}`;
    case 'ipv6':
      return `ipv6:${need.country ?? ''}`;
    default:
      return `country:${need.country ?? ''}`;
  }
}

function adminNeed(world: World, need: CoverageNeed): AdminCoverageNeed {
  const rng = rngFor(world.seed, 'need-state', need.id);
  const open = isOpenNeed(need);
  const opened = world.dayStart - rng.int(20, 160) * DAY - rng.int(0, 23) * HOUR;
  const closed = open ? null : Math.min(world.dayStart - DAY, opened + rng.int(10, 18) * DAY);
  return {
    ...need,
    scope_key: scopeKey(need),
    status: open ? 'open' : 'closed',
    opened_at: iso(opened),
    closed_at: closed === null ? null : iso(closed),
    closed_by_node_id: null,
    cleared_since: closed === null ? null : iso(closed - 2 * DAY),
    origin: need.scope_type === 'country' ? 'computed' : 'coverage_engine',
  };
}

function needs(ctx: Ctx): Reply<AdminCoverageNeed[]> {
  const status = ctx.query.text('status');
  if (status !== null && status !== 'open' && status !== 'closed') {
    throw invalid('status', 'Allowed values are open and closed.');
  }
  const rows = ctx.world.community.needs
    .map((need) => adminNeed(ctx.world, need))
    .filter((need) => status === null || need.status === status)
    .sort(
      (a, b) =>
        Number(b.status === 'open') - Number(a.status === 'open') ||
        b.priority - a.priority ||
        (a.scope_key < b.scope_key ? -1 : a.scope_key > b.scope_key ? 1 : 0),
    );
  // The order is fixed like in the backend; ?sort is not offered.
  return listReply(rows, ctx.query, {});
}

function communityNodes(world: World): AdminNode[] {
  return world.nodes.filter((node) => node.ownership === 'community' && node.status !== 'retired' && node.status !== 'revoked');
}

function recomputeStatus(ctx: Ctx): CommunityRecomputeStatus {
  const { world } = ctx;
  const state = stateOf(world);
  const intervalMs = state.recomputeIntervalSec * 1000;
  const scheduled = Math.floor(ctx.now / intervalMs) * intervalMs;
  const manual = state.lastManualRun;
  const last = manual && manual.at >= scheduled ? manual : { id: rngFor(world.seed, 'recompute', scheduled).uuid(), at: scheduled };
  const duration = 1200 + rngFor(world.seed, 'recompute-duration', last.at).int(0, 900);
  const { community } = world;
  return {
    running: false,
    last_run_id: last.id,
    last_started_at: iso(last.at),
    last_finished_at: iso(last.at + duration),
    last_duration_ms: duration,
    last_error: '',
    contributors: community.contributors.length,
    nodes: communityNodes(world).length,
    nodes_counted: community.contributors.reduce((sum, entry) => sum + entry.score.nodes_counted, 0),
    needs_open: community.needs.filter(isOpenNeed).length,
    awards_granted: 0,
    clickhouse: true,
    interval_sec: state.recomputeIntervalSec,
    runs_completed: Math.floor((ctx.now - world.dayStart) / intervalMs) + 1 + state.manualRuns,
    runs_skipped_locked: 0,
  };
}

function recompute(ctx: Ctx): Reply<CommunityRecomputeStarted> {
  const state = stateOf(ctx.world);
  recomputeCommunity(ctx.world);
  state.manualRuns += 1;
  state.lastManualRun = { id: rngFor(ctx.world.seed, 'recompute-manual', state.manualRuns).uuid(), at: ctx.now };
  return { data: { run_id: state.lastManualRun.id, status: recomputeStatus(ctx) } };
}

const GROWTH_WEEKS = 26;

function stats(ctx: Ctx): Reply<CommunityStats> {
  const { world } = ctx;
  const { community } = world;
  const all = community.contributors;
  const nodes = communityNodes(world);
  const openNeeds = community.needs.filter(isOpenNeed);

  const today = Math.floor(ctx.now / DAY) * DAY;
  const weekday = (new Date(today).getUTCDay() + 6) % 7;
  const monday = today - weekday * DAY;
  const growth = Array.from({ length: GROWTH_WEEKS }, (_, index) => {
    const start = monday - (GROWTH_WEEKS - 1 - index) * 7 * DAY;
    const end = start + 7 * DAY;
    const inWeek = (at: string) => {
      const ms = Date.parse(at);
      return ms >= start && ms < end;
    };
    return {
      week: iso(start).slice(0, 10),
      contributors: all.filter((entry) => inWeek(entry.joined_at)).length,
      nodes: nodes.filter((node) => inWeek(node.registered_at)).length,
    };
  });

  const distribution = Array.from({ length: 10 }, (_, index) => ({ from: index * 100, to: index * 100 + 100, count: 0 }));
  for (const entry of all) {
    if (entry.score.nodes_counted <= 0) continue;
    const bucket = distribution[Math.min(9, Math.max(0, Math.floor(entry.score.score / 100)))];
    if (bucket) bucket.count += 1;
  }

  return {
    data: {
      totals: {
        contributors: all.length,
        eligible: all.filter((entry) => entry.score.eligible).length,
        profiles: all.length - (community.profileRemoved ? 1 : 0),
        public_profiles: all.filter(
          (entry) => entry.profile.is_public && !entry.profile.hidden_by_admin && !(entry === community.me && community.profileRemoved),
        ).length,
        listed: community.rankOverall.size,
        hidden: all.filter((entry) => entry.profile.hidden_by_admin).length,
        flagged: all.filter((entry) => entry.flags.length > 0).length,
        community_nodes: nodes.length,
        nodes_counted: all.reduce((sum, entry) => sum + entry.score.nodes_counted, 0),
        awards_active: all.reduce((sum, entry) => sum + entry.achievements.length, 0),
        needs_open: openNeeds.length,
        pledges_open: openNeeds.reduce((sum, need) => sum + need.pledges, 0),
      },
      growth_per_week: growth,
      score_distribution: distribution,
      recompute: recomputeStatus(ctx),
    },
  };
}

// ---------------------------------------------------------------------------
// Reserved handles
// ---------------------------------------------------------------------------

const HANDLE = /^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$/;

function reservedHandles(ctx: Ctx): Reply<ReservedHandle[]> {
  const q = ctx.query.text('q');
  if (q !== null && q.length > 100) throw validation([{ field: 'q', message: 'The search text is too long.' }]);
  // Like the backend, q is one substring of handle or reason, not a list of terms.
  const needle = q?.toLowerCase() ?? null;
  const all = stateOf(ctx.world).reserved;
  const rows = needle === null ? all : all.filter((item) => item.handle.includes(needle) || item.reason.toLowerCase().includes(needle));
  return paginate(rows, ctx.query);
}

function createReservedHandle(ctx: Ctx): Reply<ReservedHandle> {
  const body = bodyObject(ctx);
  const handle = (typeof body.handle === 'string' ? body.handle : '').trim().toLowerCase();
  const reason = plainText(body.reason);
  const errors: { field: string; message: string }[] = [];
  if (!HANDLE.test(handle)) {
    errors.push({ field: 'handle', message: 'The handle must have 3 to 30 characters: a to z, 0 to 9 and hyphens, with a letter or digit at both ends.' });
  } else if (handle.includes('--')) {
    errors.push({ field: 'handle', message: 'The handle must not contain two hyphens in a row.' });
  }
  if (reason === null || reason === '' || [...reason].length > 200) {
    errors.push({ field: 'reason', message: 'The reason must be plain text with 1 to 200 characters.' });
  } else if (SYSTEM_REASONS.has(reason.toLowerCase())) {
    errors.push({ field: 'reason', message: 'This word is kept for the entries of the platform. Say why the handle is reserved.' });
  }
  if (errors.length > 0) throw validation(errors, 'The reservation is not valid.');
  const { community } = ctx.world;
  const owner = community.byHandle.get(handle);
  if (owner && !(owner === community.me && community.profileRemoved)) {
    throw conflict('A contributor uses this handle. Reset the handle of the profile first.');
  }
  const state = stateOf(ctx.world);
  if (state.reserved.some((item) => item.handle === handle)) throw conflict('This handle is already reserved.');
  const created: ReservedHandle = { handle, reason: reason ?? '', system: false };
  state.reserved = [...state.reserved, created].sort(byHandle);
  return { data: created };
}

function deleteReservedHandle(ctx: Ctx): Reply<undefined> {
  const handle = param(ctx, 'handle').trim().toLowerCase();
  const state = stateOf(ctx.world);
  const found = HANDLE.test(handle) ? state.reserved.find((item) => item.handle === handle) : undefined;
  if (!found) throw notFound();
  if (found.system) throw conflict('This handle is reserved by the platform and cannot be released.');
  state.reserved = state.reserved.filter((item) => item !== found);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Reports
// ---------------------------------------------------------------------------

const REPORT_STATUSES = ['open', 'in_progress', 'resolved', 'rejected'];
const REPORT_KINDS = ['opt_out', 'abuse', 'data_removal', 'other'];

/** kind, status, subject, message, resolution, hours ago, handled */
const REPORT_SEED: [string, string, string, string, string, number][] = [
  ['abuse', 'open', '203.0.113.77', 'Our firewall counts the TCP probes from your nodes as a port scan. Please stop them or tell us the rate.', '', 5],
  ['opt_out', 'open', 'lg.rivena-net.example', 'Please stop the HTTP checks against our looking glass. It is not meant for monitoring.', '', 19],
  ['data_removal', 'in_progress', 'Contributor profile', 'I deleted my profile. Please confirm that my old handle and my node history are gone.', 'Profile removed. Waiting for the 90 day quarantine of the handle.', 46],
  ['abuse', 'in_progress', '198.51.100.12', 'Traceroutes from several nodes reach our router every minute.', '', 70],
  ['other', 'open', 'Node location', 'One of my nodes shows the wrong country on the map.', '', 96],
  ['opt_out', 'resolved', 'resolver.northlight.example', 'Please query our resolver at most once per minute.', 'Rate limited to 1 query per minute for this target.', 160],
  ['abuse', 'resolved', '192.0.2.40', 'Complaint about ping probes at night.', 'The rate was within the limit. Explained the measurement and the opt-out to the sender.', 260],
  ['opt_out', 'rejected', 'www.example.org', 'Stop measuring this website.', 'The sender could not show control over the host.', 410],
  ['data_removal', 'resolved', 'Account export', 'Please send me everything you store about my account.', 'Sent the export of the account. Nothing else is stored.', 620],
];

function reportsOf(world: World): Report[] {
  const state = stateOf(world);
  if (!state.reports) {
    const handler = operator(world);
    state.reports = REPORT_SEED.map(([kind, status, subject, message, resolution, hoursAgo], index) => {
      const created = world.dayStart - hoursAgo * HOUR - index * 7 * MINUTE;
      const handled = status !== 'open';
      return {
        id: rngFor(world.seed, 'report', index).uuid(),
        kind,
        status,
        contact: `reporter${index + 1}@example.org`,
        subject,
        message,
        resolution,
        handled_by: handled ? handler.id : null,
        handler_name: handled ? handler.name : null,
        created_at: iso(created),
        updated_at: iso(handled ? created + (6 + index) * HOUR : created),
      };
    });
  }
  return state.reports;
}

function enumList(ctx: Ctx, key: string, allowed: string[]): string[] | null {
  const values = ctx.query.list(key);
  if (values && values.some((value) => !allowed.includes(value))) {
    throw invalid(key, `must be one of: ${allowed.join(', ')}`);
  }
  return values;
}

/** Sort whitelist of GET /reports (adminapi/manage/community.go). */
export const REPORT_SORT = ['created_at', 'updated_at', 'status', 'kind', 'subject', 'contact'];

const REPORT_LIST: ListSpec<Report> = {
  filters: {
    status: (item, values) => values.includes(item.status),
    kind: (item, values) => values.includes(item.kind),
  },
  search: (item) => [item.subject, item.contact, item.message],
  sortable: REPORT_SORT,
  defaultSort: '-created_at',
};

function reports(ctx: Ctx): Reply<Report[]> {
  enumList(ctx, 'status', REPORT_STATUSES);
  enumList(ctx, 'kind', REPORT_KINDS);
  return listReply(reportsOf(ctx.world), ctx.query, REPORT_LIST);
}

function updateReport(ctx: Ctx): Reply<Report> {
  const body = bodyObject(ctx);
  const status = body.status;
  const resolution = body.resolution;
  if ((status === undefined || status === null) && (resolution === undefined || resolution === null)) {
    throw validation([], 'Nothing to change.');
  }
  if (status !== undefined && status !== null && (typeof status !== 'string' || !REPORT_STATUSES.includes(status))) {
    throw validation([{ field: 'status', message: 'must be one of: open, in_progress, resolved, rejected' }], 'The status is not valid.');
  }
  if (resolution !== undefined && resolution !== null && (typeof resolution !== 'string' || [...resolution].length > 5000)) {
    throw validation([{ field: 'resolution', message: 'must have at most 5000 characters' }], 'The resolution is too long.');
  }
  const list = reportsOf(ctx.world);
  const index = list.findIndex((item) => item.id === param(ctx, 'id'));
  const current = list[index];
  if (!current) throw notFound('Report not found.');
  const nextStatus = typeof status === 'string' ? status : current.status;
  const nextResolution = typeof resolution === 'string' ? resolution : current.resolution;
  if ((nextStatus === 'resolved' || nextStatus === 'rejected') && nextResolution === '') {
    throw validation([{ field: 'resolution', message: 'say what was done or why not' }], 'A closed report needs a resolution.');
  }
  const handler = operator(ctx.world);
  const updated: Report = {
    ...current,
    status: nextStatus,
    resolution: nextResolution,
    handled_by: handler.id,
    handler_name: handler.name,
    updated_at: iso(ctx.now),
  };
  list[index] = updated;
  return { data: updated };
}

// ---------------------------------------------------------------------------
// Trust
// ---------------------------------------------------------------------------

const TRUST_THRESHOLDS = { shared_prefix_min_nodes: 2, concentration_min_nodes: 5, concentration_min_share: 0.1 };
const CLUSTER_PREFIXES = ['198.51.100.0/24', '203.0.113.0/24', '192.0.2.0/24'];

function concentration(groups: Map<string, { label: string; nodes: number }>, total: number): Concentration[] {
  return [...groups.entries()]
    .map(([key, group]) => ({ key, label: group.label, nodes: group.nodes, share: total === 0 ? 0 : group.nodes / total }))
    .filter((entry) => entry.nodes >= TRUST_THRESHOLDS.concentration_min_nodes && entry.share >= TRUST_THRESHOLDS.concentration_min_share)
    .sort((a, b) => b.nodes - a.nodes || (a.key < b.key ? -1 : 1))
    .slice(0, 50)
    .map((entry) => ({ ...entry, share: round(entry.share, 4) }));
}

function sybilMember(node: AdminNode): SybilMember {
  return {
    id: node.id,
    name: node.name,
    display_name: node.display_name,
    status: node.status,
    trust_level: node.trust_level,
    trust_score: node.trust_score,
    ownership: node.ownership,
    health: 'suspicious',
    asn: node.asn,
    country: node.country,
  };
}

/**
 * The groups the trust engine would flag in the demo world: the nodes of each flagged account
 * share a prefix (I1). Two nodes of the first account also went offline and started together
 * (I5), the nodes of the others run one image (I4). All are soft flags: a hard flag would have
 * quarantined the members.
 */
function sybilGroups(world: World, clustered: DemoContributor[], prefixes: string[]): SybilGroup[] {
  const evaluatedAt = iso(world.dayStart - 10 * MINUTE);
  return clustered.flatMap((entry, index): SybilGroup[] => {
    const own = ownNodes(world, entry)
      .filter((node) => node.status !== 'revoked' && node.status !== 'retired')
      .sort((a, b) => (a.id < b.id ? -1 : 1));
    const prefix = prefixes[index % prefixes.length];
    if (own.length < 2 || !prefix) return [];
    const ids = own.map((node) => node.id);
    const correlated = index === 0;
    const evidence: SybilGroup['evidence'] = [
      { indicator: 'I1', members: ids, prefix, asn: null, fingerprint: null, from: null, to: null, pairs: [] },
    ];
    if (correlated) {
      const [a, b] = ids;
      if (a && b) {
        evidence.push({
          indicator: 'I5',
          members: [a, b],
          prefix: null,
          asn: null,
          fingerprint: null,
          from: null,
          to: null,
          pairs: [{ a, b, offline_jaccard: 0.93, offline_periods: 4, start_occasions: 3 }],
        });
      }
    } else {
      evidence.push({
        indicator: 'I4',
        members: ids,
        prefix: null,
        asn: null,
        fingerprint: '9f2c4e81d07b3a65c8e1f4d2b6a9073e5c1d8f2a4b6e9c0d3f7a1b5e8c2d4f60',
        from: null,
        to: null,
        pairs: [],
      });
    }
    return [
      {
        id: ids[0] ?? '',
        flag: 'soft',
        score: correlated ? 2.5 : 1.5,
        indicators: evidence.map((item) => item.indicator),
        trusted_members: own.filter((node) => node.trust_level === 'trusted').length,
        evaluated_at: evaluatedAt,
        members: own.map(sybilMember),
        evidence,
      },
    ];
  });
}

function trust(ctx: Ctx): Reply<Trust> {
  const { world } = ctx;
  const inService = world.nodes.filter((node) => node.status !== 'revoked' && node.status !== 'retired');
  const levels = (['pending', 'trusted', 'reduced', 'quarantined', 'revoked'] as const).map((level) => ({
    level,
    nodes: inService.filter((node) => node.trust_level === level).length,
  }));
  const histogram = Array.from({ length: 10 }, (_, index) => ({ from: index * 10, to: index * 10 + 10, nodes: 0 }));
  for (const node of inService) {
    const bucket = histogram[Math.min(9, Math.max(0, Math.floor(node.trust_score / 10)))];
    if (bucket) bucket.nodes += 1;
  }

  const community = inService.filter((node) => node.ownership === 'community');
  // The addresses of the demo world come from three documentation ranges, so a real /24 grouping
  // would put every node into one of three clusters. The demo shows the accounts it flagged.
  const clustered = world.community.contributors.filter((entry) => entry.flags.some((flag) => flag.code === 'same_prefix_cluster'));
  const shared: PrefixCluster[] = clustered.flatMap((entry, index) => {
    const own = ownNodes(world, entry).filter((node) => node.status !== 'revoked' && node.status !== 'retired');
    const size = Math.max(TRUST_THRESHOLDS.shared_prefix_min_nodes, own.length - 1);
    const names = own.slice(0, size).map((node) => node.name).sort();
    const prefix = CLUSTER_PREFIXES[index % CLUSTER_PREFIXES.length];
    return names.length >= TRUST_THRESHOLDS.shared_prefix_min_nodes && prefix ? [{ prefix, nodes: names.length, owners: 1, names: names.slice(0, 20) }] : [];
  });

  const byAsn = new Map<string, { label: string; nodes: number }>();
  for (const node of community) {
    if (node.asn === null) continue;
    const key = String(node.asn);
    const group = byAsn.get(key) ?? { label: node.as_name, nodes: 0 };
    group.nodes += 1;
    byAsn.set(key, group);
  }
  const byOwner = new Map<string, { label: string; nodes: number }>();
  for (const entry of world.community.contributors) {
    const own = ownNodes(world, entry).filter((node) => node.ownership === 'community' && node.status !== 'revoked' && node.status !== 'retired');
    if (own.length > 0) byOwner.set(entry.user_id, { label: entry.email, nodes: own.length });
  }

  return {
    data: {
      levels,
      score_histogram: histogram,
      newest_score_at: iso(world.dayStart - 10 * MINUTE),
      shared_prefixes: shared.sort((a, b) => b.nodes - a.nodes || (a.prefix < b.prefix ? -1 : 1)),
      asn_concentration: concentration(byAsn, community.length),
      owner_concentration: concentration(byOwner, community.length),
      thresholds: TRUST_THRESHOLDS,
      sybil_groups: sybilGroups(world, clustered, CLUSTER_PREFIXES),
    },
  };
}

// ---------------------------------------------------------------------------
// Routes
// ---------------------------------------------------------------------------

export const COMMUNITY_ADMIN_ROUTES: DemoRoute[] = [
  ['GET', `${COMMUNITY}/contributors`, contributors],
  ['GET', `${COMMUNITY}/contributors/:user_id`, contributor],
  ['POST', `${COMMUNITY}/contributors/:user_id/achievements`, achievementAction],
  ['POST', `${COMMUNITY}/contributors/:user_id/moderation`, moderation],
  ['GET', `${COMMUNITY}/settings`, settings],
  ['PATCH', `${COMMUNITY}/settings`, updateSettings],
  ['GET', `${COMMUNITY}/needs`, needs],
  ['POST', `${COMMUNITY}/recompute`, recompute],
  ['GET', `${COMMUNITY}/stats`, stats],
  ['GET', `${COMMUNITY}/reserved-handles`, reservedHandles],
  ['POST', `${COMMUNITY}/reserved-handles`, createReservedHandle],
  ['DELETE', `${COMMUNITY}/reserved-handles/:handle`, deleteReservedHandle],
  ['GET', `${ADMIN}/reports`, reports],
  ['PATCH', `${ADMIN}/reports/:id`, updateReport],
  ['GET', `${ADMIN}/trust`, trust],
];
