'use client';

import { useState } from 'react';

/**
 * Runs `onChange` during render when `value` changes (compared with Object.is), for example to
 * reset the fields of a dialog when it opens for another record. This is the pattern React
 * recommends instead of an effect that sets state.
 */
export function useOnChange<T>(value: T, onChange: (value: T) => void): void {
  const [previous, setPrevious] = useState<T>(value);
  if (!Object.is(previous, value)) {
    setPrevious(value);
    onChange(value);
  }
}
