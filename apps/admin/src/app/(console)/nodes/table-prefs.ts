'use client';

import { useCallback, useSyncExternalStore } from 'react';

/**
 * Visible columns and density of the node table, kept in localStorage. The page controls both
 * (a saved view sets them), so the DataTable cannot store them itself: its `storageKey` keeps
 * only the column widths here. Like the DataTable, only what differs from the column defaults
 * is stored, and the server and the first client render see the defaults.
 */

export interface TablePrefs {
  visibility?: Record<string, boolean>;
  dense?: boolean;
}

const KEY = 'np.nodes.prefs';
const EMPTY: TablePrefs = Object.freeze({});

let cached: TablePrefs | null = null;
const listeners = new Set<() => void>();

function parse(raw: string | null): TablePrefs {
  if (!raw) return EMPTY;
  try {
    const data: unknown = JSON.parse(raw);
    if (typeof data !== 'object' || data === null || Array.isArray(data)) return EMPTY;
    const record = data as Record<string, unknown>;
    const out: TablePrefs = {};
    if (typeof record.visibility === 'object' && record.visibility !== null) {
      const visibility: Record<string, boolean> = {};
      for (const [id, value] of Object.entries(record.visibility)) {
        if (typeof value === 'boolean') visibility[id] = value;
      }
      out.visibility = visibility;
    }
    if (typeof record.dense === 'boolean') out.dense = record.dense;
    return out;
  } catch {
    return EMPTY;
  }
}

function read(): TablePrefs {
  if (cached) return cached;
  try {
    cached = parse(window.localStorage.getItem(KEY));
  } catch {
    // Blocked storage: the choice lives in memory for this visit.
    cached = EMPTY;
  }
  return cached;
}

function write(value: TablePrefs): void {
  cached = value;
  try {
    window.localStorage.setItem(KEY, JSON.stringify(value));
  } catch {
    // Same as in read().
  }
  for (const listener of listeners) listener();
}

function onStorage(event: StorageEvent): void {
  if (event.key !== null && event.key !== KEY) return;
  cached = null;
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

const serverSnapshot = (): TablePrefs => EMPTY;

export function useTablePrefs(): [TablePrefs, (update: (previous: TablePrefs) => TablePrefs) => void] {
  const prefs = useSyncExternalStore(subscribe, read, serverSnapshot);
  const update = useCallback((change: (previous: TablePrefs) => TablePrefs) => write(change(read())), []);
  return [prefs, update];
}
