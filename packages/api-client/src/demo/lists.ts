/**
 * One list helper for every list endpoint: filters, q, sort with nulls last, an opaque cursor
 * and a limit (default 50, at most 200), as docs/api/contract.md describes it.
 */

import type { Page } from '../types';
import { invalid, type QueryReader, type Reply } from './http';

export type SortValue = string | number | boolean | null | undefined;

export interface ListSpec<T> {
  /** Query parameter to predicate. The predicate gets the selected values of the parameter. */
  filters?: Record<string, (item: T, values: string[]) => boolean>;
  /** Values that ?q= searches in. */
  search?: (item: T) => SortValue[];
  /** Sort keys that are not a plain property of the item. */
  sort?: Record<string, (item: T) => SortValue>;
  /**
   * The sort fields the server accepts for this list (its whitelist in the OpenAPI document).
   * With it, any other field is refused like the server refuses it, and rows with the same key
   * keep the order of `tieBreak`, as the server breaks ties on the row ID.
   */
  sortable?: readonly string[];
  /** Tie-breaker of `sortable` lists: compares two rows ascending. Default: the `id` property. */
  tieBreak?: (a: T, b: T) => number;
  /** "field" or "-field". Without it the list keeps its order. */
  defaultSort?: string;
}

const DEFAULT_LIMIT = 50;
const MAX_LIMIT = 200;

function encodeCursor(offset: number): string {
  return btoa(`o:${offset}`).replace(/=+$/, '');
}

function decodeCursor(cursor: string): number {
  let text = '';
  try {
    text = atob(cursor);
  } catch {
    throw invalid('cursor', 'The cursor is not valid.');
  }
  const match = /^o:(\d+)$/.exec(text);
  if (!match) throw invalid('cursor', 'The cursor is not valid.');
  return Number(match[1]);
}

function isMissing(value: SortValue): value is null | undefined | '' {
  return value === null || value === undefined || value === '';
}

function compare(a: SortValue, b: SortValue): number {
  if (typeof a === 'number' && typeof b === 'number') return a - b;
  if (typeof a === 'boolean' && typeof b === 'boolean') return Number(a) - Number(b);
  const left = String(a);
  const right = String(b);
  return left < right ? -1 : left > right ? 1 : 0;
}

function plainProperty<T>(field: string): (item: T) => SortValue {
  return (item) => {
    const value = (item as Record<string, unknown>)[field];
    if (typeof value === 'string' || typeof value === 'number' || typeof value === 'boolean') return value;
    return null;
  };
}

function byId<T>(a: T, b: T): number {
  return compare(plainProperty<T>('id')(a), plainProperty<T>('id')(b));
}

/** Applies the filters, q and sort of the query. Returns a new array, or the input if nothing applies. */
export function filterAndSort<T>(items: readonly T[], query: QueryReader, spec: ListSpec<T> = {}): readonly T[] {
  let out: readonly T[] = items;

  for (const [name, predicate] of Object.entries(spec.filters ?? {})) {
    const values = query.list(name);
    if (values) out = out.filter((item) => predicate(item, values));
  }

  const q = query.text('q');
  if (q && spec.search) {
    const terms = q.toLowerCase().split(/\s+/);
    const search = spec.search;
    out = out.filter((item) => {
      const haystack = search(item)
        .filter((value) => !isMissing(value))
        .join(' ')
        .toLowerCase();
      return terms.every((term) => haystack.includes(term));
    });
  }

  const sort = query.text('sort') ?? spec.defaultSort ?? null;
  if (sort) {
    const descending = sort.startsWith('-');
    const field = descending ? sort.slice(1) : sort;
    const first = items[0];
    const known = spec.sort?.[field];
    if (spec.sortable && !spec.sortable.includes(field)) {
      throw invalid('sort', `The list cannot be sorted by "${field}".`);
    }
    if (!known && !spec.sortable && first !== undefined && !(field in (first as object))) {
      throw invalid('sort', `The list cannot be sorted by "${field}".`);
    }
    const accessor = known ?? plainProperty<T>(field);
    const direction = descending ? -1 : 1;
    const tieBreak = spec.sortable ? (spec.tieBreak ?? byId) : null;
    out = out
      .map((item) => ({ item, key: accessor(item) }))
      .sort((a, b) => {
        const missingA = isMissing(a.key);
        const missingB = isMissing(b.key);
        if (missingA || missingB) {
          if (missingA !== missingB) return missingA ? 1 : -1;
          return tieBreak ? tieBreak(a.item, b.item) * direction : 0;
        }
        const order = compare(a.key, b.key) * direction;
        if (order !== 0 || !tieBreak) return order;
        return tieBreak(a.item, b.item) * direction;
      })
      .map((entry) => entry.item);
  }
  return out;
}

export function paginate<T>(items: readonly T[], query: QueryReader): { data: T[]; page: Page } {
  const wanted = query.number('limit');
  const limit = wanted === null ? DEFAULT_LIMIT : Math.min(MAX_LIMIT, Math.max(1, Math.floor(wanted)));
  const cursor = query.text('cursor');
  const offset = cursor ? decodeCursor(cursor) : 0;
  const data = items.slice(offset, offset + limit);
  const next = offset + limit;
  return {
    data,
    page: { next_cursor: next < items.length ? encodeCursor(next) : null, total: items.length, limit },
  };
}

export function listReply<T>(items: readonly T[], query: QueryReader, spec: ListSpec<T> = {}): Reply<T[]> {
  return paginate(filterAndSort(items, query, spec), query);
}

/** True when the item value is one of the selected values (case insensitive). */
export function oneOf(value: string | number | null | undefined, values: string[]): boolean {
  if (value === null || value === undefined) return false;
  const text = String(value).toLowerCase();
  return values.some((entry) => entry.toLowerCase() === text);
}

function csvCell(value: unknown): string {
  if (value === null || value === undefined) return '';
  const text = Array.isArray(value) ? value.join(' ') : String(value);
  return /[",\r\n]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text;
}

export function toCsv<T>(rows: readonly T[], columns: [header: string, value: (row: T) => unknown][]): string {
  const lines = [columns.map(([header]) => header).join(',')];
  for (const row of rows) lines.push(columns.map(([, value]) => csvCell(value(row))).join(','));
  return `${lines.join('\r\n')}\r\n`;
}
