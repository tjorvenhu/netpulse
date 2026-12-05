/**
 * The demo fixture provider: a Transport that answers every path of the typed client from a
 * synthetic world instead of the network. Every envelope carries meta.demo = true.
 */

import type { ApiRequest, HttpMethod, Transport } from '../transport';
import type { Envelope, Meta } from '../types';
import { DEMO_WEB_COOKIE, type DemoOptions } from './contract';
import { ME_ACCOUNT_ROUTES } from './account-me';
import { USER_SAVED_VIEW_ROUTES } from './user-saved-views';
import { ACCOUNT_ROUTES } from './admin-accounts';
import { COMMUNITY_ADMIN_ROUTES } from './admin-community';
import { DATA_RIGHTS_ROUTES } from './data-rights';
import { INTEL_ROUTES } from './admin-intel';
import { PLATFORM_ROUTES } from './admin-platform';
import { QueryReader, unknownRoute, type Ctx, type Handler, type TextHandler } from './http';
import { document, DOCUMENT_RESOURCES, RECORD_RESOURCES, records } from './records';
import * as explore from './explore';
import { OPERATOR_TOKEN_ROUTES } from './operator-tokens';
import { SERVER_UPDATE_ROUTES } from './server-update';
import { OPS_NODES_ROUTES } from './ops-nodes';
import { OPS_PLANNING_ROUTES } from './ops-planning';
import { OPS_TARGETS_ROUTES } from './ops-targets';
import { ORGANIZATION_ROUTES } from './organizations';
import { PASSKEY_ADMIN_OPEN, PASSKEY_ROUTES } from './passkeys';
import { DEFAULT_SEED, iso } from './rng';
import * as admin from './routes-admin';
import * as community from './routes-community';
import * as pub from './routes-public';
import * as views from './saved-views';
import * as session from './session';
import { getWorld, syncWorld } from './world';

export * from './contract';
export { openDemoStream } from './stream';

const PUBLIC = '/api/v1';
const ADMIN = '/api/admin/v1';

interface Route<H> {
  method: HttpMethod;
  segments: string[];
  handler: H;
}

const routes: Route<Handler>[] = [];
const textRoutes: Route<TextHandler>[] = [];

function split(path: string): string[] {
  return path.split('/').filter((segment) => segment !== '');
}

function route(method: HttpMethod, pattern: string, handler: Handler): void {
  routes.push({ method, segments: split(pattern), handler });
}

function textRoute(method: HttpMethod, pattern: string, handler: TextHandler): void {
  textRoutes.push({ method, segments: split(pattern), handler });
}

// Public API. A fixed segment must stand before a pattern that would also match it.
route('GET', `${PUBLIC}/meta`, pub.siteMeta);
route('GET', `${PUBLIC}/status`, pub.status);
route('GET', `${PUBLIC}/overview`, pub.overview);
route('GET', `${PUBLIC}/globe`, pub.globe);
route('GET', `${PUBLIC}/replay`, pub.replay);
route('GET', `${PUBLIC}/timeseries/:metric`, pub.timeseries);
route('GET', `${PUBLIC}/incidents`, pub.incidents);
route('GET', `${PUBLIC}/incidents/:id`, pub.incident);
route('GET', `${PUBLIC}/countries`, pub.countries);
route('GET', `${PUBLIC}/countries/:code`, pub.country);
route('GET', `${PUBLIC}/networks`, pub.networks);
route('GET', `${PUBLIC}/networks/:asn`, pub.network);
route('GET', `${PUBLIC}/dns`, pub.dnsList);
route('GET', `${PUBLIC}/dns/:slug`, pub.dnsDetail);
route('GET', `${PUBLIC}/cloud`, pub.cloudList);
route('GET', `${PUBLIC}/services`, pub.serviceList);
route('GET', `${PUBLIC}/targets/:slug`, pub.publicTarget);
route('GET', `${PUBLIC}/ixps`, pub.ixpList);
route('GET', `${PUBLIC}/ixps/:slug`, pub.ixpDetail);
route('GET', `${PUBLIC}/coverage`, pub.coverage);
route('GET', `${PUBLIC}/probes`, pub.probes);
route('GET', `${PUBLIC}/anchors`, pub.anchors);
route('GET', `${PUBLIC}/routing/events`, pub.routingEventList);
route('GET', `${PUBLIC}/routing/stats`, pub.routingStats);
route('GET', `${PUBLIC}/latency-matrix`, pub.latencyMatrix);
route('GET', `${PUBLIC}/measurements`, explore.measurements);
textRoute('GET', `${PUBLIC}/incidents.rss`, pub.incidentsRss);

// Public API: accounts.
route('POST', `${PUBLIC}/auth/login`, session.webLogin);
route('POST', `${PUBLIC}/auth/register`, session.webRegister);
route('POST', `${PUBLIC}/auth/verify-email`, session.webVerifyEmail);
route('POST', `${PUBLIC}/auth/password/forgot`, session.webPasswordForgot);
route('POST', `${PUBLIC}/auth/password/reset`, session.webPasswordReset);
route('POST', `${PUBLIC}/auth/password/change`, session.webPasswordChange);
route('POST', `${PUBLIC}/auth/mfa/verify`, session.webMfaVerify);
route('POST', `${PUBLIC}/auth/mfa/setup`, session.webMfaSetup);
route('POST', `${PUBLIC}/auth/mfa/enable`, session.webMfaEnable);
route('POST', `${PUBLIC}/auth/mfa/disable`, session.webMfaDisable);
route('POST', `${PUBLIC}/auth/mfa/recovery-codes`, session.webMfaRecoveryCodes);
route('GET', `${PUBLIC}/auth/sessions`, session.webSessionList);
route('DELETE', `${PUBLIC}/auth/sessions/:id`, session.webSessionRevoke);
route('POST', `${PUBLIC}/auth/logout`, session.webLogout);
route('GET', `${PUBLIC}/me`, session.webSession);
route('GET', `${PUBLIC}/me/export`, session.webExport);
// Data rights (data-rights.ts) on both sites. Before the community routes: it serves
// DELETE /me/contributor/nodes/{id} with the erase_measurements option.
for (const [method, pattern, handler] of [...DATA_RIGHTS_ROUTES, ...ME_ACCOUNT_ROUTES]) route(method, pattern, handler);
for (const [method, pattern, handler] of USER_SAVED_VIEW_ROUTES) route(method, pattern, handler);

// Passkeys and the second factor on both sites, organizations on both sites.
for (const [method, pattern, handler] of [...PASSKEY_ROUTES, ...ORGANIZATION_ROUTES]) route(method, pattern, handler);

// Public API: community.
route('GET', `${PUBLIC}/community`, community.communityOverview);
route('GET', `${PUBLIC}/community/leaderboard`, community.leaderboard);
route('GET', `${PUBLIC}/community/contributors/:handle`, community.publicContributor);
route('GET', `${PUBLIC}/community/achievements`, community.achievements);
route('GET', `${PUBLIC}/community/coverage-map`, community.coverageMap);
route('GET', `${PUBLIC}/community/needs`, community.needs);
route('GET', `${PUBLIC}/community/needs/:id`, community.need);

// Public API: the signed-in contributor.
route('GET', `${PUBLIC}/me/contributor`, community.dashboard);
route('PUT', `${PUBLIC}/me/contributor/profile`, community.saveProfile);
route('DELETE', `${PUBLIC}/me/contributor/profile`, community.deleteProfile);
route('GET', `${PUBLIC}/me/contributor/export`, community.exportMine);
route('GET', `${PUBLIC}/me/contributor/nodes`, community.myNodeList);
route('POST', `${PUBLIC}/me/contributor/nodes/claim`, community.claimNode);
route('GET', `${PUBLIC}/me/contributor/nodes/:id`, community.myNode);
route('PATCH', `${PUBLIC}/me/contributor/nodes/:id`, community.updateMyNode);
route('DELETE', `${PUBLIC}/me/contributor/nodes/:id`, community.retireMyNode);
route('POST', `${PUBLIC}/me/contributor/pledges`, community.createPledge);
route('DELETE', `${PUBLIC}/me/contributor/pledges/:need_id`, community.withdrawPledge);

// Admin API: session.
route('POST', `${ADMIN}/auth/login`, session.adminLogin);
route('POST', `${ADMIN}/auth/mfa/verify`, session.adminMfaVerify);
route('POST', `${ADMIN}/auth/logout`, session.adminLogout);
route('GET', `${ADMIN}/session`, session.adminSession);
route('POST', `${ADMIN}/auth/password/change`, session.adminPasswordChange);
route('POST', `${ADMIN}/auth/mfa/setup`, session.adminMfaSetup);
route('POST', `${ADMIN}/auth/mfa/enable`, session.adminMfaEnable);
route('POST', `${ADMIN}/auth/mfa/recovery-codes`, session.adminMfaRecoveryCodes);

// Admin API: typed modules. They stand before the older handlers below and win where both match.
for (const [method, pattern, handler] of [
  ...INTEL_ROUTES,
  ...PLATFORM_ROUTES,
  ...COMMUNITY_ADMIN_ROUTES,
  ...ACCOUNT_ROUTES,
  ...OPERATOR_TOKEN_ROUTES,
  ...SERVER_UPDATE_ROUTES,
]) {
  route(method, pattern, handler);
}

// Admin API: overview, fleet, measurements.
route('GET', `${ADMIN}/overview`, admin.overview);
route('GET', `${ADMIN}/system/health`, admin.health);
route('POST', `${ADMIN}/system/instances/:instance/retire`, admin.retireInstance);
route('GET', `${ADMIN}/search`, views.search);
route('GET', `${ADMIN}/nodes`, admin.nodes);
textRoute('GET', `${ADMIN}/nodes/export.csv`, admin.nodesCsv);
route('POST', `${ADMIN}/nodes/bulk`, admin.nodesBulk);
route('GET', `${ADMIN}/nodes/:id`, admin.node);
route('POST', `${ADMIN}/nodes/:id/actions`, admin.nodeAction);
route('GET', `${ADMIN}/nodes/:id/events`, admin.nodeEvents);
route('GET', `${ADMIN}/nodes/:id/assignments`, admin.nodeAssignments);
route('GET', `${ADMIN}/nodes/:id/measurements`, admin.nodeMeasurementList);
route('GET', `${ADMIN}/nodes/:id/metrics`, admin.nodeMetricSeries);
route('GET', `${ADMIN}/coverage`, admin.coverage);
route('GET', `${ADMIN}/geo/cities`, admin.geoCities);
route('GET', `${ADMIN}/measurements`, admin.measurements);
route('GET', `${ADMIN}/plans`, admin.plans);
route('POST', `${ADMIN}/plans/simulate`, admin.simulatePlan);
route('GET', `${ADMIN}/plans/:id`, admin.plan);
route('POST', `${ADMIN}/plans/:id/activate`, admin.activatePlan);
route('POST', `${ADMIN}/plans/:id/pause`, admin.pausePlan);
route('GET', `${ADMIN}/scheduler`, admin.scheduler);
route('POST', `${ADMIN}/scheduler/run`, admin.schedulerRun);
route('POST', `${ADMIN}/scheduler/emergency-stop`, admin.schedulerStop);
route('POST', `${ADMIN}/scheduler/resume`, admin.schedulerResume);

// Admin API: registry, incidents, routing, saved views.
route('GET', `${ADMIN}/targets`, admin.targets);
route('GET', `${ADMIN}/targets/pending`, admin.pendingTargets);
route('GET', `${ADMIN}/targets/:id`, admin.target);
route('POST', `${ADMIN}/targets/:id/review`, admin.reviewTarget);
route('POST', `${ADMIN}/targets/:id/validate`, admin.validateTarget);
route('GET', `${ADMIN}/incidents`, admin.incidents);
route('GET', `${ADMIN}/incidents/:id`, admin.incident);
route('GET', `${ADMIN}/routing/events`, pub.routingEventList);
route('GET', `${ADMIN}/saved-views`, views.savedViews);
route('POST', `${ADMIN}/saved-views`, views.createSavedView);
route('PATCH', `${ADMIN}/saved-views/:id`, views.updateSavedView);
route('DELETE', `${ADMIN}/saved-views/:id`, views.deleteSavedView);

// Admin API: community.
route('GET', `${ADMIN}/community/contributors`, community.adminContributors);
route('GET', `${ADMIN}/community/contributors/:user_id`, community.adminContributorDetail);
route('POST', `${ADMIN}/community/contributors/:user_id/achievements`, community.adminAchievementAction);
route('POST', `${ADMIN}/community/contributors/:user_id/moderation`, community.adminModeration);
route('GET', `${ADMIN}/community/achievements`, community.adminAchievements);
route('GET', `${ADMIN}/community/settings`, community.adminSettings);
route('PATCH', `${ADMIN}/community/settings`, community.updateAdminSettings);
route('GET', `${ADMIN}/community/needs`, community.adminNeeds);
route('POST', `${ADMIN}/community/recompute`, community.recompute);
route('GET', `${ADMIN}/community/stats`, community.communityStats);

// Admin API: operations and measurement planning (ops-*.ts). Before the generic lists, which
// serve some of the same paths with untyped rows.
for (const [method, path, handler] of [...OPS_NODES_ROUTES, ...OPS_PLANNING_ROUTES, ...OPS_TARGETS_ROUTES]) {
  route(method, `${ADMIN}${path}`, handler);
}

// Admin API: lists and documents without a typed shape in the contract (records.ts).
for (const resource of RECORD_RESOURCES) route('GET', `${ADMIN}/${resource}`, records(resource));
for (const resource of DOCUMENT_RESOURCES) route('GET', `${ADMIN}/${resource}`, document(resource));

/**
 * Admin paths that work without a verified session: they create, read or end it, or complete a
 * first sign-in. Their handlers check the session themselves.
 */
const ADMIN_OPEN = new Set([
  `${ADMIN}/auth/login`,
  `${ADMIN}/auth/mfa/verify`,
  `${ADMIN}/auth/logout`,
  `${ADMIN}/session`,
  `${ADMIN}/auth/password/change`,
  `${ADMIN}/auth/mfa/setup`,
  `${ADMIN}/auth/mfa/enable`,
  ...PASSKEY_ADMIN_OPEN,
]);

function guard(path: string, options: DemoOptions): void {
  if (path.startsWith(`${ADMIN}/`)) {
    if (!ADMIN_OPEN.has(path)) session.requireAdmin(options);
  } else if (path === `${PUBLIC}/me` || path.startsWith(`${PUBLIC}/me/`)) {
    session.requireWeb(options);
  }
}

function match<H>(table: Route<H>[], method: HttpMethod, path: string): { handler: H; params: Record<string, string> } | null {
  const segments = split(path);
  for (const entry of table) {
    if (entry.method !== method || entry.segments.length !== segments.length) continue;
    const params: Record<string, string> = {};
    let fits = true;
    for (let i = 0; i < segments.length && fits; i += 1) {
      const pattern = entry.segments[i] ?? '';
      const value = segments[i] ?? '';
      if (pattern.startsWith(':')) {
        try {
          params[pattern.slice(1)] = decodeURIComponent(value);
        } catch {
          params[pattern.slice(1)] = value;
        }
      } else if (pattern !== value) fits = false;
    }
    if (fits) return { handler: entry.handler, params };
  }
  return null;
}

function abortError(): Error {
  return typeof DOMException === 'undefined'
    ? Object.assign(new Error('The request was aborted.'), { name: 'AbortError' })
    : new DOMException('The request was aborted.', 'AbortError');
}

export function createDemoTransport(options: DemoOptions = {}): Transport {
  const clock = options.now ?? Date.now;
  const seed = options.seed ?? DEFAULT_SEED;
  const latency = options.latencyMs ?? 0;

  async function run<H, R>(table: Route<H>[], request: ApiRequest, call: (handler: H, ctx: Ctx) => R): Promise<R> {
    if (latency > 0) await new Promise((resolve) => setTimeout(resolve, latency));
    if (request.signal?.aborted) throw abortError();
    const now = clock();
    guard(request.path, options);
    const found = match(table, request.method, request.path);
    if (!found) throw unknownRoute(request.method, request.path);
    const world = getWorld(seed, now);
    syncWorld(world, now);
    return call(found.handler, {
      world,
      now,
      method: request.method,
      path: request.path,
      params: found.params,
      query: new QueryReader(request.query),
      body: request.body,
      options,
      signedIn: session.readSession(options, DEMO_WEB_COOKIE) === 'ok',
    });
  }

  return {
    request<T>(request: ApiRequest): Promise<Envelope<T>> {
      return run(routes, request, (handler, ctx) => {
        const reply = handler(ctx);
        const meta: Meta = { generated_at: iso(ctx.now), ...reply.meta, demo: true };
        // The round trip through JSON gives the caller its own copy, as a response body would.
        const data = reply.data === undefined ? undefined : (JSON.parse(JSON.stringify(reply.data)) as unknown);
        const envelope: Envelope<T> = { data: data as T, meta };
        if (reply.page) envelope.page = reply.page;
        return envelope;
      });
    },
    text(request: ApiRequest): Promise<string> {
      return run(textRoutes, request, (handler, ctx) => handler(ctx));
    },
  };
}
