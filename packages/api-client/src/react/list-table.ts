'use client';

import { useCallback, useMemo, useState } from 'react';

import type { ApiClient } from '../client';
import { buildQuery, type Query } from '../transport';
import type { Envelope, Problem } from '../types';
import { useInfiniteList, type InfiniteListResult } from './hooks';

/** Same shape as DataTableSort of @netpulse/ui. */
export interface ListTableSort {
  id: string;
  desc: boolean;
}

export interface ListTableOptions<T, F> {
  /** First page from the server component. Used for the first filter and sort only. */
  initial?: Envelope<T[]> | undefined;
  /** Filter and search parameters of the request. A change starts the list over. */
  params?: F | undefined;
  /** Sort the server component used for `initial`. */
  defaultSort?: ListTableSort | null;
  /** Rows per request. Default 50, the API allows up to 200. */
  pageSize?: number;
  enabled?: boolean;
}

export interface ListTableRequest {
  cursor: string | null;
  limit: number;
  /** "field" or "-field", undefined without a sort. */
  sort: string | undefined;
}

/** Props for a DataTable of @netpulse/ui: spread them, then add columns and labels. */
export interface ListTableProps<T> {
  rows: T[];
  loading: boolean;
  loadingMore: boolean;
  error: Problem | null;
  onRetry: () => void;
  hasMore: boolean;
  onLoadMore: () => void;
  totalRows: number | null;
  demo: boolean | undefined;
  sort: ListTableSort | null;
  onSortChange: (sort: ListTableSort | null) => void;
  manualSorting: true;
}

export interface ListTableResult<T> {
  table: ListTableProps<T>;
  list: InfiniteListResult<T>;
  sort: ListTableSort | null;
}

/** "field" or "-field" as the list endpoints expect it. */
export function toSortParam(sort: ListTableSort | null | undefined): string | undefined {
  return sort ? `${sort.desc ? '-' : ''}${sort.id}` : undefined;
}

/**
 * A cursor-paged list of the API as the state of a DataTable: infinite loading, server-side
 * sorting, loading and error states, the demo mark.
 *
 *   const { table } = useListTable('public/networks', (api, request, signal) =>
 *     api.public.networks.list({ ...request, q }, { signal }), { initial, params: { q } });
 *   return <DataTable {...table} columns={columns} getRowId={(row) => String(row.asn)} />;
 */
export function useListTable<T, F extends object = Record<string, never>>(
  key: string,
  fetchPage: (client: ApiClient, request: ListTableRequest, signal: AbortSignal) => Promise<Envelope<T[]>>,
  options: ListTableOptions<T, F> = {},
): ListTableResult<T> {
  const { initial, params, defaultSort = null, pageSize = 50, enabled = true } = options;
  const [sort, setSort] = useState<ListTableSort | null>(defaultSort);
  const sortParam = toSortParam(sort);
  const listKey = `${key}${buildQuery({ ...(params as Query | undefined), sort: sortParam })}`;

  const list = useInfiniteList<T>(
    listKey,
    (client, cursor, signal) => fetchPage(client, { cursor, limit: pageSize, sort: sortParam }, signal),
    { initial, enabled },
  );

  const onSortChange = useCallback((next: ListTableSort | null) => setSort(next), []);
  const { rows, isLoading, isLoadingMore, error, reload, hasMore, loadMore, total, meta } = list;

  const table = useMemo<ListTableProps<T>>(
    () => ({
      rows,
      loading: isLoading && rows.length === 0,
      loadingMore: isLoadingMore,
      error: rows.length === 0 && error ? error.problem : null,
      onRetry: reload,
      hasMore,
      onLoadMore: loadMore,
      totalRows: total,
      demo: meta?.demo,
      sort,
      onSortChange,
      manualSorting: true,
    }),
    [rows, isLoading, isLoadingMore, error, reload, hasMore, loadMore, total, meta, sort, onSortChange],
  );

  return { table, list, sort };
}
