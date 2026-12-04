'use client';

import { useCallback, useLayoutEffect, useRef } from 'react';

/**
 * A callback with a fixed identity that always runs the latest version of `fn`. For handlers
 * passed to memoized rows. Only for events: the returned function must not run during render.
 */
export function useStableCallback<A extends unknown[], R>(fn: (...args: A) => R): (...args: A) => R {
  const latest = useRef(fn);
  useLayoutEffect(() => {
    latest.current = fn;
  });
  return useCallback((...args: A) => latest.current(...args), []);
}
