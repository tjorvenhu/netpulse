import 'server-only';

import { cache } from 'react';
import { headers } from 'next/headers';

import { readServerConfig, toPublicConfig, type ServerConfig } from '@netpulse/api-client';
import { createServerApiClient } from '@netpulse/api-client/server';

/** Configuration from the environment. Read per request, so one image fits every environment. */
export function getConfig(): ServerConfig {
  return readServerConfig();
}

export function getPublicConfig() {
  return toPublicConfig(getConfig());
}

/**
 * The API client for server components. One per request: it forwards the session cookie of
 * the visitor to the API.
 */
export const getApi = cache(async () => {
  const requestHeaders = await headers();
  return createServerApiClient({
    cookie: requestHeaders.get('cookie') ?? undefined,
    forwardedFor: requestHeaders.get('x-forwarded-for') ?? undefined,
    origin: getConfig().publicUrl,
  });
});

/** Site metadata (brand, links, attributions). Fetched once per request. */
export const getSiteMeta = cache(async () => {
  const api = await getApi();
  try {
    return (await api.public.meta()).data;
  } catch {
    return null;
  }
});
