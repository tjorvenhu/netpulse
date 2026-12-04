'use client';

import { useEffect, useRef } from 'react';

import type { ApiClient, Envelope } from '@netpulse/api-client';
import { useQuery, type QueryResult } from '@netpulse/api-client/react';

/**
 * useQuery for the signed-in area. Own data changes through the actions on these pages, so a
 * page loads it again every time it opens instead of showing what an earlier page cached.
 * The data is fetched in the browser: in demo mode the browser holds the state that the
 * actions changed.
 */
export function useFreshQuery<T>(
  key: string | null,
  fetcher: (client: ApiClient, signal: AbortSignal) => Promise<Envelope<T>>,
): QueryResult<T> {
  const query = useQuery(key, fetcher, { revalidateOnFocus: true });
  const { reload } = query;
  const loadedFor = useRef<string | null>(null);
  useEffect(() => {
    if (key === null || loadedFor.current === key) return;
    loadedFor.current = key;
    void reload();
  }, [key, reload]);
  return query;
}
