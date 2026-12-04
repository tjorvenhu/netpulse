import { afterEach, describe, expect, it, vi } from 'vitest';

import { createApiClient } from './client';
import { ApiError } from './errors';
import { createServerApiClient } from './server';
import { buildQuery, createHttpTransport, type HttpMethod, type Query } from './transport';
import type { Envelope } from './types';

const META = { generated_at: '2026-12-04T10:00:00Z' };

interface ResponseOptions {
  status?: number;
  statusText?: string;
  headers?: Record<string, string>;
}

function jsonResponse(body: unknown, options: ResponseOptions = {}): Response {
  return new Response(JSON.stringify(body), {
    status: options.status ?? 200,
    statusText: options.statusText ?? '',
    headers: { 'Content-Type': 'application/json', ...options.headers },
  });
}

/** A fetch that records its calls and answers with a fresh response each time. */
function stubFetch(respond: () => Response = () => jsonResponse({ data: null, meta: META })) {
  const mock = vi.fn<typeof fetch>(() => Promise.resolve(respond()));
  const call = (index = 0) => {
    const entry = mock.mock.calls[index];
    if (!entry) throw new Error(`fetch call ${index} did not happen`);
    const [url, init] = entry;
    return {
      url: String(url),
      init: init ?? {},
      headers: (init?.headers ?? {}) as Record<string, string>,
    };
  };
  return { fetch: mock, call };
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

describe('buildQuery', () => {
  const cases: { name: string; query: Query | undefined; expected: string }[] = [
    { name: 'no query', query: undefined, expected: '' },
    { name: 'an empty query', query: {}, expected: '' },
    { name: 'a string', query: { q: 'telekom' }, expected: '?q=telekom' },
    { name: 'keys in a stable order', query: { sort: '-name', limit: 50 }, expected: '?limit=50&sort=-name' },
    { name: 'a string array as one comma separated value', query: { status: ['confirmed', 'monitoring'] }, expected: '?status=confirmed%2Cmonitoring' },
    { name: 'a number array', query: { asn: [3320, 1299] }, expected: '?asn=3320%2C1299' },
    { name: 'an empty array as nothing', query: { status: [] }, expected: '' },
    { name: 'undefined as nothing', query: { cursor: undefined, limit: 20 }, expected: '?limit=20' },
    { name: 'null as nothing', query: { cursor: null, limit: 20 }, expected: '?limit=20' },
    { name: 'an empty string as nothing', query: { q: '', limit: 20 }, expected: '?limit=20' },
    { name: 'booleans as true and false', query: { ipv6: true, success: false }, expected: '?ipv6=true&success=false' },
    { name: 'numbers, zero included', query: { limit: 0, asn: 64512, ratio: 0.5 }, expected: '?asn=64512&limit=0&ratio=0.5' },
    { name: 'reserved characters escaped', query: { q: 'a b&c=d' }, expected: '?q=a+b%26c%3Dd' },
  ];

  it.each(cases)('serializes $name', ({ query, expected }) => {
    expect(buildQuery(query)).toBe(expected);
  });

  it('produces a value the server reads back as a comma separated list', () => {
    const text = buildQuery({ country: ['DE', 'FR'], asn: [1, 2] });
    const params = new URLSearchParams(text);
    expect(params.get('country')).toBe('DE,FR');
    expect(params.get('asn')).toBe('1,2');
  });
});

describe('createHttpTransport in the browser', () => {
  it('sends a GET to the relative path with same-origin credentials', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({ method: 'GET', path: '/api/v1/overview' });

    expect(fetch).toHaveBeenCalledTimes(1);
    expect(call().url).toBe('/api/v1/overview');
    expect(call().init.method).toBe('GET');
    expect(call().init.credentials).toBe('same-origin');
    expect(call().init.cache).toBe('no-store');
    expect(call().headers.Accept).toBe('application/json, application/problem+json');
  });

  const methods: { method: HttpMethod; csrf: boolean }[] = [
    { method: 'GET', csrf: false },
    { method: 'POST', csrf: true },
    { method: 'PUT', csrf: true },
    { method: 'PATCH', csrf: true },
    { method: 'DELETE', csrf: true },
  ];

  it.each(methods)('$method carries X-NP-CSRF: $csrf', async ({ method, csrf }) => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({ method, path: '/api/v1/thing' });

    expect(call().init.method).toBe(method);
    if (csrf) {
      expect(call().headers['X-NP-CSRF']).toBe('1');
    } else {
      expect(call().headers).not.toHaveProperty('X-NP-CSRF');
    }
  });

  it('sends the CSRF header on a mutating text request too', async () => {
    const { fetch, call } = stubFetch(() => new Response('ok'));
    await createHttpTransport({ fetch }).text({ method: 'POST', path: '/api/v1/thing' });
    expect(call().headers['X-NP-CSRF']).toBe('1');
  });

  it('appends the serialized query to the path', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({
      method: 'GET',
      path: '/api/v1/incidents',
      query: { status: ['confirmed', 'monitoring'], limit: 50, cursor: null, from: undefined },
    });
    expect(call().url).toBe('/api/v1/incidents?limit=50&status=confirmed%2Cmonitoring');
  });

  it('sends a body as JSON with the content type', async () => {
    const { fetch, call } = stubFetch();
    const body = { email: 'ops@example.org', password: 'correct horse' };
    await createHttpTransport({ fetch }).request({ method: 'POST', path: '/api/v1/auth/login', body });

    expect(call().headers['Content-Type']).toBe('application/json');
    expect(call().init.body).toBe(JSON.stringify(body));
  });

  it('sends neither a body nor a content type without a body', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({ method: 'POST', path: '/api/v1/auth/logout' });

    expect(call().headers).not.toHaveProperty('Content-Type');
    expect(call().init).not.toHaveProperty('body');
  });

  const falsyBodies: { body: unknown; expected: string }[] = [
    { body: null, expected: 'null' },
    { body: false, expected: 'false' },
    { body: 0, expected: '0' },
    { body: '', expected: '""' },
    { body: [], expected: '[]' },
  ];

  it.each(falsyBodies)('sends the falsy body $expected', async ({ body, expected }) => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({ method: 'PUT', path: '/api/v1/thing', body });
    expect(call().init.body).toBe(expected);
    expect(call().headers['Content-Type']).toBe('application/json');
  });

  it('returns the envelope unchanged', async () => {
    const envelope: Envelope<{ id: string }[]> = {
      data: [{ id: 'a' }, { id: 'b' }],
      meta: {
        generated_at: META.generated_at,
        freshness: { newest_data_at: null, lag_sec: null, state: 'no_data' },
        demo: true,
      },
      page: { next_cursor: 'c2', total: null, limit: 2 },
    };
    const { fetch } = stubFetch(() => jsonResponse(envelope));
    const result = await createHttpTransport({ fetch }).request<{ id: string }[]>({
      method: 'GET',
      path: '/api/v1/things',
    });
    expect(result).toEqual(envelope);
  });

  it('keeps null data as null', async () => {
    const { fetch } = stubFetch(() => jsonResponse({ data: null, meta: META }));
    const result = await createHttpTransport({ fetch }).request<null>({ method: 'GET', path: '/x' });
    expect(result).toEqual({ data: null, meta: META });
  });

  it('answers a 204 with an envelope without data', async () => {
    vi.useFakeTimers({ now: new Date('2026-12-04T10:30:00Z') });
    try {
      const { fetch } = stubFetch(() => new Response(null, { status: 204 }));
      const result = await createHttpTransport({ fetch }).request<void>({
        method: 'DELETE',
        path: '/api/v1/me/contributor/profile',
      });
      expect(result).toEqual({ data: undefined, meta: { generated_at: '2026-12-04T10:30:00.000Z' } });
    } finally {
      vi.useRealTimers();
    }
  });

  const notEnvelopes: { name: string; body: string }[] = [
    { name: 'text', body: 'ok' },
    { name: 'an empty body', body: '' },
    { name: 'a JSON string', body: '"ok"' },
    { name: 'null', body: 'null' },
    { name: 'an array', body: '[]' },
    { name: 'an object without meta', body: '{"data":1}' },
    { name: 'an object without data', body: '{"meta":{"generated_at":"x"}}' },
    { name: 'an object with a null meta', body: '{"data":1,"meta":null}' },
    { name: 'an object with a meta that is no object', body: '{"data":1,"meta":"x"}' },
  ];

  it.each(notEnvelopes)('rejects a 200 with $name as invalid_response', async ({ body }) => {
    const { fetch } = stubFetch(() => new Response(body, { status: 200 }));
    const error: unknown = await createHttpTransport({ fetch })
      .request({ method: 'GET', path: '/x' })
      .then(
        () => undefined,
        (cause: unknown) => cause,
      );
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).code).toBe('invalid_response');
    expect((error as ApiError).status).toBe(200);
  });

  it('text() returns the body as text and asks for text', async () => {
    const csv = 'id,name\n1,fra-01\n';
    const { fetch, call } = stubFetch(() => new Response(csv, { headers: { 'Content-Type': 'text/csv' } }));
    const result = await createHttpTransport({ fetch }).text({
      method: 'GET',
      path: '/api/admin/v1/nodes/export.csv',
      query: { status: ['online'] },
    });

    expect(result).toBe(csv);
    expect(call().url).toBe('/api/admin/v1/nodes/export.csv?status=online');
    expect(call().headers.Accept).toBe('text/csv, text/plain, application/xml, */*');
    expect(call().init.credentials).toBe('same-origin');
  });

  it('text() rejects with an ApiError on an error status', async () => {
    const { fetch } = stubFetch(() => new Response('nope', { status: 403 }));
    await expect(
      createHttpTransport({ fetch }).text({ method: 'GET', path: '/api/admin/v1/nodes/export.csv' }),
    ).rejects.toMatchObject({ name: 'ApiError', status: 403, code: 'forbidden' });
  });

  it('passes the abort signal through', async () => {
    const { fetch, call } = stubFetch();
    const controller = new AbortController();
    await createHttpTransport({ fetch }).request({ method: 'GET', path: '/x', signal: controller.signal });
    expect(call().init.signal).toBe(controller.signal);
  });

  it('sets no signal when there is none', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch }).request({ method: 'GET', path: '/x' });
    expect(call().init).not.toHaveProperty('signal');
  });

  it('uses the global fetch when none is injected', async () => {
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);
    await createHttpTransport().request({ method: 'GET', path: '/api/v1/status' });
    expect(call().url).toBe('/api/v1/status');
  });
});

describe('createHttpTransport options', () => {
  const baseUrls: { baseUrl: string; expected: string }[] = [
    { baseUrl: '', expected: '/api/v1/meta' },
    { baseUrl: 'http://127.0.0.1:8080', expected: 'http://127.0.0.1:8080/api/v1/meta' },
    { baseUrl: 'http://127.0.0.1:8080/', expected: 'http://127.0.0.1:8080/api/v1/meta' },
    { baseUrl: 'https://api.example.org///', expected: 'https://api.example.org/api/v1/meta' },
  ];

  it.each(baseUrls)('prefixes the base URL "$baseUrl"', async ({ baseUrl, expected }) => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch, baseUrl }).request({ method: 'GET', path: '/api/v1/meta' });
    expect(call().url).toBe(expected);
  });

  it('adds extra headers and keeps its own', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch, headers: { Cookie: 'np_session=abc' } }).request({
      method: 'POST',
      path: '/x',
      body: {},
    });
    expect(call().headers).toEqual({
      Accept: 'application/json, application/problem+json',
      Cookie: 'np_session=abc',
      'Content-Type': 'application/json',
      'X-NP-CSRF': '1',
    });
  });

  it('uses the given credentials mode', async () => {
    const { fetch, call } = stubFetch();
    await createHttpTransport({ fetch, credentials: 'omit' }).request({ method: 'GET', path: '/x' });
    expect(call().init.credentials).toBe('omit');
  });
});

describe('the typed client over the HTTP transport', () => {
  function setup() {
    const { fetch, call } = stubFetch();
    return { client: createApiClient(createHttpTransport({ fetch })), call };
  }

  it('reads from relative /api/v1 and /api/admin/v1 paths', async () => {
    const { client, call } = setup();
    await client.public.overview();
    await client.admin.overview();
    expect(call(0).url).toBe('/api/v1/overview');
    expect(call(1).url).toBe('/api/admin/v1/overview');
  });

  it('escapes path segments', async () => {
    const { client, call } = setup();
    await client.public.incidents.get('a/b c');
    expect(call().url).toBe('/api/v1/incidents/a%2Fb%20c');
  });

  it('serializes list parameters', async () => {
    const { client, call } = setup();
    await client.admin.nodes.list({ status: ['online', 'degraded'], ipv6: true, limit: 200, cursor: null });
    expect(call().url).toBe('/api/admin/v1/nodes?ipv6=true&limit=200&status=online%2Cdegraded');
    expect(call().headers).not.toHaveProperty('X-NP-CSRF');
  });

  it('marks every kind of mutation with the CSRF header', async () => {
    const { client, call } = setup();
    await client.public.auth.logout();
    await client.public.contributor.saveProfile({
      handle: 'ada',
      display_name: 'Ada',
      bio: '',
      website: '',
      is_public: true,
      on_leaderboard: true,
      show_countries: true,
      show_networks: false,
      show_since: true,
    });
    await client.public.contributor.nodes.update('n1', {});
    await client.public.contributor.pledges.withdraw('need/1');

    expect([0, 1, 2, 3].map((index) => call(index).init.method)).toEqual(['POST', 'PUT', 'PATCH', 'DELETE']);
    for (const index of [0, 1, 2, 3]) expect(call(index).headers['X-NP-CSRF']).toBe('1');
    expect(call(3).url).toBe('/api/v1/me/contributor/pledges/need%2F1');
    expect(call(3).init).not.toHaveProperty('body');
  });

  it('passes the signal of the request options', async () => {
    const { client, call } = setup();
    const controller = new AbortController();
    await client.public.status({ signal: controller.signal });
    expect(call().init.signal).toBe(controller.signal);
  });
});

describe('createServerApiClient', () => {
  it('talks to http://127.0.0.1:8080 when NETPULSE_API_INTERNAL_URL is not set', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient().public.overview();
    expect(call().url).toBe('http://127.0.0.1:8080/api/v1/overview');
  });

  it('talks to NETPULSE_API_INTERNAL_URL', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', 'http://api.internal:9000/');
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient().admin.nodes.list({ limit: 10 });
    expect(call().url).toBe('http://api.internal:9000/api/admin/v1/nodes?limit=10');
  });

  it('forwards the cookie of the request and leaves the cookie jar out', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient({ cookie: 'np_session=abc; np_locale=de' }).public.me.session();
    expect(call().headers.Cookie).toBe('np_session=abc; np_locale=de');
    expect(call().init.credentials).toBe('omit');
  });

  it('passes on X-Forwarded-For of the request', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient({ forwardedFor: '198.51.100.7, 10.0.0.5' }).public.overview();
    expect(call().headers['X-Forwarded-For']).toBe('198.51.100.7, 10.0.0.5');
  });

  it('sends no X-Forwarded-For without one on the request', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient({ cookie: 'np_session=abc' }).public.overview();
    expect(call().headers).not.toHaveProperty('X-Forwarded-For');
  });

  it('sends no Cookie and no Origin header without a session', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    await createServerApiClient().public.overview();
    expect(call().headers).not.toHaveProperty('Cookie');
    expect(call().headers).not.toHaveProperty('Origin');
  });

  it('sends the origin of the app and the CSRF header on a mutation', async () => {
    vi.stubEnv('NETPULSE_API_INTERNAL_URL', undefined);
    const { fetch, call } = stubFetch();
    vi.stubGlobal('fetch', fetch);

    const client = createServerApiClient({ cookie: 'np_session=abc', origin: 'https://netpulse.example' });
    await client.public.auth.logout();
    expect(call().headers.Origin).toBe('https://netpulse.example');
    expect(call().headers.Cookie).toBe('np_session=abc');
    expect(call().headers['X-NP-CSRF']).toBe('1');
  });
});
