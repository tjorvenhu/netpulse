import { createApiClient, type ApiClient } from './client';
import { isDemoMode } from './config';
import { createLazyDemoTransport } from './demo/lazy';
import { toApiError } from './errors';
import { createHttpTransport } from './transport';
import type { Envelope, Problem } from './types';

export * from './types';
export * from './types-additions';
export type * from './types-community';
export type * from './types-admin-ops';
export type * from './types-ops';
export * from './client-ops';
/**
 * The shapes the server sends today, generated from its Go types (types-admin.ts,
 * types-public.ts). Namespaces, because SavedView, SearchResult, LatencyMatrix and LoginRequest
 * exist above as well. SavedView and SearchResult still differ from the server's shape,
 * LatencyMatrix is re-exported from types-public.ts.
 */
export type * as AdminWire from './types-admin';
export type * as PublicWire from './types-public';
export type {
  Export as AccountExport,
  MFADisableRequest,
  MFAEnabledResponse,
  MFAStatus,
  MyInvitation,
  Organization,
  OrganizationDetail,
  OrganizationInvitation,
  OrganizationMember,
  OrganizationNode,
  OrganizationToken,
  OrganizationTokenCreated,
  Passkey,
  PasskeyOptions,
  PasskeyRegistered,
  PublicOrganization,
  RecoveryCodesResponse,
  RegisterRequest,
  SessionView,
  StatusResponse,
  TOTPSetup,
} from './types-public';
export type {
  AdminOrganization,
  AdminOrganizationDetail,
  AdminOrganizationMember,
  AdminOrganizationNode,
} from './types-admin';
export * from './webauthn';
export * from './client';
export * from './client-admin-ops';
export * from './errors';
export * from './transport';
export * from './stream';
export {
  isDemoMode,
  readServerConfig,
  toPublicConfig,
  type PublicConfig,
  type ServerConfig,
} from './config';
export {
  DEMO_ADMIN_COOKIE,
  DEMO_LOGIN_EMAIL,
  DEMO_LOGIN_PASSWORD,
  DEMO_MFA_CODE,
  DEMO_WEB_COOKIE,
  type DemoOptions,
  type DemoSessionState,
} from './demo/contract';
export { createLazyDemoTransport };

let browserClient: ApiClient | null = null;

/**
 * The client for client components. Requests go to the relative /api/... path (same origin,
 * through the rewrite of the app), or to the fixture provider in demo mode.
 * Server components use createServerApiClient() from "@netpulse/api-client/server".
 */
export function getApiClient(): ApiClient {
  browserClient ??= createApiClient(isDemoMode ? createLazyDemoTransport() : createHttpTransport());
  return browserClient;
}

export type Settled<T> =
  | { ok: true; envelope: Envelope<T>; problem?: undefined }
  | { ok: false; problem: Problem; envelope?: undefined };

/**
 * Awaits an API call without throwing. For server components that render an error state in
 * place and pass the problem to a client component:
 *
 *   const overview = await settle(api.public.overview());
 *   if (!overview.ok) return <ErrorState problem={overview.problem} />;
 */
export async function settle<T>(call: Promise<Envelope<T>>): Promise<Settled<T>> {
  try {
    return { ok: true, envelope: await call };
  } catch (error) {
    return { ok: false, problem: toApiError(error).problem };
  }
}
