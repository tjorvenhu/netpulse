import 'server-only';

import { cache } from 'react';
import { headers } from 'next/headers';

import { readServerConfig, settle, type ServerConfig } from '@netpulse/api-client';
import { createServerApiClient } from '@netpulse/api-client/server';

/** Configuration from the environment. Read per request, so one image fits every environment. */
export function getConfig(): ServerConfig {
  return readServerConfig();
}

/**
 * The API client for server components. One per request: it forwards the session cookie of
 * the operator to the API.
 */
export const getApi = cache(async () => {
  const requestHeaders = await headers();
  return createServerApiClient({
    cookie: requestHeaders.get('cookie') ?? undefined,
    forwardedFor: requestHeaders.get('x-forwarded-for') ?? undefined,
    origin: getConfig().adminUrl,
  });
});

/** The session of the request (GET /api/admin/v1/session). Asked once per request. */
export const getSession = cache(async () => {
  const api = await getApi();
  return settle(api.admin.auth.session());
});
