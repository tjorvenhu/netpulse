/**
 * Demo handlers of the saved views of a website account (/api/v1/me/saved-views). The rules
 * follow backend/internal/publicapi/account/views.go: the same scopes, keys, limits and
 * messages. Views live in the memory of the world for as long as the demo runs.
 */

import type { UserSavedView, UserSavedViewQuery, UserSavedViewScope } from '../types';
import { bodyObject, conflict, notFound, param, problem, validation, type Ctx, type DemoRoute, type Reply } from './http';
import { listReply, oneOf, type ListSpec } from './lists';
import type { World } from './model';
import { DAY, iso, rngFor } from './rng';

const PUBLIC = '/api/v1';

export const USER_VIEW_SCOPES: readonly UserSavedViewScope[] = ['explore'];
export const MAX_USER_VIEWS = 50;
export const MAX_USER_VIEW_QUERY = 8 << 10;
const MAX_VALUE = 200;
const MAX_VALUES = 100;

/** account.ExploreViewKeys */
export const EXPLORE_VIEW_KEYS = [
  'group_by',
  'metric',
  'sort',
  'limit',
  'range',
  'from',
  'to',
  'target',
  'category',
  'country',
  'asn',
  'ip_version',
  'type',
  'view',
];

interface ViewState {
  views: UserSavedView[];
  counter: number;
}

const states = new WeakMap<World, ViewState>();

function stateOf(world: World): ViewState {
  let state = states.get(world);
  if (!state) {
    const created = iso(world.dayStart - 12 * DAY);
    state = {
      counter: 0,
      views: [
        {
          id: rngFor(world.seed, 'user-view-seed').uuid(),
          scope: 'explore',
          name: 'Demo: Germany by network',
          query: { view: 'groups', country: 'DE', group_by: ['asn'], range: '7d' },
          created_at: created,
          updated_at: created,
        },
      ],
    };
    states.set(world, state);
  }
  return state;
}

// eslint-disable-next-line no-control-regex
const CONTROL = /[\u0000-\u001f\u007f-\u009f]/;

function viewName(value: unknown): string {
  const name = typeof value === 'string' ? value.trim() : '';
  const length = [...name].length;
  if (length < 1 || length > 80 || CONTROL.test(name)) {
    throw validation([{ field: 'name', message: 'must have 1 to 80 characters on one line' }], 'The name is not valid.');
  }
  return name;
}

function validValue(value: unknown): value is string {
  return typeof value === 'string' && [...value].length <= MAX_VALUE && !CONTROL.test(value);
}

function viewQuery(value: unknown): UserSavedViewQuery {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw validation([{ field: 'query', message: 'must be a JSON object' }], 'The query is not valid.');
  }
  const tooLarge = () => validation([{ field: 'query', message: 'must be at most 8 KiB' }], 'The query is too large.');
  if (JSON.stringify(value).length > MAX_USER_VIEW_QUERY) throw tooLarge();
  const problems: { field: string; message: string }[] = [];
  const out: UserSavedViewQuery = {};
  for (const [key, entry] of Object.entries(value as Record<string, unknown>)) {
    const field = `query.${key}`;
    if (!EXPLORE_VIEW_KEYS.includes(key)) {
      problems.push({ field, message: `is not a parameter of explore; allowed: ${EXPLORE_VIEW_KEYS.join(', ')}` });
    } else if (typeof entry === 'string') {
      if (validValue(entry)) out[key] = entry;
      else problems.push({ field, message: `must have at most ${MAX_VALUE} characters on one line` });
    } else if (!Array.isArray(entry) || entry.length > MAX_VALUES || entry.some((item) => typeof item !== 'string')) {
      problems.push({ field, message: `must be a string or a list of at most ${MAX_VALUES} strings` });
    } else if (!entry.every(validValue)) {
      problems.push({ field, message: `must contain strings of at most ${MAX_VALUE} characters on one line` });
    } else {
      out[key] = [...(entry as string[])];
    }
  }
  if (problems.length > 0) {
    problems.sort((a, b) => a.field.localeCompare(b.field));
    throw validation(problems, 'The query contains parameters that cannot be saved.');
  }
  const sorted: UserSavedViewQuery = {};
  for (const key of Object.keys(out).sort()) sorted[key] = out[key] as string | string[];
  if (JSON.stringify(sorted).length > MAX_USER_VIEW_QUERY) throw tooLarge();
  return sorted;
}

function viewScope(value: unknown): UserSavedViewScope {
  if (typeof value !== 'string' || !USER_VIEW_SCOPES.includes(value as UserSavedViewScope)) {
    throw validation([{ field: 'scope', message: `must be one of: ${USER_VIEW_SCOPES.join(', ')}` }], 'The scope is not valid.');
  }
  return value as UserSavedViewScope;
}

function duplicateName() {
  return problem(409, 'conflict', 'Conflict', 'You already have a view with this name. Choose another name.', [
    { field: 'name', message: 'is already used by another of your views' },
  ]);
}

function nameTaken(views: readonly UserSavedView[], scope: string, name: string, except?: string): boolean {
  const lower = name.toLowerCase();
  return views.some((view) => view.id !== except && view.scope === scope && view.name.toLowerCase() === lower);
}

const VIEW_LIST: ListSpec<UserSavedView> = {
  filters: { scope: (view, values) => oneOf(view.scope, values) },
  sortable: ['name', 'created_at', 'updated_at'],
  sort: { name: (view) => view.name.toLowerCase() },
  defaultSort: 'name',
};

function listViews(ctx: Ctx): Reply<UserSavedView[]> {
  const unknown = (ctx.query.list('scope') ?? []).find(
    (scope) => !USER_VIEW_SCOPES.includes(scope as UserSavedViewScope),
  );
  if (unknown !== undefined) viewScope(unknown);
  return listReply(stateOf(ctx.world).views, ctx.query, VIEW_LIST);
}

function createView(ctx: Ctx): Reply<UserSavedView> {
  const state = stateOf(ctx.world);
  const body = bodyObject(ctx);
  const scope = viewScope(body.scope);
  const name = viewName(body.name);
  const query = viewQuery(body.query);
  if (state.views.length >= MAX_USER_VIEWS) {
    throw conflict(`You have saved ${MAX_USER_VIEWS} views, the most an account can keep. Delete one first.`);
  }
  if (nameTaken(state.views, scope, name)) throw duplicateName();
  state.counter += 1;
  const now = iso(ctx.now);
  const view: UserSavedView = {
    id: rngFor(ctx.world.seed, `user-view-${state.counter}`).uuid(),
    scope,
    name,
    query,
    created_at: now,
    updated_at: now,
  };
  state.views.push(view);
  return { data: view };
}

function ownView(ctx: Ctx): UserSavedView {
  const found = stateOf(ctx.world).views.find((view) => view.id === param(ctx, 'id'));
  if (!found) throw notFound('Saved view not found.');
  return found;
}

function updateView(ctx: Ctx): Reply<UserSavedView> {
  const state = stateOf(ctx.world);
  const view = ownView(ctx);
  const body = bodyObject(ctx);
  const name = body.name === undefined || body.name === null ? null : viewName(body.name);
  const query = body.query === undefined || body.query === null ? null : viewQuery(body.query);
  if (name !== null && nameTaken(state.views, view.scope, name, view.id)) throw duplicateName();
  if (name !== null) view.name = name;
  if (query !== null) view.query = query;
  view.updated_at = iso(ctx.now);
  return { data: view };
}

function deleteView(ctx: Ctx): Reply<undefined> {
  const state = stateOf(ctx.world);
  const view = ownView(ctx);
  state.views.splice(state.views.indexOf(view), 1);
  return { data: undefined };
}

/** The views of the demo account, for the account export. */
export function userSavedViewsOf(world: World): UserSavedView[] {
  return [...stateOf(world).views].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
}

export const USER_SAVED_VIEW_ROUTES: DemoRoute[] = [
  ['GET', `${PUBLIC}/me/saved-views`, listViews],
  ['POST', `${PUBLIC}/me/saved-views`, createView],
  ['PATCH', `${PUBLIC}/me/saved-views/:id`, updateView],
  ['DELETE', `${PUBLIC}/me/saved-views/:id`, deleteView],
];
