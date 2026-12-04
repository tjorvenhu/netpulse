import { act, renderHook, waitFor } from '@testing-library/react';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { createApiClient, type ApiClient } from '../client';
import { ApiError } from '../errors';
import type { ApiRequest, Query, Transport } from '../transport';
import type { Envelope, Problem } from '../types';
import type { AdminRecord } from '../types-additions';
import { ApiProvider, useApiClient, useMutation, useQuery, type QueryResult } from './hooks';
import { toSortParam, useListTable, type ListTableRequest, type ListTableSort } from './list-table';
import { QueryStore } from './store';

const META = { generated_at: '2026-12-04T10:00:00Z' };

type Doc = Record<string, unknown>;

function envelope<T>(data: T): Envelope<T> {
  return { data, meta: META };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const UNAVAILABLE: Problem = {
  type: 'about:blank',
  title: 'Service unavailable',
  status: 503,
  code: 'unavailable',
  detail: 'The database is restarting.',
};

/** The typed client over a transport the test answers by hand, inside its own provider and cache. */
function setup() {
  const request = vi.fn<(request: ApiRequest) => Promise<Envelope<unknown>>>(() =>
    Promise.reject(new Error('The test did not expect this request.')),
  );
  const transport: Transport = {
    request<T>(apiRequest: ApiRequest) {
      return request(apiRequest) as Promise<Envelope<T>>;
    },
    text: () => Promise.reject(new Error('text() is not used here.')),
  };
  const client = createApiClient(transport);
  const store = new QueryStore();
  const wrapper = ({ children }: { children: ReactNode }) => (
    <ApiProvider client={client} store={store}>
      {children}
    </ApiProvider>
  );
  const sent = (index: number): ApiRequest => {
    const call = request.mock.calls[index];
    if (!call) throw new Error(`request ${index} was not sent`);
    return call[0];
  };
  return { request, client, store, wrapper, sent };
}

/** A fetcher for useQuery: GET `path` with `query`. */
const get = (path: string, query?: Query) => (api: ApiClient, signal: AbortSignal) =>
  api.transport.request<Doc>({ method: 'GET', path, query, signal });

/** Lets pending promise callbacks and the React updates they cause run. */
const flush = () =>
  act(async () => {
    await new Promise<void>((resolve) => setImmediate(resolve));
  });

afterEach(() => {
  vi.restoreAllMocks();
});

describe('ApiProvider', () => {
  it('hands the given client to the hooks', () => {
    const { client, wrapper } = setup();
    const { result } = renderHook(() => useApiClient(), { wrapper });
    expect(result.current).toBe(client);
  });
});

describe('useQuery', () => {
  it('goes from loading to data', async () => {
    const { request, sent, wrapper } = setup();
    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);

    const { result } = renderHook(
      () => useQuery('admin/settings', (api, signal) => api.admin.document('settings', { signal })),
      { wrapper },
    );

    expect(result.current.isLoading).toBe(true);
    expect(result.current.isValidating).toBe(true);
    expect(result.current.data).toBeUndefined();
    expect(result.current.envelope).toBeUndefined();
    expect(result.current.meta).toBeUndefined();
    expect(result.current.error).toBeUndefined();
    expect(request).toHaveBeenCalledTimes(1);
    expect(sent(0)).toMatchObject({ method: 'GET', path: '/api/admin/v1/settings' });
    expect(sent(0).signal).toBeInstanceOf(AbortSignal);

    const settings = envelope({ retention_days: 90 });
    await act(async () => {
      answer.resolve(settings);
    });
    await waitFor(() => expect(result.current.isLoading).toBe(false));

    expect(result.current.data).toEqual({ retention_days: 90 });
    expect(result.current.envelope).toBe(settings);
    expect(result.current.meta).toBe(META);
    expect(result.current.error).toBeUndefined();
    expect(result.current.isValidating).toBe(false);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('carries the ApiError of a failed request', async () => {
    const { request, wrapper } = setup();
    const failure = new ApiError(UNAVAILABLE);
    request.mockRejectedValueOnce(failure);

    const { result } = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await waitFor(() => expect(result.current.error).toBeDefined());

    expect(result.current.error).toBe(failure);
    expect(result.current.error?.problem).toBe(UNAVAILABLE);
    expect(result.current.error?.detail).toBe('The database is restarting.');
    expect(result.current.data).toBeUndefined();
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isValidating).toBe(false);
  });

  it('wraps anything else that was thrown into a network ApiError', async () => {
    const { request, wrapper } = setup();
    request.mockRejectedValueOnce(new TypeError('Failed to fetch'));

    const { result } = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await waitFor(() => expect(result.current.error).toBeDefined());

    expect(result.current.error).toBeInstanceOf(ApiError);
    expect(result.current.error?.code).toBe('network');
    expect(result.current.error?.detail).toBe('Failed to fetch');
  });

  it('keeps the last good data next to the error of a later request', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ nodes_online: 4800 }));
    const { result } = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await waitFor(() => expect(result.current.data).toEqual({ nodes_online: 4800 }));

    const failure = new ApiError(UNAVAILABLE);
    request.mockRejectedValueOnce(failure);
    await act(() => result.current.reload());

    expect(result.current.error).toBe(failure);
    expect(result.current.data).toEqual({ nodes_online: 4800 });
    expect(result.current.isLoading).toBe(false);

    request.mockResolvedValueOnce(envelope({ nodes_online: 4810 }));
    await act(() => result.current.reload());

    expect(result.current.error).toBeUndefined();
    expect(result.current.data).toEqual({ nodes_online: 4810 });
    expect(request).toHaveBeenCalledTimes(3);
  });

  it('shows fallbackData at once and sends no request on mount', async () => {
    const { request, wrapper } = setup();
    const fallbackData = envelope<Doc>({ nodes_online: 4800 });
    const renders: QueryResult<Doc>[] = [];

    const { result } = renderHook(
      () => {
        const query = useQuery('public/overview', get('/api/v1/overview'), { fallbackData });
        renders.push(query);
        return query;
      },
      { wrapper },
    );
    await flush();

    expect(renders[0]?.data).toEqual({ nodes_online: 4800 });
    expect(renders[0]?.isLoading).toBe(false);
    expect(renders.every((query) => query.envelope === fallbackData)).toBe(true);
    expect(result.current.meta).toBe(META);
    expect(result.current.isValidating).toBe(false);
    expect(request).not.toHaveBeenCalled();
  });

  it('replaces fallbackData with the answer of a reload', async () => {
    const { request, wrapper } = setup();
    const { result } = renderHook(
      () => useQuery('public/overview', get('/api/v1/overview'), { fallbackData: envelope<Doc>({ nodes_online: 4800 }) }),
      { wrapper },
    );
    await flush();

    request.mockResolvedValueOnce(envelope({ nodes_online: 4900 }));
    await act(() => result.current.reload());

    expect(result.current.data).toEqual({ nodes_online: 4900 });
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('shares fallbackData with other readers of the key', async () => {
    const { request, wrapper } = setup();
    const fallbackData = envelope<Doc>({ nodes_online: 4800 });
    renderHook(() => useQuery('public/overview', get('/api/v1/overview'), { fallbackData }), { wrapper });
    await flush();

    const { result } = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await flush();

    expect(result.current.envelope).toBe(fallbackData);
    expect(request).not.toHaveBeenCalled();
  });

  it('uses fallbackData only for the key it was given for', async () => {
    const { request, sent, wrapper } = setup();
    const day = envelope<Doc>({ range: '24h' });
    const week = envelope<Doc>({ range: '7d' });

    const { result, rerender } = renderHook(
      ({ range }: { range: string }) =>
        useQuery(`public/timeseries/availability?range=${range}`, get('/api/v1/timeseries/availability', { range }), {
          fallbackData: range === '24h' ? day : undefined,
        }),
      { wrapper, initialProps: { range: '24h' } },
    );
    await flush();
    expect(result.current.data).toEqual({ range: '24h' });
    expect(request).not.toHaveBeenCalled();

    request.mockResolvedValueOnce(week);
    rerender({ range: '7d' });
    await flush();

    expect(request).toHaveBeenCalledTimes(1);
    expect(sent(0).query).toEqual({ range: '7d' });
    expect(result.current.data).toEqual({ range: '7d' });
  });

  it('uses fallbackData that arrives with a later key', async () => {
    const { request, wrapper } = setup();
    const day = envelope<Doc>({ range: '24h' });
    request.mockResolvedValueOnce(envelope({ range: '7d' }));

    const { result, rerender } = renderHook(
      ({ range }: { range: string }) =>
        useQuery(`public/timeseries/availability?range=${range}`, get('/api/v1/timeseries/availability', { range }), {
          fallbackData: range === '24h' ? day : undefined,
        }),
      { wrapper, initialProps: { range: '7d' } },
    );
    await flush();
    expect(result.current.data).toEqual({ range: '7d' });

    rerender({ range: '24h' });
    await flush();

    expect(result.current.envelope).toBe(day);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('waits while enabled is false', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ asn: 3320 }));

    const { result, rerender } = renderHook(
      ({ enabled }: { enabled: boolean }) => useQuery('public/networks/3320', get('/api/v1/networks/3320'), { enabled }),
      { wrapper, initialProps: { enabled: false } },
    );
    await flush();

    expect(request).not.toHaveBeenCalled();
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isValidating).toBe(false);
    expect(result.current.data).toBeUndefined();
    expect(result.current.error).toBeUndefined();

    await act(() => result.current.reload());
    expect(request).not.toHaveBeenCalled();

    rerender({ enabled: true });
    await waitFor(() => expect(result.current.data).toEqual({ asn: 3320 }));
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('does not load a null key', async () => {
    const { request, wrapper } = setup();
    const { result } = renderHook(() => useQuery(null, get('/api/v1/overview')), { wrapper });
    await flush();

    expect(request).not.toHaveBeenCalled();
    expect(result.current.isLoading).toBe(false);
    expect(result.current.data).toBeUndefined();
  });

  it('sends one request for identical keys', async () => {
    const { request, wrapper } = setup();
    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);

    const { result } = renderHook(
      () => ({
        first: useQuery('public/overview', get('/api/v1/overview')),
        second: useQuery('public/overview', get('/api/v1/overview')),
      }),
      { wrapper },
    );
    const other = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });

    expect(request).toHaveBeenCalledTimes(1);
    expect(result.current.first.isLoading).toBe(true);
    expect(result.current.second.isLoading).toBe(true);
    expect(other.result.current.isLoading).toBe(true);

    const overview = envelope({ nodes_online: 4800 });
    await act(async () => {
      answer.resolve(overview);
    });
    await waitFor(() => expect(other.result.current.isLoading).toBe(false));

    expect(result.current.first.envelope).toBe(overview);
    expect(result.current.second.envelope).toBe(overview);
    expect(other.result.current.envelope).toBe(overview);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('answers a later reader of the key from the cache', async () => {
    const { request, wrapper } = setup();
    const overview = envelope({ nodes_online: 4800 });
    request.mockResolvedValueOnce(overview);
    const first = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await waitFor(() => expect(first.result.current.envelope).toBe(overview));

    const later = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await flush();

    expect(later.result.current.envelope).toBe(overview);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('sends one request per key', async () => {
    const { request, sent, wrapper } = setup();
    request.mockImplementation((apiRequest) => Promise.resolve(envelope({ path: apiRequest.path })));

    const { result } = renderHook(
      () => ({
        de: useQuery('public/countries/DE', get('/api/v1/countries/DE')),
        fr: useQuery('public/countries/FR', get('/api/v1/countries/FR')),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.fr.isLoading).toBe(false));

    expect(request).toHaveBeenCalledTimes(2);
    expect([sent(0).path, sent(1).path]).toEqual(['/api/v1/countries/DE', '/api/v1/countries/FR']);
    expect(result.current.de.data).toEqual({ path: '/api/v1/countries/DE' });
    expect(result.current.fr.data).toEqual({ path: '/api/v1/countries/FR' });
  });

  it('shares one running request between concurrent reloads', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ n: 1 }));
    const { result } = renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await waitFor(() => expect(result.current.data).toEqual({ n: 1 }));

    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);
    let reloads: Promise<void>[] = [];
    act(() => {
      reloads = [result.current.reload(), result.current.reload()];
    });
    expect(result.current.isValidating).toBe(true);
    expect(result.current.isLoading).toBe(false);

    await act(async () => {
      answer.resolve(envelope({ n: 2 }));
      await Promise.all(reloads);
    });
    expect(result.current.data).toEqual({ n: 2 });
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('keeps the data of the previous key while a new key loads', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ range: '24h' }));
    const { result, rerender } = renderHook(
      ({ range }: { range: string }) => useQuery(`timeseries?range=${range}`, get('/api/v1/timeseries/latency', { range })),
      { wrapper, initialProps: { range: '24h' } },
    );
    await waitFor(() => expect(result.current.data).toEqual({ range: '24h' }));

    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);
    rerender({ range: '7d' });

    expect(result.current.data).toEqual({ range: '24h' });
    expect(result.current.isLoading).toBe(false);
    expect(result.current.isValidating).toBe(true);

    await act(async () => {
      answer.resolve(envelope({ range: '7d' }));
    });
    await waitFor(() => expect(result.current.data).toEqual({ range: '7d' }));
  });

  it('shows nothing while a new key loads when keepPreviousData is off', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ range: '24h' }));
    const { result, rerender } = renderHook(
      ({ range }: { range: string }) =>
        useQuery(`timeseries?range=${range}`, get('/api/v1/timeseries/latency', { range }), { keepPreviousData: false }),
      { wrapper, initialProps: { range: '24h' } },
    );
    await waitFor(() => expect(result.current.data).toEqual({ range: '24h' }));

    request.mockReturnValueOnce(deferred<Envelope<unknown>>().promise);
    rerender({ range: '7d' });

    expect(result.current.data).toBeUndefined();
    expect(result.current.isLoading).toBe(true);
  });

  it('does not show the data of the previous key next to the error of the new key', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ range: '24h' }));
    const { result, rerender } = renderHook(
      ({ range }: { range: string }) => useQuery(`timeseries?range=${range}`, get('/api/v1/timeseries/latency', { range })),
      { wrapper, initialProps: { range: '24h' } },
    );
    await waitFor(() => expect(result.current.data).toEqual({ range: '24h' }));

    request.mockRejectedValueOnce(new ApiError(UNAVAILABLE));
    rerender({ range: '7d' });
    await waitFor(() => expect(result.current.error).toBeDefined());

    expect(result.current.data).toBeUndefined();
    expect(result.current.isLoading).toBe(false);
  });

  it('write() replaces the data for every reader of the key', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValueOnce(envelope({ paused: false }));
    const { result } = renderHook(
      () => ({
        first: useQuery('admin/scheduler', get('/api/admin/v1/scheduler')),
        second: useQuery('admin/scheduler', get('/api/admin/v1/scheduler')),
      }),
      { wrapper },
    );
    await waitFor(() => expect(result.current.first.data).toEqual({ paused: false }));

    const next = envelope<Doc>({ paused: true });
    act(() => result.current.first.write(next));

    expect(result.current.first.envelope).toBe(next);
    expect(result.current.second.envelope).toBe(next);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('calls the fetcher of the latest render', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValue(envelope({}));
    const { result, rerender } = renderHook(
      ({ limit }: { limit: number }) => useQuery('public/dns', get('/api/v1/dns', { limit })),
      { wrapper, initialProps: { limit: 8 } },
    );
    await flush();

    rerender({ limit: 20 });
    await act(() => result.current.reload());

    expect(sent(0).query).toEqual({ limit: 8 });
    expect(sent(1).query).toEqual({ limit: 20 });
  });
});

describe('useQuery: staying fresh', () => {
  beforeEach(() => {
    // setImmediate stays real: React and flush() need it.
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  const advance = (ms: number) =>
    act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });

  it('loads again every refreshInterval', async () => {
    const { request, wrapper } = setup();
    let n = 0;
    request.mockImplementation(() => Promise.resolve(envelope({ n: (n += 1) })));
    const { result } = renderHook(
      () => useQuery('public/overview', get('/api/v1/overview'), { refreshInterval: 30_000 }),
      { wrapper },
    );
    await flush();
    expect(result.current.data).toEqual({ n: 1 });

    await advance(29_999);
    expect(request).toHaveBeenCalledTimes(1);
    await advance(1);
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
    expect(result.current.data).toEqual({ n: 2 });

    await advance(30_000);
    await flush();
    expect(result.current.data).toEqual({ n: 3 });
  });

  it('does not refresh while the tab is hidden', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValue(envelope({}));
    renderHook(() => useQuery('public/overview', get('/api/v1/overview'), { refreshInterval: 30_000 }), { wrapper });
    await flush();

    vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden');
    await advance(120_000);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('stops refreshing after unmount', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValue(envelope({}));
    const { unmount } = renderHook(
      () => useQuery('public/overview', get('/api/v1/overview'), { refreshInterval: 30_000 }),
      { wrapper },
    );
    await flush();

    unmount();
    await advance(120_000);
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('loads again when the tab gets focus, at most every 5 seconds', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValue(envelope({}));
    renderHook(() => useQuery('public/overview', get('/api/v1/overview')), { wrapper });
    await flush();
    expect(request).toHaveBeenCalledTimes(1);

    await advance(4999);
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await flush();
    expect(request).toHaveBeenCalledTimes(1);

    await advance(1);
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await flush();
    expect(request).toHaveBeenCalledTimes(2);

    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
    });
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('does not load on focus with revalidateOnFocus off', async () => {
    const { request, wrapper } = setup();
    request.mockResolvedValue(envelope({}));
    renderHook(() => useQuery('public/overview', get('/api/v1/overview'), { revalidateOnFocus: false }), { wrapper });
    await flush();

    await advance(60_000);
    act(() => {
      window.dispatchEvent(new Event('focus'));
    });
    await flush();
    expect(request).toHaveBeenCalledTimes(1);
  });
});

describe('useMutation', () => {
  const pledge = (api: ApiClient, needId: string) => api.public.contributor.pledges.create(needId);

  it('is pending while the mutation runs and resolves with the envelope', async () => {
    const { request, sent, wrapper } = setup();
    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);
    const { result } = renderHook(() => useMutation(pledge), { wrapper });

    expect(result.current.isPending).toBe(false);
    expect(result.current.error).toBeUndefined();

    let returned: Promise<unknown> = Promise.resolve();
    act(() => {
      returned = result.current.run('need_1');
    });
    expect(result.current.isPending).toBe(true);
    expect(sent(0)).toMatchObject({
      method: 'POST',
      path: '/api/v1/me/contributor/pledges',
      body: { need_id: 'need_1' },
    });

    const created = envelope({ status: 'open' });
    await act(async () => {
      answer.resolve(created);
      await returned;
    });

    expect(result.current.isPending).toBe(false);
    expect(result.current.error).toBeUndefined();
    await expect(returned).resolves.toBe(created);
  });

  it('resolves with undefined and carries the ApiError when the mutation fails', async () => {
    const { request, wrapper } = setup();
    const failure = new ApiError({
      type: 'about:blank',
      title: 'Validation failed',
      status: 400,
      code: 'validation',
      errors: [{ field: 'need_id', message: 'This need is closed.' }],
    });
    request.mockRejectedValueOnce(failure);
    const { result } = renderHook(() => useMutation(pledge), { wrapper });

    let returned: unknown = 'not run';
    await act(async () => {
      returned = await result.current.run('need_1');
    });

    expect(returned).toBeUndefined();
    expect(result.current.error).toBe(failure);
    expect(result.current.error?.fieldErrors).toEqual({ need_id: 'This need is closed.' });
    expect(result.current.isPending).toBe(false);
  });

  it('wraps anything else that was thrown into a network ApiError', async () => {
    const { request, wrapper } = setup();
    request.mockRejectedValueOnce(new TypeError('Failed to fetch'));
    const { result } = renderHook(() => useMutation(pledge), { wrapper });

    await act(async () => {
      await result.current.run('need_1');
    });

    expect(result.current.error).toBeInstanceOf(ApiError);
    expect(result.current.error?.code).toBe('network');
  });

  it('reset() clears the error', async () => {
    const { request, wrapper } = setup();
    request.mockRejectedValueOnce(new ApiError(UNAVAILABLE));
    const { result } = renderHook(() => useMutation(pledge), { wrapper });
    await act(async () => {
      await result.current.run('need_1');
    });
    expect(result.current.error).toBeDefined();

    act(() => result.current.reset());

    expect(result.current.error).toBeUndefined();
    expect(result.current.isPending).toBe(false);
  });

  it('clears the error of the last run when the next one starts', async () => {
    const { request, wrapper } = setup();
    request.mockRejectedValueOnce(new ApiError(UNAVAILABLE));
    const { result } = renderHook(() => useMutation(pledge), { wrapper });
    await act(async () => {
      await result.current.run('need_1');
    });
    expect(result.current.error).toBeDefined();

    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);
    let returned: Promise<unknown> = Promise.resolve();
    act(() => {
      returned = result.current.run('need_1');
    });
    expect(result.current.error).toBeUndefined();
    expect(result.current.isPending).toBe(true);

    await act(async () => {
      answer.resolve(envelope({ status: 'open' }));
      await returned;
    });
    expect(result.current.error).toBeUndefined();
    expect(result.current.isPending).toBe(false);
  });

  it('passes the input to the mutation of the latest render', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValue(envelope(undefined));
    const { result, rerender } = renderHook(
      ({ resource }: { resource: 'saved-views' | 'pledges' }) =>
        useMutation((api, id: string) =>
          resource === 'saved-views' ? api.admin.savedViews.remove(id) : api.public.contributor.pledges.withdraw(id),
        ),
      { wrapper, initialProps: { resource: 'saved-views' } },
    );

    await act(async () => {
      await result.current.run('view 1');
    });
    rerender({ resource: 'pledges' });
    await act(async () => {
      await result.current.run('need_2');
    });

    expect(sent(0)).toMatchObject({ method: 'DELETE', path: '/api/admin/v1/saved-views/view%201' });
    expect(sent(1)).toMatchObject({ method: 'DELETE', path: '/api/v1/me/contributor/pledges/need_2' });
  });
});

describe('toSortParam', () => {
  const cases: { sort: ListTableSort | null | undefined; expected: string | undefined }[] = [
    { sort: { id: 'name', desc: false }, expected: 'name' },
    { sort: { id: 'nodes_online', desc: true }, expected: '-nodes_online' },
    { sort: null, expected: undefined },
    { sort: undefined, expected: undefined },
  ];

  it.each(cases)('turns $sort into $expected', ({ sort, expected }) => {
    expect(toSortParam(sort)).toBe(expected);
  });
});

describe('useListTable', () => {
  const listUsers = (api: ApiClient, request: ListTableRequest, signal: AbortSignal) =>
    api.admin.records('users', request, { signal });

  function page(
    ids: string[],
    nextCursor: string | null,
    total: number | null = null,
  ): Envelope<AdminRecord[]> {
    return {
      data: ids.map((id) => ({ id })),
      meta: META,
      page: { next_cursor: nextCursor, total, limit: 50 },
    };
  }

  const ids = (rows: AdminRecord[]) => rows.map((row) => row.id);

  it('shows the first page from initial without a request', async () => {
    const { request, wrapper } = setup();
    const initial = page(['a', 'b'], 'c1', 5);
    const { result } = renderHook(() => useListTable('admin/users', listUsers, { initial }), { wrapper });
    await flush();

    expect(request).not.toHaveBeenCalled();
    expect(result.current.table).toMatchObject({
      rows: [{ id: 'a' }, { id: 'b' }],
      loading: false,
      loadingMore: false,
      error: null,
      hasMore: true,
      totalRows: 5,
      sort: null,
      manualSorting: true,
    });
    expect(result.current.table.demo).toBeUndefined();
    expect(result.current.sort).toBeNull();
    expect(result.current.list.rows).toBe(result.current.table.rows);
  });

  it('loads the first page when there is no initial', async () => {
    const { request, sent, wrapper } = setup();
    const answer = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(answer.promise);
    const { result } = renderHook(() => useListTable('admin/users', listUsers), { wrapper });

    expect(result.current.table.loading).toBe(true);
    expect(result.current.table.rows).toEqual([]);
    expect(sent(0)).toMatchObject({ method: 'GET', path: '/api/admin/v1/users' });
    expect(sent(0).query).toEqual({ cursor: null, limit: 50, sort: undefined });

    await act(async () => {
      answer.resolve(page(['a', 'b'], null, 2));
    });

    expect(ids(result.current.table.rows)).toEqual(['a', 'b']);
    expect(result.current.table).toMatchObject({ loading: false, hasMore: false, totalRows: 2 });
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('appends the next page by cursor until there is none', async () => {
    const { request, sent, wrapper } = setup();
    const initial = page(['a', 'b'], 'c1', 5);
    const { result } = renderHook(() => useListTable('admin/users', listUsers, { initial }), { wrapper });

    const second = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(second.promise);
    act(() => result.current.table.onLoadMore());

    expect(sent(0).query).toEqual({ cursor: 'c1', limit: 50, sort: undefined });
    expect(result.current.table.loadingMore).toBe(true);
    expect(result.current.table.loading).toBe(false);
    expect(ids(result.current.table.rows)).toEqual(['a', 'b']);

    await act(async () => {
      second.resolve(page(['c', 'd'], 'c2', 5));
    });
    expect(ids(result.current.table.rows)).toEqual(['a', 'b', 'c', 'd']);
    expect(result.current.table).toMatchObject({ loadingMore: false, hasMore: true, totalRows: 5 });

    request.mockResolvedValueOnce(page(['e'], null));
    await act(async () => {
      result.current.table.onLoadMore();
    });
    expect(sent(1).query).toEqual({ cursor: 'c2', limit: 50, sort: undefined });
    expect(ids(result.current.table.rows)).toEqual(['a', 'b', 'c', 'd', 'e']);
    expect(result.current.table.hasMore).toBe(false);
    // The last page reported no total: the known one stays.
    expect(result.current.table.totalRows).toBe(5);

    await act(async () => {
      result.current.table.onLoadMore();
    });
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('sends one request when more is asked for twice', async () => {
    const { request, wrapper } = setup();
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a'], 'c1') }),
      { wrapper },
    );
    request.mockReturnValue(deferred<Envelope<unknown>>().promise);

    act(() => result.current.table.onLoadMore());
    act(() => result.current.table.onLoadMore());

    expect(request).toHaveBeenCalledTimes(1);
  });

  it('starts over on a sort change and passes the sort to the fetcher', async () => {
    const { request, sent, wrapper } = setup();
    const initial = page(['a', 'b'], 'c1', 5);
    const { result } = renderHook(() => useListTable('admin/users', listUsers, { initial }), { wrapper });

    const sorted = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(sorted.promise);
    act(() => result.current.table.onSortChange({ id: 'email', desc: true }));

    expect(request).toHaveBeenCalledTimes(1);
    expect(sent(0).query).toEqual({ cursor: null, limit: 50, sort: '-email' });
    expect(result.current.table.sort).toEqual({ id: 'email', desc: true });
    expect(result.current.sort).toEqual({ id: 'email', desc: true });
    expect(result.current.table.rows).toEqual([]);
    expect(result.current.table.loading).toBe(true);

    await act(async () => {
      sorted.resolve(page(['z', 'y'], 's1', 5));
    });
    expect(ids(result.current.table.rows)).toEqual(['z', 'y']);
    expect(result.current.table.loading).toBe(false);

    request.mockResolvedValueOnce(page(['x'], null, 5));
    await act(async () => {
      result.current.table.onLoadMore();
    });
    expect(sent(1).query).toEqual({ cursor: 's1', limit: 50, sort: '-email' });
    expect(ids(result.current.table.rows)).toEqual(['z', 'y', 'x']);
  });

  const sorts: { sort: ListTableSort; param: string }[] = [
    { sort: { id: 'email', desc: false }, param: 'email' },
    { sort: { id: 'last_login_at', desc: true }, param: '-last_login_at' },
  ];

  it.each(sorts)('requests the sort $param', async ({ sort, param }) => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValue(page([], null));
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a'], 'c1') }),
      { wrapper },
    );

    await act(async () => {
      result.current.table.onSortChange(sort);
    });
    expect(sent(0).query).toMatchObject({ cursor: null, sort: param });
  });

  it('loads the unsorted list again when the sort is removed', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValueOnce(page(['z'], null)).mockResolvedValueOnce(page(['a', 'b'], 'c1'));
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a', 'b'], 'c1') }),
      { wrapper },
    );

    await act(async () => {
      result.current.table.onSortChange({ id: 'email', desc: false });
    });
    await act(async () => {
      result.current.table.onSortChange(null);
    });

    expect(sent(1).query).toEqual({ cursor: null, limit: 50, sort: undefined });
    expect(ids(result.current.table.rows)).toEqual(['a', 'b']);
    expect(result.current.table.sort).toBeNull();
  });

  it('drops the answer of a request the sort change made obsolete', async () => {
    const { request, sent, wrapper } = setup();
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a', 'b'], 'c1') }),
      { wrapper },
    );

    const more = deferred<Envelope<unknown>>();
    const sorted = deferred<Envelope<unknown>>();
    request.mockReturnValueOnce(more.promise).mockReturnValueOnce(sorted.promise);
    act(() => result.current.table.onLoadMore());
    act(() => result.current.table.onSortChange({ id: 'email', desc: false }));

    expect(sent(0).signal?.aborted).toBe(true);
    expect(sent(1).signal?.aborted).toBe(false);

    await act(async () => {
      more.resolve(page(['c', 'd'], 'c2'));
    });
    expect(result.current.table.rows).toEqual([]);
    expect(result.current.table.loading).toBe(true);

    await act(async () => {
      sorted.resolve(page(['z'], null));
    });
    expect(ids(result.current.table.rows)).toEqual(['z']);
  });

  it('uses defaultSort for the first request and for more', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValueOnce(page(['c'], null));
    const { result } = renderHook(
      () =>
        useListTable('admin/users', listUsers, {
          initial: page(['a', 'b'], 'c1'),
          defaultSort: { id: 'created_at', desc: true },
        }),
      { wrapper },
    );
    expect(result.current.table.sort).toEqual({ id: 'created_at', desc: true });

    await act(async () => {
      result.current.table.onLoadMore();
    });
    expect(sent(0).query).toEqual({ cursor: 'c1', limit: 50, sort: '-created_at' });
  });

  it('asks for pageSize rows', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValueOnce(page([], null));
    renderHook(() => useListTable('admin/users', listUsers, { pageSize: 200 }), { wrapper });
    await flush();
    expect(sent(0).query).toMatchObject({ limit: 200 });
  });

  it('starts over when the parameters change', async () => {
    const { request, sent, wrapper } = setup();
    request.mockResolvedValueOnce(page(['ada'], null, 1));
    const { result, rerender } = renderHook(
      ({ q }: { q: string }) =>
        useListTable(
          'admin/users',
          (api, listRequest, signal) => api.admin.records('users', { ...listRequest, q }, { signal }),
          { initial: page(['a', 'b'], 'c1', 5), params: { q } },
        ),
      { wrapper, initialProps: { q: '' } },
    );
    await flush();
    expect(request).not.toHaveBeenCalled();

    rerender({ q: 'ada' });
    await flush();

    expect(sent(0).query).toEqual({ cursor: null, limit: 50, sort: undefined, q: 'ada' });
    expect(ids(result.current.table.rows)).toEqual(['ada']);
    expect(result.current.table.totalRows).toBe(1);

    rerender({ q: 'ada' });
    await flush();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('gives the problem to the table when the first page fails, and loads again on retry', async () => {
    const { request, wrapper } = setup();
    request.mockRejectedValueOnce(new ApiError(UNAVAILABLE));
    const { result } = renderHook(() => useListTable('admin/users', listUsers), { wrapper });
    await flush();

    expect(result.current.table.error).toBe(UNAVAILABLE);
    expect(result.current.table.loading).toBe(false);
    expect(result.current.table.rows).toEqual([]);

    request.mockResolvedValueOnce(page(['a'], null));
    await act(async () => {
      result.current.table.onRetry();
    });

    expect(result.current.table.error).toBeNull();
    expect(ids(result.current.table.rows)).toEqual(['a']);
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('keeps the loaded rows when loading more fails', async () => {
    const { request, wrapper } = setup();
    const failure = new ApiError(UNAVAILABLE);
    request.mockRejectedValueOnce(failure);
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a', 'b'], 'c1') }),
      { wrapper },
    );

    await act(async () => {
      result.current.table.onLoadMore();
    });

    expect(ids(result.current.table.rows)).toEqual(['a', 'b']);
    expect(result.current.table.loadingMore).toBe(false);
    // The table shows its error state only instead of rows, never over them.
    expect(result.current.table.error).toBeNull();
    expect(result.current.list.error).toBe(failure);
  });

  it('passes the demo mark of the answer on', async () => {
    const { wrapper } = setup();
    const initial: Envelope<AdminRecord[]> = { ...page(['a'], null), meta: { ...META, demo: true } };
    const { result } = renderHook(() => useListTable('admin/users', listUsers, { initial }), { wrapper });
    expect(result.current.table.demo).toBe(true);
  });

  it('waits while enabled is false', async () => {
    const { request, wrapper } = setup();
    const { result } = renderHook(() => useListTable('admin/users', listUsers, { enabled: false }), { wrapper });
    await flush();

    expect(request).not.toHaveBeenCalled();
    expect(result.current.table.loading).toBe(false);
    expect(result.current.table.rows).toEqual([]);
  });

  it('aborts the running request on unmount', async () => {
    const { request, sent, wrapper } = setup();
    request.mockReturnValueOnce(deferred<Envelope<unknown>>().promise);
    const { unmount } = renderHook(() => useListTable('admin/users', listUsers), { wrapper });
    expect(sent(0).signal?.aborted).toBe(false);

    unmount();
    expect(sent(0).signal?.aborted).toBe(true);
  });

  it('list.update() patches the loaded rows in place', async () => {
    const { request, wrapper } = setup();
    const { result } = renderHook(
      () => useListTable('admin/users', listUsers, { initial: page(['a', 'b'], null, 2) }),
      { wrapper },
    );

    act(() => result.current.list.update((rows) => rows.filter((row) => row.id !== 'a')));

    expect(ids(result.current.table.rows)).toEqual(['b']);
    expect(request).not.toHaveBeenCalled();
  });
});
