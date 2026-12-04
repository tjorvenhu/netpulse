import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiError } from '../errors';
import type { Envelope } from '../types';
import { EMPTY_ENTRY, QueryStore } from './store';

const NOW = new Date('2026-12-04T10:00:00Z');

function envelope(data: unknown): Envelope<unknown> {
  return { data, meta: { generated_at: NOW.toISOString() } };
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

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ['Date'] });
});

afterEach(() => {
  vi.useRealTimers();
});

describe('QueryStore', () => {
  it('answers an unknown key with the empty entry', () => {
    const store = new QueryStore();
    expect(store.get('nothing')).toBe(EMPTY_ENTRY);
    expect(EMPTY_ENTRY).toEqual({ envelope: undefined, error: undefined, isValidating: false, fetchedAt: 0 });
    expect(Object.isFrozen(EMPTY_ENTRY)).toBe(true);
  });

  it('marks a key as validating, then stores the answer with the time', async () => {
    const store = new QueryStore();
    const answer = deferred<Envelope<unknown>>();
    const fetcher = vi.fn(() => answer.promise);

    const done = store.revalidate('overview', fetcher);
    expect(store.get('overview')).toEqual({ ...EMPTY_ENTRY, isValidating: true });
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(fetcher.mock.calls[0]).toEqual([expect.any(AbortSignal)]);

    const overview = envelope({ nodes_online: 4800 });
    answer.resolve(overview);
    await done;

    expect(store.get('overview')).toEqual({
      envelope: overview,
      error: undefined,
      isValidating: false,
      fetchedAt: NOW.getTime(),
    });
  });

  it('shares the running request of a key and fetches again once it is done', async () => {
    const store = new QueryStore();
    const answer = deferred<Envelope<unknown>>();
    const fetcher = vi.fn(() => answer.promise);

    const first = store.revalidate('overview', fetcher);
    const second = store.revalidate('overview', fetcher);
    expect(second).toBe(first);
    expect(fetcher).toHaveBeenCalledTimes(1);

    answer.resolve(envelope(1));
    await first;

    await store.revalidate('overview', () => Promise.resolve(envelope(2)));
    expect(store.get('overview').envelope?.data).toBe(2);
  });

  it('does not share requests between keys', async () => {
    const store = new QueryStore();
    const fetcher = vi.fn(() => Promise.resolve(envelope(1)));
    await Promise.all([store.revalidate('countries/DE', fetcher), store.revalidate('countries/FR', fetcher)]);
    expect(fetcher).toHaveBeenCalledTimes(2);
  });

  it('keeps the last good data next to the error', async () => {
    const store = new QueryStore();
    const overview = envelope({ nodes_online: 4800 });
    await store.revalidate('overview', () => Promise.resolve(overview));

    const failure = new ApiError({ type: 'about:blank', title: 'Unavailable', status: 503, code: 'unavailable' });
    vi.setSystemTime(NOW.getTime() + 30_000);
    await store.revalidate('overview', () => Promise.reject(failure));

    expect(store.get('overview')).toEqual({
      envelope: overview,
      error: failure,
      isValidating: false,
      fetchedAt: NOW.getTime() + 30_000,
    });

    await store.revalidate('overview', () => Promise.resolve(envelope({ nodes_online: 4810 })));
    expect(store.get('overview').error).toBeUndefined();
  });

  it('stores anything that was thrown as an ApiError and resolves', async () => {
    const store = new QueryStore();
    await expect(store.revalidate('overview', () => Promise.reject(new TypeError('offline')))).resolves.toBeUndefined();

    const { error } = store.get('overview');
    expect(error).toBeInstanceOf(ApiError);
    expect(error?.code).toBe('network');
    expect(error?.detail).toBe('offline');
  });

  it('seeds a key once and never over existing data', async () => {
    const store = new QueryStore();
    const rendered = envelope('rendered on the server');
    store.seed('overview', rendered);
    expect(store.get('overview')).toEqual({
      envelope: rendered,
      error: undefined,
      isValidating: false,
      fetchedAt: NOW.getTime(),
    });

    store.seed('overview', envelope('late'));
    expect(store.get('overview').envelope).toBe(rendered);

    const fetched = envelope('fetched');
    await store.revalidate('status', () => Promise.resolve(fetched));
    store.seed('status', envelope('late'));
    expect(store.get('status').envelope).toBe(fetched);
  });

  it('write() replaces the data and clears the error', async () => {
    const store = new QueryStore();
    await store.revalidate('scheduler', () => Promise.reject(new Error('offline')));
    expect(store.get('scheduler').error).toBeDefined();

    const next = envelope({ paused: true });
    store.write('scheduler', next);
    expect(store.get('scheduler')).toEqual({
      envelope: next,
      error: undefined,
      isValidating: false,
      fetchedAt: NOW.getTime(),
    });
  });

  it('replaces an entry instead of changing it', async () => {
    const store = new QueryStore();
    store.seed('overview', envelope(1));
    const before = store.get('overview');
    const snapshot = { ...before };

    store.write('overview', envelope(2));
    await store.revalidate('overview', () => Promise.resolve(envelope(3)));

    expect(store.get('overview')).not.toBe(before);
    expect(before).toEqual(snapshot);
  });

  it('tells the subscribers of a key, and only them, until they unsubscribe', async () => {
    const store = new QueryStore();
    const overview = vi.fn();
    const status = vi.fn();
    const unsubscribe = store.subscribe('overview', overview);
    store.subscribe('status', status);

    store.seed('overview', envelope(1));
    expect(overview).toHaveBeenCalledTimes(1);

    // Once for "validating", once for the answer.
    await store.revalidate('overview', () => Promise.resolve(envelope(2)));
    expect(overview).toHaveBeenCalledTimes(3);

    store.write('overview', envelope(3));
    expect(overview).toHaveBeenCalledTimes(4);
    expect(status).not.toHaveBeenCalled();

    unsubscribe();
    store.write('overview', envelope(4));
    expect(overview).toHaveBeenCalledTimes(4);
  });

  it('clear() empties the cache and tells every subscriber', () => {
    const store = new QueryStore();
    const overview = vi.fn();
    const status = vi.fn();
    store.seed('overview', envelope(1));
    store.seed('status', envelope(2));
    store.subscribe('overview', overview);
    store.subscribe('status', status);

    store.clear();

    expect(store.get('overview')).toBe(EMPTY_ENTRY);
    expect(store.get('status')).toBe(EMPTY_ENTRY);
    expect(overview).toHaveBeenCalledTimes(1);
    expect(status).toHaveBeenCalledTimes(1);
  });
});
