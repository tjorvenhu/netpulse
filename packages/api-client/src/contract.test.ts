import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { createApiClient, type AdminDocumentResource, type AdminRecordResource } from './client';
import { COMMUNITY_ROUTES, GENERIC_ROUTES, OPENAPI_ROUTES } from './contract-routes';
import type { ApiRequest, Transport } from './transport';

/**
 * Every function of the typed client calls a route the server mounts, with its method.
 * The routes come from backend/api/openapi.yaml (generated from the mounted routes) and, for the
 * community module that mounts its own, from the Go sources of backend/internal/community.
 * contract.test-d.ts checks the query, body and answer types of the same functions.
 */

const root = join(dirname(fileURLToPath(import.meta.url)), '../../..');

/** "GET /api/v1/x/{}" for "GET /api/v1/x/{id}": parameter names do not matter for the match. */
const shape = (route: string) => route.replace(/\{[^}]+\}/g, '{}');

function openApiRoutes(): Set<string> {
  const yaml = readFileSync(join(root, 'backend/api/openapi.yaml'), 'utf8');
  const out = new Set<string>();
  let path: string | null = null;
  for (const line of yaml.split(/\r?\n/)) {
    const p = /^ {2}(\/api\/\S+):$/.exec(line);
    if (p) {
      path = p[1] ?? null;
      continue;
    }
    const m = /^ {4}(get|post|put|patch|delete):$/.exec(line);
    if (m && path) out.add(`${(m[1] ?? '').toUpperCase()} ${path}`);
    else if (/^\S/.test(line)) path = null;
  }
  return out;
}

/**
 * Routes of mux.Handle("METHOD /api/...") and mux.Handle("METHOD "+prefix+"/...") calls. The
 * community module writes its admin prefix as a constant or a parameter named a or base.
 */
function communityRoutes(): Set<string> {
  const dir = join(root, 'backend/internal/community');
  const out = new Set<string>();
  for (const file of readdirSync(dir)) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue;
    const source = readFileSync(join(dir, file), 'utf8');
    for (const m of source.matchAll(/mux\.Handle(?:Func)?\("(GET|POST|PUT|PATCH|DELETE) (\/api\/[^"]+)"/g)) {
      out.add(`${m[1]} ${m[2]}`);
    }
    for (const m of source.matchAll(/mux\.Handle(?:Func)?\("(GET|POST|PUT|PATCH|DELETE) "\s*\+\s*(?:a|base)\s*\+\s*"([^"]*)"/g)) {
      out.add(`${m[1]} /api/admin/v1/community${m[2]}`);
    }
  }
  return out;
}

const SENTINEL = '__param__';

type AnyFn = (...args: unknown[]) => Promise<unknown>;

/** Calls the function at a dotted name with a placeholder for every argument and returns the request. */
async function requestOf(name: string, ...args: unknown[]): Promise<string> {
  let last: ApiRequest | null = null;
  const transport: Transport = {
    request: (request) => {
      last = request;
      return Promise.resolve({ data: null, meta: {} } as never);
    },
    text: (request) => {
      last = request;
      return Promise.resolve('');
    },
  };
  let target: unknown = createApiClient(transport);
  for (const part of name.split('.')) target = (target as Record<string, unknown>)[part];
  if (typeof target !== 'function') throw new Error(`${name} is not a function of the client`);
  await (target as AnyFn)(...(args.length > 0 ? args : [SENTINEL, SENTINEL, SENTINEL]));
  const request = last as ApiRequest | null;
  if (!request) throw new Error(`${name} made no request`);
  return `${request.method} ${request.path.split(SENTINEL).join('{}')}`;
}

describe('client routes', () => {
  const documented = openApiRoutes();
  const community = communityRoutes();

  it('reads both route lists', () => {
    expect(documented.size).toBeGreaterThan(100);
    expect(community.size).toBeGreaterThan(20);
  });

  it.each(Object.entries(OPENAPI_ROUTES))('%s calls %s', async (name, route) => {
    expect(documented.has(route), `${route} is not in backend/api/openapi.yaml`).toBe(true);
    expect(await requestOf(name)).toBe(shape(route));
  });

  it.each(Object.entries(COMMUNITY_ROUTES))('%s calls %s', async (name, route) => {
    expect(community.has(route), `${route} is not mounted by backend/internal/community`).toBe(true);
    expect(documented.has(route), `${route} is in openapi.yaml now: move it to OPENAPI_ROUTES`).toBe(false);
    expect(await requestOf(name)).toBe(shape(route));
  });

  const records = [
    'node-groups',
    'policies',
    'enrollment-tokens',
    'regions',
    'networks',
    'jobs',
    'campaigns',
    'assignments',
    'providers',
    'entities',
    'blocklist',
    'discovery/sources',
    'discovery/runs',
    'anomalies',
    'routing/watchlist',
    'external-status',
    'releases',
    'rollouts',
    'queues',
    'logs',
    'registrations',
    'reports',
    'users',
    'roles',
    'api-keys',
    'audit-logs',
    'notifications/channels',
    'notifications/rules',
  ] as const satisfies readonly AdminRecordResource[];
  const documents = [
    'correlation',
    'pipeline',
    'storage',
    'settings',
    'trust',
    'community/stats',
  ] as const satisfies readonly AdminDocumentResource[];
  // Both lists name every member of their union.
  const complete: [
    Exclude<AdminRecordResource, (typeof records)[number]>,
    Exclude<AdminDocumentResource, (typeof documents)[number]>,
  ] extends [never, never]
    ? true
    : false = true;

  it.each([
    ...records.map((resource) => ['admin.records', resource] as const),
    ...documents.map((resource) => ['admin.document', resource] as const),
  ])('%s(%s) calls a mounted route', async (name, resource) => {
    expect(complete).toBe(true);
    expect(GENERIC_ROUTES[name]).toBe('GET /api/admin/v1/{resource}');
    const route = await requestOf(name, resource);
    expect(route).toBe(`GET /api/admin/v1/${resource}`);
    expect(documented.has(route) || community.has(route), `${route} is not mounted`).toBe(true);
  });
});
