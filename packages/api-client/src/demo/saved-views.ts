/**
 * Demo handlers of the saved views and of the search of the operations center. Shapes and rules
 * follow the Go handlers (adminapi/manage/views.go, adminapi/overview.go).
 */

import type { SavedView, SavedViewScope, SearchResponse, SearchResult } from '../types-additions';
import { bodyObject, conflict, invalid, notFound, param, type Ctx, type Reply } from './http';
import type { World } from './model';
import { recordRows } from './records';
import { filterAndSort, type ListSpec } from './lists';
import { iso } from './rng';
import { nextId } from './world';

export const SAVED_VIEW_SCOPES: readonly SavedViewScope[] = [
  'admin.nodes',
  'admin.targets',
  'admin.incidents',
  'admin.measurements',
  'admin.anomalies',
  'admin.audit',
  'admin.users',
  'explore',
];

const MAX_VIEWS_PER_USER = 100;
const MAX_QUERY_BYTES = 16 << 10;
const DEMO_OWNER = 'Demo Operator';

function viewName(value: unknown): string {
  const name = typeof value === 'string' ? value.trim() : '';
  const length = [...name].length;
  // eslint-disable-next-line no-control-regex
  if (length < 1 || length > 80 || /[\u0000-\u001f\u007f]/.test(name)) {
    throw invalid('name', 'must have 1 to 80 characters on one line');
  }
  return name;
}

function viewQuery(value: unknown): Record<string, unknown> {
  if (value === undefined || value === null) return {};
  const fits = JSON.stringify(value).length <= MAX_QUERY_BYTES;
  if (typeof value !== 'object' || Array.isArray(value) || !fits) {
    throw invalid('query', 'must be a JSON object of at most 16 KiB');
  }
  return value as Record<string, unknown>;
}

/** Views of other users are only visible when shared, and never changeable: a 404 like the server. */
function ownView(ctx: Ctx): SavedView {
  const found = ctx.world.savedViews.find((view) => view.id === param(ctx, 'id') && view.own);
  if (!found) throw notFound('Saved view not found.');
  return found;
}

/** Sort whitelist of GET /saved-views. Without ?sort= the list is ordered by scope, then name. */
export const SAVED_VIEW_SORT = ['name', 'scope', 'created_at'];

const VIEW_LIST: ListSpec<SavedView> = {
  sortable: SAVED_VIEW_SORT,
  sort: { name: (view) => view.name.toLowerCase() },
};

export function savedViews(ctx: Ctx): Reply<SavedView[]> {
  const scopes = ctx.query.list('scope') ?? [];
  const unknown = scopes.find((scope) => !SAVED_VIEW_SCOPES.includes(scope as SavedViewScope));
  if (unknown !== undefined)
    throw invalid('scope', `must be one of: ${SAVED_VIEW_SCOPES.join(', ')}`);
  const data = ctx.world.savedViews
    .filter(
      (view) => (view.own || view.shared) && (scopes.length === 0 || scopes.includes(view.scope)),
    )
    .sort(
      (a, b) =>
        a.scope.localeCompare(b.scope) || a.name.toLowerCase().localeCompare(b.name.toLowerCase()),
    );
  return { data: [...filterAndSort(data, ctx.query, VIEW_LIST)] };
}

export function createSavedView(ctx: Ctx): Reply<SavedView> {
  const { world } = ctx;
  const body = bodyObject(ctx);
  const scope = body.scope;
  if (typeof scope !== 'string' || !SAVED_VIEW_SCOPES.includes(scope as SavedViewScope)) {
    throw invalid('scope', `must be one of: ${SAVED_VIEW_SCOPES.join(', ')}`);
  }
  const name = viewName(body.name);
  const query = viewQuery(body.query);
  if (world.savedViews.filter((view) => view.own).length >= MAX_VIEWS_PER_USER) {
    throw conflict('You have the maximum number of saved views. Delete one first.');
  }
  const view: SavedView = {
    id: nextId(world, 'view'),
    scope,
    name,
    query,
    shared: body.shared === true,
    own: true,
    owner_name: DEMO_OWNER,
    created_at: iso(ctx.now),
  };
  world.savedViews.push(view);
  return { data: view };
}

export function updateSavedView(ctx: Ctx): Reply<SavedView> {
  const body = bodyObject(ctx);
  const view = ownView(ctx);
  const name = body.name === undefined || body.name === null ? null : viewName(body.name);
  const query = body.query === undefined || body.query === null ? null : viewQuery(body.query);
  if (name !== null) view.name = name;
  if (query !== null) view.query = query;
  if (typeof body.shared === 'boolean') view.shared = body.shared;
  return { data: view };
}

export function deleteSavedView(ctx: Ctx): Reply<undefined> {
  const view = ownView(ctx);
  ctx.world.savedViews.splice(ctx.world.savedViews.indexOf(view), 1);
  return { data: undefined };
}

// ---------------------------------------------------------------------------
// Search
// ---------------------------------------------------------------------------

const DEFAULT_PER_KIND = 5;
const MAX_PER_KIND = 20;

function textOf(...parts: (string | number | null | undefined)[]): string {
  return parts.filter((part) => part !== null && part !== undefined && part !== '').join(', ');
}

/** Nodes, targets, incidents, networks and staff accounts, in this order, like the server. */
export function search(ctx: Ctx): Reply<SearchResponse> {
  const { world } = ctx;
  const term = (ctx.query.text('q') ?? '').trim();
  const length = [...term].length;
  if (length < 2 || length > 100) throw invalid('q', 'must have 2 to 100 characters');
  const limit = Math.min(
    Math.max(Math.trunc(ctx.query.number('limit') ?? DEFAULT_PER_KIND), 1),
    MAX_PER_KIND,
  );
  const q = term.toLowerCase();
  const has = (...values: (string | number | null | undefined)[]): boolean =>
    values.some(
      (value) => value !== null && value !== undefined && String(value).toLowerCase().includes(q),
    );

  const results: SearchResult[] = [];
  const take = <T>(
    items: readonly T[],
    test: (item: T) => boolean,
    map: (item: T) => SearchResult,
  ): void => {
    const hits = items
      .filter(test)
      .map(map)
      .sort((a, b) => a.title.localeCompare(b.title));
    results.push(...hits.slice(0, limit));
  };

  take(
    world.nodes,
    (node) =>
      has(`${node.name} ${node.display_name} ${node.as_name ?? ''} ${node.city ?? ''}`) ||
      node.public_id === term ||
      node.id === term,
    (node) => ({
      kind: 'node',
      id: node.id,
      title: node.name,
      subtitle: textOf(node.status, node.display_name, node.city, node.country, node.as_name),
      href: `/nodes/${node.id}`,
    }),
  );
  take(
    world.targets,
    ({ admin }) => has(admin.name, admin.slug, admin.host),
    ({ admin }) => ({
      kind: 'target',
      id: admin.id,
      title: admin.name,
      subtitle: textOf(admin.category, admin.host, admin.status),
      href: `/targets/${admin.id}`,
    }),
  );
  const incidents = [...world.incidents].sort((a, b) => b.startMs - a.startMs);
  const incidentHits = incidents
    .filter(({ summary }) => has(summary.title) || summary.public_id === term.toUpperCase())
    .slice(0, limit)
    .map(({ summary }) => ({
      kind: 'incident',
      id: summary.id,
      title: summary.title,
      subtitle: textOf(summary.public_id, summary.status, `severity ${summary.severity}`),
      href: `/incidents/${summary.id}`,
    }));
  results.push(...incidentHits);
  results.push(...networkHits(world, term, limit));
  take(
    recordRows(world, ctx.now, 'users'),
    (user) => has(String(user.email), String(user.display_name)),
    (user) => ({
      kind: 'user',
      id: user.id,
      title: String(user.email),
      subtitle: textOf(String(user.display_name), String(user.role), String(user.status)),
      href: `/users/${user.id}`,
    }),
  );
  return { data: { query: term, results } };
}

/** By number ("3320", "AS3320") or by name. The hit leads to the nodes in that network. */
function networkHits(world: World, term: string, limit: number): SearchResult[] {
  const number = Number(term.toUpperCase().replace(/^AS/, ''));
  const q = term.toLowerCase();
  const found =
    Number.isInteger(number) && number > 0
      ? world.networks.filter((network) => network.asn === number)
      : world.networks
          .filter(
            (network) =>
              network.name.toLowerCase().includes(q) || network.org_name.toLowerCase().includes(q),
          )
          .sort((a, b) => a.asn - b.asn)
          .slice(0, limit);
  return found.map((network) => ({
    kind: 'asn',
    id: String(network.asn),
    title: `AS${network.asn} ${network.name}`,
    subtitle: textOf(network.org_name, network.country, network.network_type),
    href: `/nodes?asn=${network.asn}`,
  }));
}
