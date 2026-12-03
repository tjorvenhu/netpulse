/**
 * Reads a design token at run time. For canvas drawing (uPlot, the globe), where CSS variables
 * cannot be used directly. Colors never appear as literals in code.
 *
 *   const grid = readToken('--np-chart-grid');
 */
export function readToken(name: `--np-${string}`, element?: Element | null): string {
  if (typeof window === 'undefined') return '';
  const target = element ?? document.documentElement;
  return getComputedStyle(target).getPropertyValue(name).trim();
}

/** Reads several tokens at once. */
export function readTokens<K extends string>(
  names: Record<K, `--np-${string}`>,
  element?: Element | null,
): Record<K, string> {
  const out = {} as Record<K, string>;
  if (typeof window === 'undefined') {
    for (const key of Object.keys(names) as K[]) out[key] = '';
    return out;
  }
  const style = getComputedStyle(element ?? document.documentElement);
  for (const key of Object.keys(names) as K[]) {
    out[key] = style.getPropertyValue(names[key]).trim();
  }
  return out;
}

/** The categorical chart series colors, in their fixed order. */
export const CHART_SERIES_TOKENS = [
  '--np-chart-1',
  '--np-chart-2',
  '--np-chart-3',
  '--np-chart-4',
  '--np-chart-5',
  '--np-chart-6',
  '--np-chart-7',
  '--np-chart-8',
] as const;

/** The sequential ramp, dark to bright. */
export const SEQUENTIAL_TOKENS = [
  '--np-seq-1',
  '--np-seq-2',
  '--np-seq-3',
  '--np-seq-4',
  '--np-seq-5',
  '--np-seq-6',
] as const;
