import type { Locale } from './locale';

/** A value and its unit, kept apart so the interface can set the unit smaller and dimmer. */
export interface ValueParts {
  value: string;
  unit: string;
}

export type SeriesUnit = 'ms' | 'percent' | 'count' | 'per_sec' | 'per_minute' | 'bytes' | 'megabytes' | 'ratio';

export interface DateTimeOptions {
  /** IANA time zone. Default "UTC". Pass "local" for the zone of the runtime. */
  timeZone?: string;
  seconds?: boolean;
}

export interface Formatters {
  locale: Locale;
  number: (value: number, options?: Intl.NumberFormatOptions) => string;
  integer: (value: number) => string;
  decimal: (value: number, digits?: number) => string;
  /** 12,400 becomes "12.4K". */
  compact: (value: number) => string;
  /** Ratio 0..1 as percent. */
  percent: (ratio: number, digits?: number) => ValueParts;
  /** Ratio as signed change: 0.023 becomes "+2.3 %". */
  change: (ratio: number, digits?: number) => string;
  /** Signed percentage points: 0.4 becomes "+0.4 pp". */
  points: (value: number, digits?: number) => string;
  ms: (value: number) => ValueParts;
  bytes: (value: number) => ValueParts;
  perSecond: (value: number) => ValueParts;
  /** Formats a value of a time series unit from the API. */
  unit: (value: number, unit: SeriesUnit) => ValueParts;
  /** Seconds as the two largest units: "3d 4h", "12m 5s". */
  duration: (seconds: number) => string;
  /** Fixed technical timestamp: "2026-12-03 14:05 UTC". Independent of the locale. */
  stamp: (input: string | number | Date, options?: DateTimeOptions) => string;
  /** Time of day only: "14:05:09". */
  clock: (input: string | number | Date, options?: DateTimeOptions) => string;
  /** Date in the style of the locale: "3 Dec 2026". */
  date: (input: string | number | Date, options?: DateTimeOptions) => string;
  /** Date and time in the style of the locale, with the zone name. */
  dateTime: (input: string | number | Date, options?: DateTimeOptions) => string;
  /** "3 minutes ago", "in 2 hours". */
  relative: (input: string | number | Date, now?: number | Date) => string;
  /** Country name for an ISO 3166-1 alpha-2 code. Falls back to the code. */
  countryName: (code: string) => string;
  list: (items: string[]) => string;
}

function toDate(input: string | number | Date): Date {
  return input instanceof Date ? input : new Date(input);
}

function resolveZone(options: DateTimeOptions | undefined): string | undefined {
  const zone = options?.timeZone ?? 'UTC';
  return zone === 'local' ? undefined : zone;
}

function trimDigits(value: number): number {
  const abs = Math.abs(value);
  if (abs >= 100) return 0;
  if (abs >= 10) return 1;
  return 2;
}

const BYTE_UNITS = ['B', 'kB', 'MB', 'GB', 'TB', 'PB'] as const;

const formatterCache = new Map<Locale, Formatters>();

export function createFormatters(locale: Locale): Formatters {
  const cached = formatterCache.get(locale);
  if (cached) return cached;

  const numberFormats = new Map<string, Intl.NumberFormat>();
  const nf = (options: Intl.NumberFormatOptions = {}): Intl.NumberFormat => {
    const key = JSON.stringify(options);
    let fmt = numberFormats.get(key);
    if (!fmt) {
      fmt = new Intl.NumberFormat(locale, options);
      numberFormats.set(key, fmt);
    }
    return fmt;
  };
  const dateFormats = new Map<string, Intl.DateTimeFormat>();
  const df = (options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat => {
    const key = JSON.stringify(options);
    let fmt = dateFormats.get(key);
    if (!fmt) {
      fmt = new Intl.DateTimeFormat(locale, options);
      dateFormats.set(key, fmt);
    }
    return fmt;
  };
  const relativeFormat = new Intl.RelativeTimeFormat(locale, { numeric: 'auto', style: 'long' });
  const listFormat = new Intl.ListFormat(locale, { style: 'long', type: 'conjunction' });
  let regionNames: Intl.DisplayNames | null = null;

  const fixed = (value: number, digits: number) =>
    nf({ minimumFractionDigits: digits, maximumFractionDigits: digits }).format(value);

  /** Parts of a timestamp in a zone, always with Latin digits and 24 h clock. */
  const isoParts = (input: string | number | Date, options?: DateTimeOptions) => {
    const zone = resolveZone(options);
    const parts = new Intl.DateTimeFormat('en-GB', {
      timeZone: zone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
      timeZoneName: 'short',
    }).formatToParts(toDate(input));
    const get = (type: Intl.DateTimeFormatPartTypes) =>
      parts.find((part) => part.type === type)?.value ?? '';
    return {
      date: `${get('year')}-${get('month')}-${get('day')}`,
      time: `${get('hour')}:${get('minute')}`,
      seconds: get('second'),
      zone: zone === 'UTC' ? 'UTC' : get('timeZoneName'),
    };
  };

  const formatters: Formatters = {
    locale,
    number: (value, options) => nf(options).format(value),
    integer: (value) => nf({ maximumFractionDigits: 0 }).format(value),
    decimal: (value, digits = 1) => fixed(value, digits),
    compact: (value) =>
      nf({ notation: 'compact', maximumFractionDigits: Math.abs(value) < 1000 ? 0 : 1 }).format(value),
    percent: (ratio, digits) => {
      const pct = ratio * 100;
      // Availability lives close to 100: keep two digits there so 99.95 does not become 100.
      const d = digits ?? (pct >= 99 && pct < 100 ? 2 : 1);
      return { value: fixed(pct, d), unit: '%' };
    },
    change: (ratio, digits = 1) =>
      `${nf({
        minimumFractionDigits: digits,
        maximumFractionDigits: digits,
        signDisplay: 'exceptZero',
      }).format(ratio * 100)} %`,
    points: (value, digits = 1) =>
      `${nf({
        minimumFractionDigits: digits,
        maximumFractionDigits: digits,
        signDisplay: 'exceptZero',
      }).format(value)} pp`,
    ms: (value) => {
      if (Math.abs(value) >= 10_000) return { value: fixed(value / 1000, 1), unit: 's' };
      return { value: fixed(value, Math.abs(value) < 100 ? 1 : 0), unit: 'ms' };
    },
    bytes: (value) => {
      let scaled = Math.abs(value);
      let index = 0;
      while (scaled >= 1000 && index < BYTE_UNITS.length - 1) {
        scaled /= 1000;
        index += 1;
      }
      const signed = value < 0 ? -scaled : scaled;
      return {
        value: fixed(signed, index === 0 ? 0 : trimDigits(scaled)),
        unit: BYTE_UNITS[index] ?? 'B',
      };
    },
    perSecond: (value) => ({
      value:
        Math.abs(value) >= 10_000
          ? formatters.compact(value)
          : fixed(value, Math.abs(value) < 100 ? 1 : 0),
      unit: '/s',
    }),
    unit: (value, unit) => {
      switch (unit) {
        case 'ms':
          return formatters.ms(value);
        case 'percent':
          return { value: fixed(value, Math.abs(value) >= 99 && Math.abs(value) < 100 ? 2 : 1), unit: '%' };
        case 'ratio':
          return formatters.percent(value);
        case 'bytes':
          return formatters.bytes(value);
        case 'megabytes':
          return formatters.bytes(value * 1e6);
        case 'per_sec':
          return formatters.perSecond(value);
        case 'per_minute':
          return { ...formatters.perSecond(value), unit: '/min' };
        case 'count':
          return { value: Math.abs(value) >= 100_000 ? formatters.compact(value) : formatters.integer(value), unit: '' };
      }
    },
    duration: (seconds) => {
      const total = Math.max(0, Math.round(seconds));
      const units: [Intl.NumberFormatOptions['unit'], number][] = [
        ['day', Math.floor(total / 86_400)],
        ['hour', Math.floor((total % 86_400) / 3600)],
        ['minute', Math.floor((total % 3600) / 60)],
        ['second', total % 60],
      ];
      const first = units.findIndex(([, amount]) => amount > 0);
      if (first === -1) return nf({ style: 'unit', unit: 'second', unitDisplay: 'narrow' }).format(0);
      return units
        .slice(first, first + 2)
        .filter(([, amount], index) => index === 0 || amount > 0)
        .map(([unit, amount]) => nf({ style: 'unit', unit, unitDisplay: 'narrow' }).format(amount))
        .join(' ');
    },
    stamp: (input, options) => {
      const p = isoParts(input, options);
      return `${p.date} ${p.time}${options?.seconds ? `:${p.seconds}` : ''} ${p.zone}`;
    },
    clock: (input, options) => {
      const p = isoParts(input, options);
      return options?.seconds === false ? p.time : `${p.time}:${p.seconds}`;
    },
    date: (input, options) =>
      df({ timeZone: resolveZone(options), year: 'numeric', month: 'short', day: 'numeric' }).format(
        toDate(input),
      ),
    dateTime: (input, options) =>
      df({
        timeZone: resolveZone(options),
        year: 'numeric',
        month: 'short',
        day: 'numeric',
        hour: '2-digit',
        minute: '2-digit',
        ...(options?.seconds ? { second: '2-digit' as const } : {}),
        hourCycle: 'h23',
        timeZoneName: 'short',
      }).format(toDate(input)),
    relative: (input, now = Date.now()) => {
      const diffSec = Math.round((toDate(input).getTime() - toDate(now).getTime()) / 1000);
      const abs = Math.abs(diffSec);
      if (abs < 60) return relativeFormat.format(diffSec, 'second');
      if (abs < 3600) return relativeFormat.format(Math.trunc(diffSec / 60), 'minute');
      if (abs < 86_400) return relativeFormat.format(Math.trunc(diffSec / 3600), 'hour');
      if (abs < 86_400 * 30) return relativeFormat.format(Math.trunc(diffSec / 86_400), 'day');
      if (abs < 86_400 * 365) return relativeFormat.format(Math.trunc(diffSec / (86_400 * 30)), 'month');
      return relativeFormat.format(Math.trunc(diffSec / (86_400 * 365)), 'year');
    },
    countryName: (code) => {
      try {
        regionNames ??= new Intl.DisplayNames(locale, { type: 'region' });
        return regionNames.of(code.toUpperCase()) ?? code;
      } catch {
        return code;
      }
    },
    list: (items) => listFormat.format(items),
  };

  formatterCache.set(locale, formatters);
  return formatters;
}
