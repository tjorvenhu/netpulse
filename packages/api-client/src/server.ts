import { createApiClient, type ApiClient } from './client';
import { readServerConfig } from './config';
import { createLazyDemoTransport } from './demo/lazy';
import { createHttpTransport } from './transport';

export interface ServerClientOptions {
  /** Cookie header of the incoming request. Forwarded so the API sees the session. */
  cookie?: string | undefined;
  /** Origin of the app, sent as Origin on mutations (the API checks it). */
  origin?: string | undefined;
}

/**
 * The client for server components, route handlers and server actions. Talks to
 * NETPULSE_API_INTERNAL_URL with the session cookie of the request, or to the fixture provider
 * in demo mode. Create one per request.
 */
export function createServerApiClient(options: ServerClientOptions = {}): ApiClient {
  const config = readServerConfig();
  if (config.demo) {
    return createApiClient(createLazyDemoTransport({ getCookie: () => options.cookie ?? '' }));
  }
  const headers: Record<string, string> = {};
  if (options.cookie) headers.Cookie = options.cookie;
  if (options.origin) headers.Origin = options.origin;
  return createApiClient(
    createHttpTransport({ baseUrl: config.apiInternalUrl, headers, credentials: 'omit' }),
  );
}
