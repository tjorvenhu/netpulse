import { describe, expect, it } from 'vitest';

import { createFormatters } from './format';
import { matchAcceptLanguage, resolveLocale } from './locale';
import { formatMessage } from './message';
import { sharedMessages } from './messages';
import { createTranslator } from './translator';

describe('formatMessage', () => {
  it('interpolates named parameters', () => {
    expect(formatMessage('Hello {name}', { name: 'Ada' }, 'en')).toBe('Hello Ada');
  });

  it('leaves a missing parameter visible', () => {
    expect(formatMessage('Hello {name}', {}, 'en')).toBe('Hello {name}');
  });

  it('selects English plural categories', () => {
    const template = '{count, plural, =0 {No nodes} one {# node} other {# nodes}}';
    expect(formatMessage(template, { count: 0 }, 'en')).toBe('No nodes');
    expect(formatMessage(template, { count: 1 }, 'en')).toBe('1 node');
    expect(formatMessage(template, { count: 2 }, 'en')).toBe('2 nodes');
  });

  it('formats the plural number for the locale', () => {
    const template = '{count, plural, one {# Node} other {# Nodes}}';
    expect(formatMessage(template, { count: 12345 }, 'de')).toBe('12.345 Nodes');
    expect(formatMessage(template, { count: 12345 }, 'en')).toBe('12,345 Nodes');
  });

  it('supports text around and parameters inside plural branches', () => {
    const template = 'From {count, plural, one {# node in {place}} other {# nodes in {place}}}.';
    expect(formatMessage(template, { count: 3, place: 'Berlin' }, 'en')).toBe(
      'From 3 nodes in Berlin.',
    );
  });

  it('supports select and number', () => {
    expect(
      formatMessage('{kind, select, anchor {Anchor} other {Probe}}', { kind: 'anchor' }, 'en'),
    ).toBe('Anchor');
    expect(
      formatMessage('{kind, select, anchor {Anchor} other {Probe}}', { kind: 'x' }, 'en'),
    ).toBe('Probe');
    expect(formatMessage('{n, number} rows', { n: 1234.5 }, 'de')).toBe('1.234,5 rows');
  });
});

describe('createTranslator', () => {
  it('resolves dotted keys in both locales', () => {
    const en = createTranslator('en', sharedMessages.en);
    const de = createTranslator('de', sharedMessages.de);
    expect(en('state.observed.insufficient_data')).toBe('insufficient data');
    expect(de('state.observed.insufficient_data')).toBe('zu wenig Daten');
    expect(de('state.observed.operational')).toBe('in Betrieb');
    expect(de('state.observed.degraded')).toBe('eingeschränkt');
    expect(de('state.observed.outage')).toBe('Ausfall');
    expect(de('state.observed.unknown')).toBe('unbekannt');
  });

  it('returns the fallback for unknown dynamic keys', () => {
    const t = createTranslator('en', sharedMessages.en);
    expect(t.dynamic('state.observed.nope', undefined, 'fallback')).toBe('fallback');
    expect(t.dynamic('state.observed.nope')).toBe('state.observed.nope');
    expect(t.has('state.observed.outage')).toBe(true);
  });

  it('keeps both locales structurally identical', () => {
    const keys = (tree: unknown, prefix = ''): string[] =>
      typeof tree === 'string'
        ? [prefix]
        : Object.entries(tree as Record<string, unknown>).flatMap(([key, value]) =>
            keys(value, prefix ? `${prefix}.${key}` : key),
          );
    expect(keys(sharedMessages.de).sort()).toEqual(keys(sharedMessages.en).sort());
  });
});

describe('locale resolution', () => {
  it('prefers the cookie, then Accept-Language, then the configured default', () => {
    expect(resolveLocale({ cookie: 'de', acceptLanguage: 'en', fallback: 'en' })).toBe('de');
    expect(resolveLocale({ cookie: 'xx', acceptLanguage: 'de-AT,de;q=0.9,en;q=0.5' })).toBe('de');
    expect(resolveLocale({ acceptLanguage: 'fr-FR,fr;q=0.9', fallback: 'de' })).toBe('de');
    expect(resolveLocale({})).toBe('en');
  });

  it('honours q values', () => {
    expect(matchAcceptLanguage('de;q=0.3, en;q=0.8')).toBe('en');
    expect(matchAcceptLanguage('fr, es')).toBeNull();
  });
});

describe('formatters', () => {
  const en = createFormatters('en');
  const de = createFormatters('de');

  it('formats numbers for the locale', () => {
    expect(en.integer(1234567)).toBe('1,234,567');
    expect(de.integer(1234567)).toBe('1.234.567');
    expect(en.compact(12400)).toBe('12.4K');
  });

  it('keeps value and unit apart', () => {
    expect(en.ms(23.456)).toEqual({ value: '23.5', unit: 'ms' });
    expect(en.ms(250)).toEqual({ value: '250', unit: 'ms' });
    expect(en.bytes(1_500_000)).toEqual({ value: '1.50', unit: 'MB' });
    expect(en.percent(0.9995)).toEqual({ value: '99.95', unit: '%' });
    expect(de.percent(0.5)).toEqual({ value: '50,0', unit: '%' });
  });

  it('formats every series unit of the API', () => {
    expect(en.unit(42.5, 'megabytes')).toEqual({ value: '42.5', unit: 'MB' });
    expect(en.unit(1500, 'megabytes')).toEqual({ value: '1.50', unit: 'GB' });
    expect(en.unit(4200, 'per_minute')).toEqual({ value: '4,200', unit: '/min' });
    expect(en.unit(12.5, 'per_sec')).toEqual({ value: '12.5', unit: '/s' });
  });

  it('formats signed changes', () => {
    expect(en.change(0.023)).toBe('+2.3 %');
    expect(en.change(-0.1)).toBe('-10.0 %');
  });

  it('formats durations with the two largest units', () => {
    expect(en.duration(90061)).toBe('1d 1h');
    expect(en.duration(125)).toBe('2m 5s');
    expect(en.duration(3600)).toBe('1h');
  });

  it('formats technical timestamps in UTC by default', () => {
    expect(en.stamp('2026-12-03T14:05:09Z')).toBe('2026-12-03 14:05 UTC');
    expect(en.stamp('2026-12-03T14:05:09Z', { seconds: true })).toBe('2026-12-03 14:05:09 UTC');
    expect(en.clock('2026-12-03T14:05:09Z')).toBe('14:05:09');
  });

  it('formats relative time', () => {
    const now = new Date('2026-12-03T12:00:00Z');
    expect(en.relative('2026-12-03T11:57:00Z', now)).toBe('3 minutes ago');
    expect(de.relative('2026-12-03T10:00:00Z', now)).toBe('vor 2 Stunden');
  });

  it('names countries without flags', () => {
    expect(en.countryName('DE')).toBe('Germany');
    expect(de.countryName('DE')).toBe('Deutschland');
  });
});
