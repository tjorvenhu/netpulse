import { errorFromResponse, invalidResponseError, networkError } from './errors';
import type { Envelope } from './types';

export type HttpMethod = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE';
export type QueryValue =
  | string
  | number
  | boolean
  | null
  | undefined
  | readonly (string | number)[];
export type Query = Record<string, QueryValue>;

export interface ApiRequest {
  method: HttpMethod;
  /** Path with the surface prefix, e.g. "/api/v1/overview". */
  path: string;
  query?: Query | undefined;
  body?: unknown;
  signal?: AbortSignal | undefined;
}

/**
 * Where requests go. Two implementations: HTTP (transport.ts) and the demo fixture provider
 * (demo/). The typed client (client.ts) does not know which one it talks to.
 */
export interface Transport {
  /** JSON endpoints. Resolves with the envelope, rejects with an ApiError. */
  request<T>(request: ApiRequest): Promise<Envelope<T>>;
  /** Text endpoints (CSV export, RSS). Resolves with the body, rejects with an ApiError. */
  text(request: ApiRequest): Promise<string>;
}

/** Serializes a query. Arrays become comma separated values, null and undefined are skipped. */
export function buildQuery(query: Query | undefined): string {
  if (!query) return '';
  const params = new URLSearchParams();
  for (const key of Object.keys(query).sort()) {
    const value = query[key];
    if (value === null || value === undefined || value === '') continue;
    if (Array.isArray(value)) {
      if (value.length > 0) params.set(key, value.join(','));
    } else {
      params.set(key, String(value));
    }
  }
  const text = params.toString();
  return text ? `?${text}` : '';
}

export interface HttpTransportOptions {
  /** Empty for the browser (relative /api/... through the rewrite), absolute on the server. */
  baseUrl?: string;
  /** Extra request headers, e.g. the forwarded Cookie on the server. */
  headers?: Record<string, string>;
  credentials?: RequestCredentials;
  fetch?: typeof fetch;
}

const MUTATING: ReadonlySet<HttpMethod> = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

export function createHttpTransport(options: HttpTransportOptions = {}): Transport {
  const baseUrl = (options.baseUrl ?? '').replace(/\/+$/, '');
  const doFetch = options.fetch ?? globalThis.fetch.bind(globalThis);

  async function send(request: ApiRequest, accept: string): Promise<Response> {
    const headers: Record<string, string> = { Accept: accept, ...options.headers };
    let body: string | undefined;
    if (request.body !== undefined) {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(request.body);
    }
    // The API accepts a mutation only with this header and a matching Origin.
    if (MUTATING.has(request.method)) headers['X-NP-CSRF'] = '1';

    const init: RequestInit = {
      method: request.method,
      headers,
      credentials: options.credentials ?? 'same-origin',
      cache: 'no-store',
    };
    if (body !== undefined) init.body = body;
    if (request.signal) init.signal = request.signal;

    let response: Response;
    try {
      response = await doFetch(`${baseUrl}${request.path}${buildQuery(request.query)}`, init);
    } catch (cause) {
      if (cause instanceof Error && cause.name === 'AbortError') throw cause;
      throw networkError(cause);
    }
    if (!response.ok) {
      let parsed: unknown;
      try {
        parsed = await response.json();
      } catch {
        parsed = undefined;
      }
      throw errorFromResponse(
        response.status,
        response.statusText,
        parsed,
        response.headers.get('Retry-After'),
      );
    }
    return response;
  }

  return {
    async request<T>(request: ApiRequest): Promise<Envelope<T>> {
      const response = await send(request, 'application/json, application/problem+json');
      if (response.status === 204) {
        return { data: undefined as T, meta: { generated_at: new Date().toISOString() } };
      }
      let parsed: unknown;
      try {
        parsed = await response.json();
      } catch {
        throw invalidResponseError(response.status, 'The response body is not JSON.');
      }
      if (
        typeof parsed !== 'object' ||
        parsed === null ||
        !('data' in parsed) ||
        typeof (parsed as Envelope<T>).meta !== 'object' ||
        (parsed as Envelope<T>).meta === null
      ) {
        throw invalidResponseError(response.status, 'The response is not an envelope with data and meta.');
      }
      return parsed as Envelope<T>;
    },
    async text(request: ApiRequest): Promise<string> {
      const response = await send(request, 'text/csv, text/plain, application/xml, */*');
      return response.text();
    },
  };
}
