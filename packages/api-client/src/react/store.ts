import { toApiError, type ApiError } from '../errors';
import type { Envelope } from '../types';

/** State of one cache key. Replaced, never mutated, so it works as a useSyncExternalStore snapshot. */
export interface QueryEntry {
  envelope: Envelope<unknown> | undefined;
  error: ApiError | undefined;
  isValidating: boolean;
  /** Date.now() of the last successful or failed fetch, 0 before the first. */
  fetchedAt: number;
}

export const EMPTY_ENTRY: QueryEntry = Object.freeze({
  envelope: undefined,
  error: undefined,
  isValidating: false,
  fetchedAt: 0,
});

type Fetcher = (signal: AbortSignal) => Promise<Envelope<unknown>>;

/**
 * A minimal stale-while-revalidate cache: one entry per key, concurrent requests for a key are
 * shared, subscribers are told when an entry changes.
 */
export class QueryStore {
  private entries = new Map<string, QueryEntry>();
  private listeners = new Map<string, Set<() => void>>();
  private inFlight = new Map<string, Promise<void>>();

  get(key: string): QueryEntry {
    return this.entries.get(key) ?? EMPTY_ENTRY;
  }

  subscribe(key: string, listener: () => void): () => void {
    let set = this.listeners.get(key);
    if (!set) {
      set = new Set();
      this.listeners.set(key, set);
    }
    set.add(listener);
    return () => {
      set.delete(listener);
      if (set.size === 0) this.listeners.delete(key);
    };
  }

  private set(key: string, entry: QueryEntry): void {
    this.entries.set(key, entry);
    for (const listener of this.listeners.get(key) ?? []) listener();
  }

  /** Puts data into the cache without a request, e.g. what the server rendered with. */
  seed(key: string, envelope: Envelope<unknown>): void {
    if (this.entries.has(key)) return;
    this.set(key, { envelope, error: undefined, isValidating: false, fetchedAt: Date.now() });
  }

  /** Replaces the data of a key, e.g. after a mutation or a stream event. */
  write(key: string, envelope: Envelope<unknown>): void {
    this.set(key, { ...this.get(key), envelope, error: undefined, fetchedAt: Date.now() });
  }

  /** Fetches a key. A request that is already running for the key is reused. */
  revalidate(key: string, fetcher: Fetcher): Promise<void> {
    const running = this.inFlight.get(key);
    if (running) return running;

    this.set(key, { ...this.get(key), isValidating: true });
    const controller = new AbortController();
    const promise = fetcher(controller.signal)
      .then(
        (envelope) => {
          this.set(key, { envelope, error: undefined, isValidating: false, fetchedAt: Date.now() });
        },
        (error: unknown) => {
          // Keep the last good data next to the error: stale numbers with a notice beat a blank panel.
          this.set(key, {
            ...this.get(key),
            error: toApiError(error),
            isValidating: false,
            fetchedAt: Date.now(),
          });
        },
      )
      .finally(() => {
        this.inFlight.delete(key);
      });
    this.inFlight.set(key, promise);
    return promise;
  }

  clear(): void {
    this.entries.clear();
    this.inFlight.clear();
    for (const set of this.listeners.values()) for (const listener of set) listener();
  }
}
