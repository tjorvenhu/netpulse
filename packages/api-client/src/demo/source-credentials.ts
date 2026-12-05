/**
 * Demo state of the source credentials (GET /discovery/credentials, PUT and DELETE
 * /discovery/sources/:id/credentials/:key). The slots mirror backend/internal/sourcecreds. The
 * handlers live in ops-targets.ts, next to the sources they belong to.
 *
 * Values stay in memory per world. Like the server, the answers carry where the active value
 * comes from and a hint, never a secret value. The "environment" of the demo holds a PeeringDB
 * key and one RouteViews collector, both made up and labelled as such.
 */

import type { SourceCredential } from '../types-ops';
import { invalid } from './http';
import type { World } from './model';
import { DAY, iso, rngFor } from './rng';

interface Slot {
  source_id: string;
  key: string;
  label: string;
  env: string;
  secret: boolean;
  required: boolean;
  applies: 'next_run' | 'next_poll';
  help_url: string;
}

/** Same order and content as the slots of backend/internal/sourcecreds/slots.go. */
const SLOTS: readonly Slot[] = [
  {
    source_id: 'cloud_regions',
    key: 'hetzner_api_token',
    label: 'Hetzner Cloud API token',
    env: 'NETPULSE_HETZNER_API_TOKEN',
    secret: true,
    required: false,
    applies: 'next_run',
    help_url: 'https://console.hetzner.cloud/projects',
  },
  {
    source_id: 'cloudflare_radar',
    key: 'api_token',
    label: 'Cloudflare API token',
    env: 'NETPULSE_CLOUDFLARE_RADAR_TOKEN',
    secret: true,
    required: true,
    applies: 'next_run',
    help_url: 'https://dash.cloudflare.com/profile/api-tokens',
  },
  {
    source_id: 'peeringdb',
    key: 'api_key',
    label: 'PeeringDB API key',
    env: 'NETPULSE_PEERINGDB_API_KEY',
    secret: true,
    required: false,
    applies: 'next_run',
    help_url: 'https://www.peeringdb.com/profile',
  },
  {
    source_id: 'routeviews',
    key: 'collectors',
    label: 'RouteViews collectors',
    env: 'NETPULSE_ROUTEVIEWS_COLLECTORS',
    secret: false,
    required: false,
    applies: 'next_poll',
    help_url: 'https://archive.routeviews.org/',
  },
];

/** The environment variables of the demo server. Not real credentials. */
const DEMO_ENV: Readonly<Record<string, string>> = {
  NETPULSE_PEERINGDB_API_KEY: 'demo-peeringdb-key-not-real-Q7x2',
  NETPULSE_ROUTEVIEWS_COLLECTORS: 'route-views2',
};

const MIN_SECRET = 8;
const MAX_SECRET = 1024;
const MAX_COLLECTORS = 32;
const COLLECTOR = /^[a-z0-9][a-z0-9-]*(\.[a-z0-9][a-z0-9-]*)*$/;
const RIS_COLLECTOR = /^rrc[0-9]+$/;
const OFF = new Set(['', 'off', 'none', 'disabled', 'false', '0']);

interface Stored {
  value: string;
  updated_at: string;
  updated_by: { id: string; name: string };
}

const states = new WeakMap<World, Map<string, Stored>>();

function stored(world: World): Map<string, Stored> {
  let state = states.get(world);
  if (!state) {
    state = new Map();
    // One value set in the operations center some time ago, so the list shows both origins.
    state.set('cloud_regions/hetzner_api_token', {
      value: 'demo-hetzner-token-not-real-Hz41',
      updated_at: iso(world.dayStart - 12 * DAY),
      updated_by: { id: rngFor(world.seed, 'operator').uuid(), name: 'Demo Operator' },
    });
    states.set(world, state);
  }
  return state;
}

const slotId = (slot: Slot) => `${slot.source_id}/${slot.key}`;

function findSlot(sourceId: string, key: string): Slot | undefined {
  return SLOTS.find((slot) => slot.source_id === sourceId && slot.key === key);
}

function hint(value: string): string | null {
  const chars = [...value];
  return chars.length < 16 ? null : `…${chars.slice(-4).join('')}`;
}

function view(world: World, slot: Slot): SourceCredential {
  const row = stored(world).get(slotId(slot));
  const env = (DEMO_ENV[slot.env] ?? '').trim();
  const value = row?.value ?? env;
  const origin = row ? 'stored' : env ? 'environment' : 'unset';
  return {
    source_id: slot.source_id,
    key: slot.key,
    label: slot.label,
    env: slot.env,
    env_set: env !== '',
    secret: slot.secret,
    required: slot.required,
    set: origin !== 'unset',
    origin,
    hint: slot.secret && origin !== 'unset' ? hint(value) : null,
    value: !slot.secret && origin !== 'unset' ? value : null,
    unreadable: false,
    applies: slot.applies,
    help_url: slot.help_url,
    updated_at: row?.updated_at ?? null,
    updated_by: row?.updated_by ?? null,
  };
}

/** Every slot with its state, ordered like the server. */
export function credentialList(world: World): SourceCredential[] {
  return SLOTS.map((slot) => view(world, slot));
}

/** The active value of a slot (stored first, then the demo environment). Empty when unset. */
function active(world: World, sourceId: string, key: string): string {
  const slot = findSlot(sourceId, key);
  if (!slot) return '';
  return stored(world).get(slotId(slot))?.value ?? (DEMO_ENV[slot.env] ?? '').trim();
}

/** The variable a source cannot run without, when it has no value. null when it can run. */
export function missingCredential(world: World, sourceId: string): string | null {
  for (const slot of SLOTS) {
    if (slot.source_id === sourceId && slot.required && active(world, sourceId, slot.key) === '') {
      return slot.env;
    }
  }
  return null;
}

/** The RouteViews collectors in force. */
export function routeViewsCollectors(world: World): string[] {
  const list = active(world, 'routeviews', 'collectors');
  return list === 'off' ? [] : list.split(',').filter((name) => name !== '');
}

function normalizeSecret(value: string): string {
  const trimmed = value.trim();
  if (trimmed === '') throw invalid('value', 'the value is empty');
  const length = [...trimmed].length;
  if (length < MIN_SECRET || length > MAX_SECRET) {
    throw invalid('value', `the value must be ${MIN_SECRET} to ${MAX_SECRET} characters long`);
  }
  // eslint-disable-next-line no-control-regex
  if (/[\s\u0000-\u001f\u007f-\u009f]/u.test(trimmed)) {
    throw invalid('value', 'the value must not contain spaces, line breaks or control characters');
  }
  return trimmed;
}

function normalizeCollectors(value: string): string {
  if (value.length > 2048) throw invalid('value', 'the list is too long');
  if (value.trim() === '') throw invalid('value', 'the value is empty');
  const names = new Set<string>();
  for (const raw of value.split(/[\s,]+/)) {
    const name = raw.trim().toLowerCase();
    if (OFF.has(name)) continue;
    if (name.length > 63 || !COLLECTOR.test(name) || RIS_COLLECTOR.test(name)) {
      throw invalid(
        'value',
        `"${name}" is not a RouteViews collector directory name like route-views2 or route-views.linx`,
      );
    }
    names.add(name);
  }
  if (names.size > MAX_COLLECTORS) {
    throw invalid('value', `at most ${MAX_COLLECTORS} RouteViews collectors, got ${names.size}`);
  }
  return names.size === 0 ? 'off' : [...names].sort().join(',');
}

/** Stores a value. Throws not found (undefined) for an unknown slot and a validation problem for a bad value. */
export function setCredential(
  world: World,
  now: number,
  sourceId: string,
  key: string,
  value: unknown,
): SourceCredential | undefined {
  const slot = findSlot(sourceId, key);
  if (!slot) return undefined;
  if (typeof value !== 'string') throw invalid('value', 'the value is empty');
  const normalized = slot.secret ? normalizeSecret(value) : normalizeCollectors(value);
  stored(world).set(slotId(slot), {
    value: normalized,
    updated_at: iso(now),
    updated_by: { id: rngFor(world.seed, 'operator').uuid(), name: 'Demo Operator' },
  });
  return view(world, slot);
}

/** Removes a stored value. false for an unknown slot. */
export function clearCredential(world: World, sourceId: string, key: string): boolean {
  const slot = findSlot(sourceId, key);
  if (!slot) return false;
  stored(world).delete(slotId(slot));
  return true;
}
