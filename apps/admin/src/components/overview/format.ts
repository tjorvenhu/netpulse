import type { Formatters, ValueParts } from '@netpulse/i18n';

/** Seconds for `Value`: below a minute as "2.4 s", longer spans as "3m 12s". */
export function formatSeconds(fmt: Formatters) {
  return (value: number): ValueParts => {
    if (Math.abs(value) >= 60) return { value: fmt.duration(value), unit: '' };
    return { value: Number.isInteger(value) ? fmt.integer(value) : fmt.decimal(value, 1), unit: 's' };
  };
}
