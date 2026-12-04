'use client';

import { useCallback, useState, useSyncExternalStore } from 'react';

/** What a table remembers between visits. Every part is optional: absent means "the default". */
export interface StoredTableState {
  visibility?: Record<string, boolean>;
  sizing?: Record<string, number>;
  dense?: boolean;
}

const PREFIX = 'np.table.';
const EMPTY: StoredTableState = Object.freeze({});

const cache = new Map<string, StoredTableState>();
const listeners = new Set<() => void>();

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function parse(raw: string | null): StoredTableState {
  if (!raw) return EMPTY;
  try {
    const data: unknown = JSON.parse(raw);
    if (!isRecord(data)) return EMPTY;
    const out: StoredTableState = {};
    if (isRecord(data.visibility)) {
      const visibility: Record<string, boolean> = {};
      for (const [id, value] of Object.entries(data.visibility)) {
        if (typeof value === 'boolean') visibility[id] = value;
      }
      out.visibility = visibility;
    }
    if (isRecord(data.sizing)) {
      const sizing: Record<string, number> = {};
      for (const [id, value] of Object.entries(data.sizing)) {
        if (typeof value === 'number' && Number.isFinite(value) && value > 0) sizing[id] = value;
      }
      out.sizing = sizing;
    }
    if (typeof data.dense === 'boolean') out.dense = data.dense;
    return out;
  } catch {
    return EMPTY;
  }
}

function read(key: string): StoredTableState {
  const cached = cache.get(key);
  if (cached) return cached;
  let value = EMPTY;
  try {
    value = parse(window.localStorage.getItem(PREFIX + key));
  } catch {
    // Storage can be blocked (private mode, policy). The table then forgets between visits.
  }
  cache.set(key, value);
  return value;
}

function write(key: string, value: StoredTableState): void {
  cache.set(key, value);
  try {
    window.localStorage.setItem(PREFIX + key, JSON.stringify(value));
  } catch {
    // Same as in read(): the state lives on in memory for this visit.
  }
  for (const listener of listeners) listener();
}

function onStorage(event: StorageEvent): void {
  // Another tab changed a table (or cleared the storage): read again on the next render.
  if (event.key === null) cache.clear();
  else if (event.key.startsWith(PREFIX)) cache.delete(event.key.slice(PREFIX.length));
  else return;
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  if (listeners.size === 0) window.addEventListener('storage', onStorage);
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) window.removeEventListener('storage', onStorage);
  };
}

const getServerSnapshot = (): StoredTableState => EMPTY;

export type StoredTableStateUpdate = (previous: StoredTableState) => StoredTableState;

/**
 * Visibility, widths and density of a table. With a `storageKey` they live in localStorage,
 * without one in component state. The server and the first client render see the defaults, the
 * stored state arrives right after hydration, so the markup of both always matches.
 */
export function useStoredTableState(
  storageKey: string | undefined,
): [StoredTableState, (update: StoredTableStateUpdate) => void] {
  const [memory, setMemory] = useState<StoredTableState>(EMPTY);
  const stored = useSyncExternalStore(
    subscribe,
    () => (storageKey === undefined ? EMPTY : read(storageKey)),
    getServerSnapshot,
  );

  const update = useCallback(
    (change: StoredTableStateUpdate) => {
      if (storageKey === undefined) setMemory(change);
      else write(storageKey, change(read(storageKey)));
    },
    [storageKey],
  );

  return [storageKey === undefined ? memory : stored, update];
}
