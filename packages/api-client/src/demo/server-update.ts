/**
 * Demo handlers of the server update through the host updater (/system/update).
 *
 * The demo installation runs 0.9.0 and the host updater has seen 0.10.0. A request plays a whole
 * update on the demo clock: about a minute from the request to done, with the steps the host
 * updater writes. While the stack restarts the route answers 503, as the real server does when its
 * container is replaced. Afterwards the installed version is the new one (also in /system/health).
 * The state lives in memory per world.
 */

import type {
  ServerUpdateBlock,
  ServerUpdateJob,
  ServerUpdateRelease,
  ServerUpdateState,
  ServerUpdateStatus,
} from '../types';
import { bodyObject, conflict, problem, validation, type Ctx, type DemoRoute, type Reply } from './http';
import type { World } from './model';
import { DAY, HOUR, iso, MINUTE, rngFor, SECOND } from './rng';

const ADMIN = '/api/admin/v1';

/** The version the demo installation runs before an update. */
export const DEMO_INSTALLED_VERSION = '0.9.0';
/** The newest release the demo host updater has seen. */
export const DEMO_AVAILABLE_VERSION = '0.10.0';

const RELEASE_VERSION = /^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$/;

/** Seconds after the request at which each step begins. done is final. */
export const DEMO_UPDATE_STEPS: readonly [state: ServerUpdateState, atSec: number][] = [
  ['requested', 0],
  ['queued', 4],
  ['verifying', 6],
  ['backup', 12],
  ['pulling', 24],
  ['restarting', 36],
  ['health_check', 48],
  ['done', 60],
];

const MESSAGES: Record<ServerUpdateState, string> = {
  requested: 'Waiting for the host updater.',
  queued: 'The host updater picked up the request.',
  verifying: 'Checking the release on GitHub and the signature of release-manifest.json.',
  backup: 'Taking a backup of PostgreSQL and ClickHouse.',
  pulling: 'Loading the images of the new version.',
  restarting: 'Restarting the stack.',
  health_check: 'Waiting until every service is healthy.',
  done: 'The update is complete.',
  failed: 'The update failed.',
};

interface Running {
  id: string;
  version: string;
  from: string;
  requestedAt: number;
}

interface State {
  installed: string;
  running: Running | null;
  history: ServerUpdateJob[];
  counter: number;
}

const states = new WeakMap<World, State>();

function stateOf(world: World): State {
  let current = states.get(world);
  if (!current) {
    const rng = rngFor(world.seed, 'server-update');
    const started = world.dayStart - 6 * DAY - 3 * HOUR - 14 * MINUTE;
    current = {
      installed: DEMO_INSTALLED_VERSION,
      running: null,
      history: [
        {
          id: rng.uuid(),
          version: DEMO_INSTALLED_VERSION,
          from_version: '0.8.2',
          state: 'done',
          reason: null,
          message: MESSAGES.done,
          rolled_back: false,
          backup: 'v0.8.2-to-v0.9.0-demo',
          requested_at: iso(started - 5 * SECOND),
          started_at: iso(started),
          updated_at: iso(started + 2 * MINUTE),
          finished_at: iso(started + 2 * MINUTE),
          log_tail: [],
        },
        {
          id: rng.uuid(),
          version: '0.8.2',
          from_version: '0.8.1',
          state: 'failed',
          reason: 'network',
          message: 'GitHub did not answer. Nothing was changed.',
          rolled_back: false,
          backup: null,
          requested_at: iso(started - 9 * DAY),
          started_at: iso(started - 9 * DAY + 4 * SECOND),
          updated_at: iso(started - 9 * DAY + 40 * SECOND),
          finished_at: iso(started - 9 * DAY + 40 * SECOND),
          log_tail: ['update: network: Get "https://api.github.com/...": dial tcp: i/o timeout'],
        },
      ],
      counter: 0,
    };
    states.set(world, current);
  }
  return current;
}

/** The step of a running update at `now`. */
function stepAt(running: Running, now: number): ServerUpdateState {
  const elapsed = (now - running.requestedAt) / SECOND;
  let state: ServerUpdateState = 'requested';
  for (const [step, at] of DEMO_UPDATE_STEPS) if (elapsed >= at) state = step;
  return state;
}

function stepStart(state: ServerUpdateState): number {
  return DEMO_UPDATE_STEPS.find(([step]) => step === state)?.[1] ?? 0;
}

function jobOf(running: Running, state: ServerUpdateState): ServerUpdateJob {
  const at = (sec: number) => iso(running.requestedAt + sec * SECOND);
  const finished = state === 'done';
  return {
    id: running.id,
    version: running.version,
    from_version: running.from,
    state,
    reason: null,
    message: MESSAGES[state],
    rolled_back: false,
    backup: stepStart(state) > stepStart('backup') ? `v${running.from}-to-v${running.version}-demo` : null,
    requested_at: at(0),
    started_at: state === 'requested' ? null : at(stepStart('queued')),
    updated_at: at(stepStart(state)),
    finished_at: finished ? at(stepStart('done')) : null,
    log_tail: [],
  };
}

/** Moves a finished demo update into the history and the installed version forward. */
function settle(s: State, now: number): ServerUpdateJob | null {
  if (!s.running) return s.history[0] ?? null;
  const state = stepAt(s.running, now);
  const job = jobOf(s.running, state);
  if (state === 'done') {
    s.installed = s.running.version;
    s.history.unshift(job);
    s.running = null;
  }
  return job;
}

/** The version the demo server runs now. Read by the health route. */
export function demoInstalledVersion(world: World, now: number): string {
  const s = stateOf(world);
  settle(s, now);
  return s.installed;
}

/** The release the overview names when it is newer than the installed version, else null. */
export function demoAvailableUpdate(world: World, now: number): { version: string; installed: string } | null {
  const installed = demoInstalledVersion(world, now);
  return newer(DEMO_AVAILABLE_VERSION, installed) ? { version: DEMO_AVAILABLE_VERSION, installed } : null;
}

function release(world: World): ServerUpdateRelease {
  return {
    version: DEMO_AVAILABLE_VERSION,
    published_at: iso(world.dayStart - 2 * DAY + 9 * HOUR),
    html_url: `https://github.com/tjorvenhu/netpulse/releases/tag/v${DEMO_AVAILABLE_VERSION}`,
    notes: [
      '## What changed',
      '',
      '- Server updates from the operations center through the host updater.',
      '- The overview names a newer release.',
      '- Faster queries for the coverage page.',
      '',
      'Demo data. This release does not exist.',
    ].join('\n'),
    notes_truncated: false,
    verified: true,
  };
}

function newer(a: string, b: string): boolean {
  const pa = a.split('.').map(Number);
  const pb = b.split('.').map(Number);
  for (let i = 0; i < 3; i += 1) {
    const x = pa[i] ?? 0;
    const y = pb[i] ?? 0;
    if (x !== y) return x > y;
  }
  return false;
}

function status(ctx: Ctx): Reply<ServerUpdateStatus> {
  const s = stateOf(ctx.world);
  const job = settle(s, ctx.now);
  if (job && job.state === 'restarting') {
    throw problem(503, 'unavailable', 'Service unavailable', 'The server is restarting.');
  }
  const available = release(ctx.world);
  const updateAvailable = newer(available.version, s.installed);
  const running = s.running !== null;
  let blocked: ServerUpdateBlock | null = null;
  if (running) blocked = 'running';
  else if (!updateAvailable) blocked = 'no_release';
  const checked = Math.floor(ctx.now / (6 * HOUR)) * 6 * HOUR + 7 * MINUTE;
  const checkedAt = checked > ctx.now ? checked - 6 * HOUR : checked;
  return {
    data: {
      enabled: true,
      updater_installed: true,
      updater_heartbeat_at: iso(running ? Date.parse(job?.updated_at ?? iso(ctx.now)) : checkedAt),
      installed_version: s.installed,
      host_version: running ? (s.running?.version ?? s.installed) : s.installed,
      available,
      update_available: updateAvailable,
      checked_at: iso(checkedAt),
      check_error: null,
      job,
      history: s.history.filter((entry) => entry.id !== job?.id).slice(0, 10),
      can_request: blocked === null,
      blocked_reason: blocked,
    },
  };
}

function request(ctx: Ctx): Reply<ServerUpdateJob> {
  const body = bodyObject(ctx);
  const version = typeof body.version === 'string' ? body.version.trim() : '';
  if (!RELEASE_VERSION.test(version)) {
    throw validation([{ field: 'version', message: 'must look like 1.4.0, without a leading v' }], 'The version is not a release version.');
  }
  const s = stateOf(ctx.world);
  settle(s, ctx.now);
  if (s.running) throw conflict('An update is already requested or running.');
  const available = release(ctx.world);
  const repair = version === s.installed;
  if (!repair && !(version === available.version && newer(available.version, s.installed))) {
    throw validation(
      [{ field: 'version', message: 'must be the available version or the installed version' }],
      'Only the newest release or the running version can be requested.',
    );
  }
  s.counter += 1;
  s.running = {
    id: rngFor(ctx.world.seed, 'server-update', s.counter).uuid(),
    version,
    from: s.installed,
    requestedAt: ctx.now,
  };
  return { data: jobOf(s.running, 'requested') };
}

export const SERVER_UPDATE_ROUTES: DemoRoute[] = [
  ['GET', `${ADMIN}/system/update`, status],
  ['POST', `${ADMIN}/system/update`, request],
];
