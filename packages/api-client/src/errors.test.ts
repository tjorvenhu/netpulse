// @vitest-environment node
// Node instead of jsdom: the DOMException of jsdom comes from another realm and is not an
// instance of the Error of the test, unlike in a browser and on the server.
import { describe, expect, it, vi } from 'vitest';

import {
  ApiError,
  CLIENT_ERROR_CODES,
  errorFromResponse,
  invalidResponseError,
  isApiError,
  networkError,
  toApiError,
} from './errors';
import { settle } from './index';
import { createHttpTransport } from './transport';
import type { Envelope, Problem } from './types';

const META = { generated_at: '2026-12-04T10:00:00Z' };

function problemResponse(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(typeof body === 'string' ? body : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/problem+json', ...headers },
  });
}

/** Runs one request against a transport whose fetch answers with `respond`, returns what it threw. */
async function failWith(respond: () => Response | Promise<Response>): Promise<unknown> {
  const fetch = vi.fn<typeof globalThis.fetch>(async () => respond());
  try {
    await createHttpTransport({ fetch }).request({ method: 'GET', path: '/api/v1/overview' });
  } catch (error) {
    return error;
  }
  throw new Error('the request did not fail');
}

function expectApiError(value: unknown): ApiError {
  expect(value).toBeInstanceOf(ApiError);
  return value as ApiError;
}

describe('ApiError', () => {
  const problem: Problem = {
    type: 'https://netpulse.example/problems/validation',
    title: 'Validation failed',
    status: 400,
    code: 'validation',
    detail: 'Two fields are invalid.',
    errors: [
      { field: 'handle', message: 'Already taken.' },
      { field: 'website', message: 'Must be an https URL.' },
    ],
    retry_after_sec: 3,
  };

  it('carries the problem and exposes status, code and detail', () => {
    const error = new ApiError(problem);
    expect(error).toBeInstanceOf(Error);
    expect(error.name).toBe('ApiError');
    expect(error.problem).toBe(problem);
    expect(error.status).toBe(400);
    expect(error.code).toBe('validation');
    expect(error.detail).toBe('Two fields are invalid.');
  });

  it('builds the message from title and detail', () => {
    expect(new ApiError(problem).message).toBe('Validation failed: Two fields are invalid.');
    expect(new ApiError({ type: 'about:blank', title: 'Not found', status: 404, code: 'not_found' }).message).toBe(
      'Not found',
    );
  });

  it('keys the field errors by field', () => {
    expect(new ApiError(problem).fieldErrors).toEqual({
      handle: 'Already taken.',
      website: 'Must be an https URL.',
    });
    expect(new ApiError({ type: 'about:blank', title: 'x', status: 500, code: 'unavailable' }).fieldErrors).toEqual({});
  });

  it('keys the codes of the field errors that carry one', () => {
    const coded = new ApiError({
      ...problem,
      errors: [
        { field: 'display_name', message: 'The display name must not suggest an official role.', code: 'reserved_name' },
        { field: 'bio', message: 'Too long.' },
      ],
    });
    expect(coded.fieldCodes).toEqual({ display_name: 'reserved_name' });
    expect(new ApiError(problem).fieldCodes).toEqual({});
  });

  it('serializes to the problem', () => {
    const error = new ApiError(problem);
    expect(error.toJSON()).toBe(problem);
    expect(JSON.parse(JSON.stringify(error))).toEqual(problem);
  });

  it('keeps the cause', () => {
    const cause = new TypeError('fetch failed');
    expect(new ApiError(problem, { cause }).cause).toBe(cause);
  });

  const predicates: {
    code: string;
    isUnauthenticated: boolean;
    isMfaRequired: boolean;
    isNotFound: boolean;
    isUnavailable: boolean;
  }[] = [
    { code: 'unauthenticated', isUnauthenticated: true, isMfaRequired: false, isNotFound: false, isUnavailable: false },
    { code: 'mfa_required', isUnauthenticated: false, isMfaRequired: true, isNotFound: false, isUnavailable: false },
    { code: 'not_found', isUnauthenticated: false, isMfaRequired: false, isNotFound: true, isUnavailable: false },
    { code: 'unavailable', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: true },
    { code: 'network', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: true },
    { code: 'forbidden', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: false },
    { code: 'validation', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: false },
    { code: 'invalid_response', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: false },
    { code: 'http_error', isUnauthenticated: false, isMfaRequired: false, isNotFound: false, isUnavailable: false },
  ];

  it.each(predicates)('answers the predicates for the code $code', ({ code, ...expected }) => {
    const error = new ApiError({ type: 'about:blank', title: 'x', status: 0, code });
    expect({
      isUnauthenticated: error.isUnauthenticated,
      isMfaRequired: error.isMfaRequired,
      isNotFound: error.isNotFound,
      isUnavailable: error.isUnavailable,
    }).toEqual(expected);
  });
});

describe('isApiError and toApiError', () => {
  it('recognizes an ApiError only', () => {
    const problem: Problem = { type: 'about:blank', title: 'x', status: 404, code: 'not_found' };
    expect(isApiError(new ApiError(problem))).toBe(true);
    expect(isApiError(new Error('x'))).toBe(false);
    expect(isApiError(problem)).toBe(false);
    expect(isApiError(undefined)).toBe(false);
  });

  it('returns an ApiError as it is', () => {
    const error = new ApiError({ type: 'about:blank', title: 'x', status: 404, code: 'not_found' });
    expect(toApiError(error)).toBe(error);
  });

  const thrown: { name: string; value: unknown; detail: string | undefined }[] = [
    { name: 'an Error', value: new TypeError('fetch failed'), detail: 'fetch failed' },
    { name: 'a string', value: 'boom', detail: undefined },
    { name: 'undefined', value: undefined, detail: undefined },
    { name: 'a plain object', value: { message: 'boom' }, detail: undefined },
  ];

  it.each(thrown)('turns $name into a network error', ({ value, detail }) => {
    const error = toApiError(value);
    expect(error).toBeInstanceOf(ApiError);
    expect(error.problem).toEqual({
      type: 'about:blank',
      title: 'Network error',
      status: 0,
      code: CLIENT_ERROR_CODES.network,
      detail,
    });
    expect(error.cause).toBe(value);
  });
});

describe('networkError and invalidResponseError', () => {
  it('builds a network problem with status 0', () => {
    const cause = new TypeError('Failed to fetch');
    const error = networkError(cause);
    expect(error.status).toBe(0);
    expect(error.code).toBe('network');
    expect(error.detail).toBe('Failed to fetch');
    expect(error.message).toBe('Network error: Failed to fetch');
    expect(error.isUnavailable).toBe(true);
    expect(error.cause).toBe(cause);
  });

  it('builds an invalid_response problem with the status of the response', () => {
    const error = invalidResponseError(200, 'The response body is not JSON.');
    expect(error.problem).toEqual({
      type: 'about:blank',
      title: 'Invalid response',
      status: 200,
      code: CLIENT_ERROR_CODES.invalidResponse,
      detail: 'The response body is not JSON.',
    });
    expect(error.isUnavailable).toBe(false);
  });
});

describe('errorFromResponse', () => {
  it('keeps a problem document of the server', () => {
    const body: Problem = {
      type: 'https://netpulse.example/problems/validation',
      title: 'Validation failed',
      status: 400,
      code: 'validation',
      detail: 'The handle is taken.',
      errors: [{ field: 'handle', message: 'Already taken.' }],
    };
    const error = errorFromResponse(400, 'Bad Request', body, null);
    expect(error.problem).toEqual(body);
    expect(error.fieldErrors).toEqual({ handle: 'Already taken.' });
  });

  it('keeps a code of the server that the client does not know', () => {
    const error = errorFromResponse(403, 'Forbidden', { title: 'MFA required', code: 'mfa_required', status: 403 }, null);
    expect(error.code).toBe('mfa_required');
    expect(error.isMfaRequired).toBe(true);
  });

  it('fills a missing status of the problem from the response', () => {
    const error = errorFromResponse(409, 'Conflict', { title: 'Conflict', code: 'conflict' }, null);
    expect(error.status).toBe(409);
  });

  it('keeps the detail of a 503 with the code unavailable', () => {
    const body = {
      type: 'about:blank',
      title: 'Service unavailable',
      status: 503,
      code: 'unavailable',
      detail: 'ClickHouse is not reachable. Aggregates are paused.',
    };
    const error = errorFromResponse(503, 'Service Unavailable', body, null);
    expect(error.status).toBe(503);
    expect(error.code).toBe('unavailable');
    expect(error.detail).toBe('ClickHouse is not reachable. Aggregates are paused.');
    expect(error.message).toBe('Service unavailable: ClickHouse is not reachable. Aggregates are paused.');
    expect(error.isUnavailable).toBe(true);
  });

  const statuses: { status: number; code: string }[] = [
    { status: 400, code: 'validation' },
    { status: 401, code: 'unauthenticated' },
    { status: 403, code: 'forbidden' },
    { status: 404, code: 'not_found' },
    { status: 409, code: 'conflict' },
    { status: 413, code: 'too_large' },
    { status: 429, code: 'rate_limited' },
    { status: 500, code: 'unavailable' },
    { status: 502, code: 'unavailable' },
    { status: 503, code: 'unavailable' },
    { status: 504, code: 'unavailable' },
    { status: 599, code: 'unavailable' },
    { status: 405, code: 'http_error' },
    { status: 418, code: 'http_error' },
  ];

  it.each(statuses)('maps a $status without a problem document to $code', ({ status, code }) => {
    const error = errorFromResponse(status, 'Some Status', undefined, null);
    expect(error.problem).toEqual({ type: 'about:blank', title: 'Some Status', status, code });
  });

  it('names the status when there is no status text', () => {
    expect(errorFromResponse(502, '', undefined, null).problem.title).toBe('HTTP 502');
  });

  const notProblems: { name: string; body: unknown }[] = [
    { name: 'null', body: null },
    { name: 'a string', body: 'Bad Gateway' },
    { name: 'an array', body: [] },
    { name: 'an object without code', body: { title: 'Nope' } },
    { name: 'an object without title', body: { code: 'nope' } },
    { name: 'an object with a numeric code', body: { title: 'Nope', code: 7 } },
  ];

  it.each(notProblems)('does not take $name for a problem document', ({ body }) => {
    const error = errorFromResponse(404, 'Not Found', body, null);
    expect(error.problem).toEqual({ type: 'about:blank', title: 'Not Found', status: 404, code: 'not_found' });
  });

  const retryAfter: { name: string; header: string | null; body: unknown; expected: number | undefined }[] = [
    { name: 'seconds from the header', header: '30', body: undefined, expected: 30 },
    { name: 'zero seconds from the header', header: '0', body: undefined, expected: 0 },
    { name: 'no value without a header', header: null, body: undefined, expected: undefined },
    { name: 'no value for an HTTP date', header: 'Fri, 04 Dec 2026 10:00:00 GMT', body: undefined, expected: undefined },
    {
      name: 'the value of the problem over the header',
      header: '30',
      body: { title: 'Slow down', code: 'rate_limited', status: 429, retry_after_sec: 5 },
      expected: 5,
    },
    {
      name: 'the header when the problem has none',
      header: '30',
      body: { title: 'Slow down', code: 'rate_limited', status: 429 },
      expected: 30,
    },
  ];

  it.each(retryAfter)('reads $name as retry_after_sec', ({ header, body, expected }) => {
    expect(errorFromResponse(429, 'Too Many Requests', body, header).problem.retry_after_sec).toBe(expected);
  });
});

describe('errors of the HTTP transport', () => {
  it('turns a problem+json body into an ApiError with the problem', async () => {
    const body: Problem = {
      type: 'https://netpulse.example/problems/not-found',
      title: 'Not found',
      status: 404,
      code: 'not_found',
      detail: 'There is no incident with this id.',
    };
    const error = expectApiError(await failWith(() => problemResponse(404, body)));
    expect(error.problem).toEqual(body);
    expect(error.isNotFound).toBe(true);
  });

  it('keeps the field errors of a validation problem', async () => {
    const error = expectApiError(
      await failWith(() =>
        problemResponse(400, {
          type: 'about:blank',
          title: 'Validation failed',
          status: 400,
          code: 'validation',
          errors: [{ field: 'email', message: 'Not an email address.' }],
        }),
      ),
    );
    expect(error.fieldErrors).toEqual({ email: 'Not an email address.' });
  });

  it('keeps the detail of a 503 unavailable', async () => {
    const error = expectApiError(
      await failWith(() =>
        problemResponse(503, {
          type: 'about:blank',
          title: 'Service unavailable',
          status: 503,
          code: 'unavailable',
          detail: 'The database is restarting.',
        }),
      ),
    );
    expect(error.status).toBe(503);
    expect(error.code).toBe('unavailable');
    expect(error.detail).toBe('The database is restarting.');
  });

  const nonJson: { name: string; status: number; body: string; code: string }[] = [
    { name: 'an HTML page of the proxy', status: 502, body: '<html><body>Bad Gateway</body></html>', code: 'unavailable' },
    { name: 'plain text', status: 404, body: 'not found', code: 'not_found' },
    { name: 'an empty body', status: 401, body: '', code: 'unauthenticated' },
    { name: 'broken JSON', status: 500, body: '{"title":', code: 'unavailable' },
    { name: 'JSON that is no problem document', status: 418, body: '{"message":"teapot"}', code: 'http_error' },
  ];

  it.each(nonJson)('maps $name by its status $status to $code', async ({ status, body, code }) => {
    const error = expectApiError(await failWith(() => new Response(body, { status })));
    expect(error.status).toBe(status);
    expect(error.code).toBe(code);
    expect(error.detail).toBeUndefined();
    expect(error.problem.type).toBe('about:blank');
  });

  it('uses the status text as title', async () => {
    const error = expectApiError(
      await failWith(() => new Response('', { status: 502, statusText: 'Bad Gateway' })),
    );
    expect(error.problem.title).toBe('Bad Gateway');
  });

  it('reads Retry-After of a rate limited response', async () => {
    const error = expectApiError(
      await failWith(() => new Response('', { status: 429, headers: { 'Retry-After': '12' } })),
    );
    expect(error.code).toBe('rate_limited');
    expect(error.problem.retry_after_sec).toBe(12);
  });

  it('turns a failed fetch into a network error with the cause', async () => {
    const cause = new TypeError('Failed to fetch');
    const error = expectApiError(await failWith(() => Promise.reject(cause)));
    expect(error.code).toBe('network');
    expect(error.status).toBe(0);
    expect(error.detail).toBe('Failed to fetch');
    expect(error.cause).toBe(cause);
    expect(error.isUnavailable).toBe(true);
  });

  it('turns a rejection that is no Error into a network error', async () => {
    const error = expectApiError(await failWith(() => Promise.reject('offline')));
    expect(error.code).toBe('network');
    expect(error.detail).toBeUndefined();
  });

  it('rethrows an abort as it is, not as an ApiError', async () => {
    const controller = new AbortController();
    const fetch = vi.fn<typeof globalThis.fetch>(
      (_input, init) =>
        new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener('abort', () => {
            const abort = new Error('The operation was aborted.');
            abort.name = 'AbortError';
            reject(abort);
          });
        }),
    );
    const pending = createHttpTransport({ fetch }).request({
      method: 'GET',
      path: '/api/v1/overview',
      signal: controller.signal,
    });
    controller.abort();

    const error: unknown = await pending.then(
      () => undefined,
      (cause: unknown) => cause,
    );
    expect(error).toBeInstanceOf(Error);
    expect(error).not.toBeInstanceOf(ApiError);
    expect((error as Error).name).toBe('AbortError');
  });

  it('rethrows the AbortError DOMException of the platform', async () => {
    const controller = new AbortController();
    controller.abort();
    const reason: unknown = controller.signal.reason;
    expect(reason).toBeInstanceOf(DOMException);

    const error = await failWith(() => Promise.reject(reason));
    expect(error).toBe(reason);
  });
});

describe('settle', () => {
  it('resolves with the envelope', async () => {
    const envelope: Envelope<{ n: number }> = { data: { n: 1 }, meta: META };
    const result = await settle(Promise.resolve(envelope));
    expect(result).toEqual({ ok: true, envelope });
    expect(result.envelope).toBe(envelope);
  });

  it('resolves with the problem of an ApiError instead of throwing', async () => {
    const problem: Problem = { type: 'about:blank', title: 'Not found', status: 404, code: 'not_found' };
    const result = await settle(Promise.reject(new ApiError(problem)));
    expect(result).toEqual({ ok: false, problem });
    expect(result.problem).toBe(problem);
  });

  it('resolves with a network problem for anything else that was thrown', async () => {
    const result = await settle(Promise.reject(new TypeError('fetch failed')));
    expect(result).toEqual({
      ok: false,
      problem: { type: 'about:blank', title: 'Network error', status: 0, code: 'network', detail: 'fetch failed' },
    });
  });

  it('settles a failed transport call', async () => {
    const fetch = vi.fn<typeof globalThis.fetch>(async () => new Response('', { status: 503 }));
    const result = await settle(
      createHttpTransport({ fetch }).request<unknown>({ method: 'GET', path: '/api/v1/overview' }),
    );
    expect(result.ok).toBe(false);
    expect(result.problem).toMatchObject({ status: 503, code: 'unavailable' });
  });
});
