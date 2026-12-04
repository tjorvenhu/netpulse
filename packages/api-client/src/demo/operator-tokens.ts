/**
 * Demo handlers of the operator access tokens of the signed-in operator (/operator-tokens).
 *
 * The demo has no MCP endpoint, so a token made here works nowhere. Its prefix starts with
 * "demo" and its secret says so in plain words, so nobody takes it for a real one. The list
 * starts with three tokens of the demo operator: an active read token, an active token that may
 * change things and a revoked read token. It changes in memory per world. Like the server, the
 * demo takes scope read (default) or write; the demo operator is an administrator with a second
 * factor, so both are allowed.
 */

import type { CreatedOperatorToken, OperatorToken, OperatorTokenScope } from '../types';
import {
  bodyObject,
  conflict,
  notFound,
  param,
  validation,
  type Ctx,
  type DemoRoute,
  type Reply,
} from './http';
import type { World } from './model';
import { DAY, HOUR, iso, pad, rngFor } from './rng';

const ADMIN = '/api/admin/v1';

/** The secret part of every token the demo makes. */
export const DEMO_OPERATOR_TOKEN_SECRET = 'demo-token-works-nowhere';

const MAX_ACTIVE = 10;
const MAX_LISTED = 100;
const DEFAULT_DAYS = 30;
const MAX_DAYS = 90;

interface State {
  tokens: OperatorToken[];
  counter: number;
}

const states = new WeakMap<World, State>();

function stateOf(world: World): State {
  let current = states.get(world);
  if (!current) {
    const rng = rngFor(world.seed, 'operator-tokens');
    current = {
      tokens: [
        {
          id: rng.uuid(),
          name: 'Claude Code (demo)',
          prefix: 'demo0002',
          created_at: iso(world.dayStart - 6 * DAY),
          last_used_at: iso(world.dayStart - 3 * HOUR),
          expires_at: iso(world.dayStart + 24 * DAY),
          revoked_at: null,
          scope: 'read',
        },
        {
          id: rng.uuid(),
          name: 'Review assistant (demo)',
          prefix: 'demo0003',
          created_at: iso(world.dayStart - 2 * DAY),
          last_used_at: iso(world.dayStart - 5 * HOUR),
          expires_at: iso(world.dayStart + 5 * DAY),
          revoked_at: null,
          scope: 'write',
        },
        {
          id: rng.uuid(),
          name: 'Old laptop (demo)',
          prefix: 'demo0001',
          created_at: iso(world.dayStart - 50 * DAY),
          last_used_at: iso(world.dayStart - 41 * DAY),
          expires_at: iso(world.dayStart + 40 * DAY),
          revoked_at: iso(world.dayStart - 40 * DAY),
          scope: 'read',
        },
      ],
      counter: 3,
    };
    states.set(world, current);
  }
  return current;
}

function active(token: OperatorToken, now: number): boolean {
  return token.revoked_at === null && Date.parse(token.expires_at) > now;
}

function list(ctx: Ctx): Reply<OperatorToken[]> {
  const tokens = [...stateOf(ctx.world).tokens]
    .sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at))
    .slice(0, MAX_LISTED);
  return { data: tokens };
}

function create(ctx: Ctx): Reply<CreatedOperatorToken> {
  const body = bodyObject(ctx);
  const name = typeof body.name === 'string' ? body.name.trim() : '';
  const errors: { field: string; message: string }[] = [];
  if (name.length < 1 || name.length > 80)
    errors.push({ field: 'name', message: 'must have 1 to 80 characters' });
  const days = body.expires_in_days === undefined ? DEFAULT_DAYS : body.expires_in_days;
  if (typeof days !== 'number' || !Number.isInteger(days) || days < 1 || days > MAX_DAYS) {
    errors.push({ field: 'expires_in_days', message: `must be between 1 and ${MAX_DAYS}` });
  }
  const scope = body.scope === undefined ? 'read' : body.scope;
  if (scope !== 'read' && scope !== 'write') {
    errors.push({ field: 'scope', message: 'must be read or write' });
  }
  if (errors.length > 0) throw validation(errors);
  const s = stateOf(ctx.world);
  if (s.tokens.filter((token) => active(token, ctx.now)).length >= MAX_ACTIVE) {
    throw conflict(`An account can have at most ${MAX_ACTIVE} active tokens. Revoke one first.`);
  }
  s.counter += 1;
  const prefix = `demo${pad(s.counter, 4)}`;
  const token: OperatorToken = {
    id: rngFor(ctx.world.seed, 'operator-tokens', s.counter).uuid(),
    name,
    prefix,
    created_at: iso(ctx.now),
    last_used_at: null,
    expires_at: iso(ctx.now + (days as number) * DAY),
    revoked_at: null,
    scope: scope as OperatorTokenScope,
  };
  s.tokens.unshift(token);
  return { data: { ...token, token: `npo_${prefix}_${DEMO_OPERATOR_TOKEN_SECRET}` } };
}

function revoke(ctx: Ctx): Reply<undefined> {
  const token = stateOf(ctx.world).tokens.find((entry) => entry.id === param(ctx, 'id'));
  if (!token || token.revoked_at !== null) throw notFound('Token not found.');
  token.revoked_at = iso(ctx.now);
  return { data: undefined };
}

export const OPERATOR_TOKEN_ROUTES: DemoRoute[] = [
  ['GET', `${ADMIN}/operator-tokens`, list],
  ['POST', `${ADMIN}/operator-tokens`, create],
  ['DELETE', `${ADMIN}/operator-tokens/:id`, revoke],
];
