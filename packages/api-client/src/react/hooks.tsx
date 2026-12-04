'use client';

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';

import type { ApiClient } from '../client';
import { toApiError, type ApiError } from '../errors';
import { getApiClient } from '../index';
import {
  ADMIN_STREAM_PATH,
  openStream,
  PUBLIC_STREAM_PATH,
  type StreamState,
} from '../stream';
import type { AdminStreamEvent, Envelope, Meta, StreamEvent } from '../types';
import { EMPTY_ENTRY, QueryStore } from './store';

// ---------------------------------------------------------------------------
// Provider
// ---------------------------------------------------------------------------

interface ApiContextValue {
  client: ApiClient | null;
  store: QueryStore;
}

const defaultStore = new QueryStore();
const ApiContext = createContext<ApiContextValue>({ client: null, store: defaultStore });

export interface ApiProviderProps {
  /** Defaults to getApiClient(). Tests pass a client over a fake transport. */
  client?: ApiClient;
  /** Defaults to one store per page. Tests pass a fresh one. */
  store?: QueryStore;
  children: ReactNode;
}

export function ApiProvider({ client, store, children }: ApiProviderProps) {
  const value = useMemo(
    () => ({ client: client ?? null, store: store ?? defaultStore }),
    [client, store],
  );
  return <ApiContext.Provider value={value}>{children}</ApiContext.Provider>;
}

export function useApiClient(): ApiClient {
  return useContext(ApiContext).client ?? getApiClient();
}

// ---------------------------------------------------------------------------
// useQuery
// ---------------------------------------------------------------------------

export interface QueryOptions<T> {
  /** What the server component already fetched. Shown at once, no request on mount. */
  fallbackData?: Envelope<T> | undefined;
  /** Refetch every n ms while the tab is visible. 0 turns it off. */
  refreshInterval?: number;
  /** Refetch when the tab gets focus again. Default true. */
  revalidateOnFocus?: boolean;
  /** Keep showing the data of the previous key while a new key loads. Default true. */
  keepPreviousData?: boolean;
  /** Set false to wait, e.g. until a parameter is known. */
  enabled?: boolean;
}

export interface QueryResult<T> {
  data: T | undefined;
  envelope: Envelope<T> | undefined;
  meta: Meta | undefined;
  /** Set when the last request failed. `data` may still hold the last good answer. */
  error: ApiError | undefined;
  /** True while there is nothing to show yet. */
  isLoading: boolean;
  /** True while a request is running, also in the background. */
  isValidating: boolean;
  /** Fetches again now. */
  reload: () => Promise<void>;
  /** Replaces the cached data, e.g. after a mutation or a stream event. */
  write: (envelope: Envelope<T>) => void;
}

const FOCUS_THROTTLE_MS = 5000;

/**
 * Loads one resource and keeps it fresh.
 *
 *   const { data, meta, error, isLoading } = useQuery('overview', (api, signal) =>
 *     api.public.overview({ signal }), { refreshInterval: 30_000, fallbackData });
 *
 * The key identifies the resource in the cache. Put every parameter of the request into it.
 * A null key means "do not load".
 */
export function useQuery<T>(
  key: string | null,
  fetcher: (client: ApiClient, signal: AbortSignal) => Promise<Envelope<T>>,
  options: QueryOptions<T> = {},
): QueryResult<T> {
  const {
    fallbackData,
    refreshInterval = 0,
    revalidateOnFocus = true,
    keepPreviousData = true,
    enabled = true,
  } = options;
  const client = useApiClient();
  const { store } = useContext(ApiContext);
  const activeKey = enabled ? key : null;

  const fetcherRef = useRef(fetcher);
  useEffect(() => {
    fetcherRef.current = fetcher;
  });

  const subscribe = useCallback(
    (listener: () => void) => (activeKey === null ? () => {} : store.subscribe(activeKey, listener)),
    [store, activeKey],
  );
  const getSnapshot = useCallback(
    () => (activeKey === null ? EMPTY_ENTRY : store.get(activeKey)),
    [store, activeKey],
  );
  const entry = useSyncExternalStore(subscribe, getSnapshot, () => EMPTY_ENTRY);

  const revalidate = useCallback(
    () =>
      activeKey === null
        ? Promise.resolve()
        : store.revalidate(
            activeKey,
            (signal) => fetcherRef.current(client, signal) as Promise<Envelope<unknown>>,
          ),
    [store, activeKey, client],
  );

  // First load. With fallback data the cache is seeded instead and the first request is skipped.
  // The fallback belongs to the key it is passed with: a later key must not be seeded with the
  // data of the first one. Declared before the load effect so it runs first.
  const fallbackRef = useRef(fallbackData);
  useEffect(() => {
    fallbackRef.current = fallbackData;
  });
  useEffect(() => {
    if (activeKey === null) return;
    if (store.get(activeKey).fetchedAt > 0) return;
    if (fallbackRef.current) {
      store.seed(activeKey, fallbackRef.current as Envelope<unknown>);
      return;
    }
    void revalidate();
  }, [store, activeKey, revalidate]);

  useEffect(() => {
    if (activeKey === null || refreshInterval <= 0) return;
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') void revalidate();
    }, refreshInterval);
    return () => clearInterval(timer);
  }, [activeKey, refreshInterval, revalidate]);

  useEffect(() => {
    if (activeKey === null || !revalidateOnFocus) return;
    const onFocus = () => {
      if (document.visibilityState !== 'visible') return;
      if (Date.now() - store.get(activeKey).fetchedAt < FOCUS_THROTTLE_MS) return;
      void revalidate();
    };
    window.addEventListener('focus', onFocus);
    document.addEventListener('visibilitychange', onFocus);
    return () => {
      window.removeEventListener('focus', onFocus);
      document.removeEventListener('visibilitychange', onFocus);
    };
  }, [store, activeKey, revalidateOnFocus, revalidate]);

  const current = (entry.envelope ?? (entry.fetchedAt === 0 ? fallbackData : undefined)) as
    | Envelope<T>
    | undefined;

  // Remember the last data across key changes (adjusting state during render, no effect needed).
  const [previous, setPrevious] = useState(current);
  if (current !== undefined && current !== previous) setPrevious(current);

  const envelope = current ?? (keepPreviousData && !entry.error ? previous : undefined);

  const write = useCallback(
    (next: Envelope<T>) => {
      if (activeKey !== null) store.write(activeKey, next as Envelope<unknown>);
    },
    [store, activeKey],
  );

  return {
    data: envelope?.data,
    envelope,
    meta: envelope?.meta,
    error: entry.error,
    isLoading: activeKey !== null && envelope === undefined && entry.error === undefined,
    isValidating: entry.isValidating,
    reload: revalidate,
    write,
  };
}

// ---------------------------------------------------------------------------
// useInfiniteList
// ---------------------------------------------------------------------------

export interface InfiniteListOptions<T> {
  /** First page from the server component. */
  initial?: Envelope<T[]> | undefined;
  enabled?: boolean;
}

export interface InfiniteListResult<T> {
  rows: T[];
  /** Total matching rows if the API reported it. */
  total: number | null;
  meta: Meta | undefined;
  hasMore: boolean;
  /** True while the first page loads. */
  isLoading: boolean;
  isLoadingMore: boolean;
  error: ApiError | undefined;
  loadMore: () => void;
  reload: () => void;
  /** Patches loaded rows in place, e.g. from a stream event. */
  update: (patch: (rows: T[]) => T[]) => void;
}

interface ListState<T> {
  key: string | null;
  rows: T[];
  total: number | null;
  meta: Meta | undefined;
  cursor: string | null;
  done: boolean;
  loading: 'first' | 'more' | null;
  error: ApiError | undefined;
}

function initialListState<T>(key: string | null, initial: Envelope<T[]> | undefined): ListState<T> {
  return {
    key,
    rows: initial?.data ?? [],
    total: initial?.page?.total ?? null,
    meta: initial?.meta,
    cursor: initial?.page?.next_cursor ?? null,
    done: initial ? !initial.page?.next_cursor : false,
    loading: null,
    error: undefined,
  };
}

/**
 * Loads a cursor-paged list page by page. A new key (new filters, new sort) starts over.
 *
 *   const list = useInfiniteList(`nodes:${JSON.stringify(params)}`, (api, cursor, signal) =>
 *     api.admin.nodes.list({ ...params, cursor, limit: 200 }, { signal }));
 */
export function useInfiniteList<T>(
  key: string | null,
  fetchPage: (client: ApiClient, cursor: string | null, signal: AbortSignal) => Promise<Envelope<T[]>>,
  options: InfiniteListOptions<T> = {},
): InfiniteListResult<T> {
  const { initial, enabled = true } = options;
  const client = useApiClient();
  const activeKey = enabled ? key : null;

  const [state, setState] = useState<ListState<T>>(() => initialListState(activeKey, initial));
  const stateRef = useRef(state);
  const fetchRef = useRef(fetchPage);
  const abortRef = useRef<AbortController | null>(null);
  const usedInitialRef = useRef(initial !== undefined);
  useEffect(() => {
    fetchRef.current = fetchPage;
    stateRef.current = state;
  });

  const load = useCallback(
    (mode: 'first' | 'more') => {
      if (activeKey === null) return;
      abortRef.current?.abort();
      const controller = new AbortController();
      abortRef.current = controller;
      const cursor = mode === 'first' ? null : stateRef.current.cursor;
      setState((prev) =>
        mode === 'first'
          ? { ...initialListState<T>(activeKey, undefined), rows: prev.key === activeKey ? prev.rows : [], loading: 'first' }
          : { ...prev, loading: 'more', error: undefined },
      );
      fetchRef.current(client, cursor, controller.signal).then(
        (envelope) => {
          if (controller.signal.aborted) return;
          setState((prev) => ({
            key: activeKey,
            rows: mode === 'first' ? envelope.data : [...prev.rows, ...envelope.data],
            total: envelope.page?.total ?? prev.total,
            meta: envelope.meta,
            cursor: envelope.page?.next_cursor ?? null,
            done: !envelope.page?.next_cursor,
            loading: null,
            error: undefined,
          }));
        },
        (error: unknown) => {
          if (controller.signal.aborted) return;
          setState((prev) => ({ ...prev, loading: null, error: toApiError(error) }));
        },
      );
    },
    [activeKey, client],
  );

  useEffect(() => {
    if (activeKey === null) return;
    if (usedInitialRef.current) {
      // The first key was rendered from server data.
      usedInitialRef.current = false;
      return;
    }
    load('first');
    return () => abortRef.current?.abort();
  }, [activeKey, load]);

  const loadMore = useCallback(() => {
    const current = stateRef.current;
    if (current.loading || current.done || current.error) return;
    load('more');
  }, [load]);

  const reload = useCallback(() => load('first'), [load]);
  const update = useCallback((patch: (rows: T[]) => T[]) => {
    setState((prev) => ({ ...prev, rows: patch(prev.rows) }));
  }, []);

  return {
    rows: state.rows,
    total: state.total,
    meta: state.meta,
    hasMore: !state.done,
    isLoading: state.loading === 'first' || (activeKey !== null && state.key !== activeKey),
    isLoadingMore: state.loading === 'more',
    error: state.error,
    loadMore,
    reload,
    update,
  };
}

// ---------------------------------------------------------------------------
// useMutation
// ---------------------------------------------------------------------------

export interface MutationResult<TInput, TOutput> {
  /** Runs the mutation. Resolves with the envelope, or undefined when it failed (see `error`). */
  run: (input: TInput) => Promise<Envelope<TOutput> | undefined>;
  isPending: boolean;
  error: ApiError | undefined;
  reset: () => void;
}

/**
 *   const pause = useMutation((api, id: string) => api.admin.nodes.action(id, { action: 'pause', reason }));
 *   const result = await pause.run(node.id);
 */
export function useMutation<TInput, TOutput>(
  mutate: (client: ApiClient, input: TInput) => Promise<Envelope<TOutput>>,
): MutationResult<TInput, TOutput> {
  const client = useApiClient();
  const [isPending, setPending] = useState(false);
  const [error, setError] = useState<ApiError | undefined>(undefined);
  const mutateRef = useRef(mutate);
  useEffect(() => {
    mutateRef.current = mutate;
  });

  const run = useCallback(
    async (input: TInput) => {
      setPending(true);
      setError(undefined);
      try {
        return await mutateRef.current(client, input);
      } catch (cause) {
        setError(toApiError(cause));
        return undefined;
      } finally {
        setPending(false);
      }
    },
    [client],
  );
  const reset = useCallback(() => setError(undefined), []);

  return { run, isPending, error, reset };
}

// ---------------------------------------------------------------------------
// useStream
// ---------------------------------------------------------------------------

export interface UseStreamOptions {
  enabled?: boolean;
}

/**
 * Subscribes to the live stream while the component is mounted. Reconnects on its own.
 * Returns the connection state for a live indicator.
 */
export function useStream(
  surface: 'public',
  onEvent: (event: StreamEvent) => void,
  options?: UseStreamOptions,
): StreamState;
export function useStream(
  surface: 'admin',
  onEvent: (event: AdminStreamEvent) => void,
  options?: UseStreamOptions,
): StreamState;
export function useStream(
  surface: 'public' | 'admin',
  onEvent: ((event: StreamEvent) => void) | ((event: AdminStreamEvent) => void),
  options: UseStreamOptions = {},
): StreamState {
  const enabled = options.enabled ?? true;
  const [state, setState] = useState<StreamState>('connecting');
  const handlerRef = useRef(onEvent);
  useEffect(() => {
    handlerRef.current = onEvent;
  });

  useEffect(() => {
    if (!enabled) return;
    const handle = openStream<AdminStreamEvent>(
      surface === 'admin' ? ADMIN_STREAM_PATH : PUBLIC_STREAM_PATH,
      {
        onEvent: (event) => (handlerRef.current as (event: AdminStreamEvent) => void)(event),
        onState: setState,
      },
    );
    return () => handle.close();
  }, [surface, enabled]);

  return enabled ? state : 'closed';
}
