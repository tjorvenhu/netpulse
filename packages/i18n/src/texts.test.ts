import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import { describe, expect, it } from 'vitest';

import { sharedMessages } from './messages';
import { renderText, tryRenderText, type TextValue } from './texts';
import { createTranslator } from './translator';

// The backend writes every generated sentence of its text tests with its key and params to these
// files. Rendering them from the English dictionary must give the English sentence again.
function golden(path: string): { en: string; text: TextValue }[] {
  return JSON.parse(readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8')) as {
    en: string;
    text: TextValue;
  }[];
}

const samples = [
  ...golden('../../../backend/internal/incidents/testdata/texts.golden.json'),
  ...golden('../../../backend/internal/routing/testdata/texts.golden.json'),
];

const en = createTranslator('en', sharedMessages.en);
const de = createTranslator('de', sharedMessages.de);

/**
 * Differences the server and the client may have in English: digit grouping ("1,500" against
 * "1500"), a trailing ".0" the server writes for small values ("8.0 ms"), and the case of the
 * first letter (a label such as "target 0b0b0b0b" opens a title).
 */
function normalize(s: string): string {
  const grouped = s.replace(/(\d),(?=\d{3}\b)/g, '$1').replace(/(\d)\.0(?!\d)/g, '$1');
  return grouped.charAt(0).toLowerCase() + grouped.slice(1);
}

function keysOf(text: TextValue, out = new Set<string>()): Set<string> {
  out.add(text.key);
  for (const value of Object.values(text.params ?? {})) {
    if (Array.isArray(value)) value.forEach((v) => keysOf(v, out));
    else if (typeof value === 'object' && value !== null) keysOf(value, out);
  }
  return out;
}

function leaves(value: unknown, path = ''): [string, string][] {
  if (typeof value === 'string') return [[path, value]];
  if (value && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, child]) =>
      leaves(child, path ? `${path}.${key}` : key),
    );
  }
  return [];
}

describe('generated sentences of the server', () => {
  it('has samples from both golden files', () => {
    expect(samples.length).toBeGreaterThan(200);
    expect(samples.some((s) => s.text.key.startsWith('routing.'))).toBe(true);
  });

  it('render in English as the server writes them', () => {
    const wrong = samples
      .map((s) => ({ want: s.en, got: tryRenderText(en, s.text) }))
      .filter(({ want, got }) => got === null || normalize(got) !== normalize(want));
    expect(wrong).toEqual([]);
  });

  it('render completely in German', () => {
    const missing = samples
      .map((s) => ({ en: s.en, got: tryRenderText(de, s.text) }))
      .filter(
        ({ got }) =>
          got === null || /[{}]/.test(got) || got.includes('\u0001') || got.includes('\u0002'),
      );
    expect(missing).toEqual([]);
  });

  it('use every key of the dictionary at least once, except the ones only the demo uses', () => {
    const used = new Set(samples.flatMap((s) => [...keysOf(s.text)]));
    const dictionary = leaves(sharedMessages.en.texts).map(([path]) => path);
    const demoOnly = new Set(['routing.new_prefix', 'routing.path_change']);
    // Keys the tests of the server reach only in some states or not at all.
    const rare = new Set([
      'incident.label.platform',
      'incident.title.dns_elevated',
      'incident.title.loss_inside',
      'incident.title.ipv4',
      'incident.observation.routing_event_details',
      'incident.observation.routing_prefix',
      'incident.observation.routing_prefix_details',
      'incident.routing_detail.origin',
      'incident.routing_detail.previously',
      'incident.routing_detail.seen_by',
      'incident.hypothesis.origin_new',
      'incident.hypothesis.rpki_invalid',
      'incident.hypothesis.provider_wide',
      'incident.hypothesis.ipv6_only',
      'incident.hypothesis.ipv4_only',
      'common.asn',
      'common.duration.hours',
      'common.duration.min_sec',
      'common.duration.seconds',
    ]);
    const unused = dictionary.filter(
      (key) => !used.has(key) && !demoOnly.has(key) && !rare.has(key),
    );
    expect(unused).toEqual([]);
  });

  it('know every key the Go sources write', () => {
    const files = [
      'incidents/text.go',
      'incidents/diagnosis.go',
      'routing/texts.go',
      'routing/detect.go',
      'routing/detect_churn.go',
      'routing/detect_visibility.go',
      'routing/detect_withdrawal.go',
      'loctext/loctext.go',
    ];
    const keys = new Set<string>();
    for (const file of files) {
      const source = readFileSync(
        fileURLToPath(new URL(`../../../backend/internal/${file}`, import.meta.url)),
        'utf8',
      );
      for (const match of source.matchAll(/"((?:incident|routing|common)\.[a-z0-9_.]+)"/g)) {
        keys.add(match[1] ?? '');
      }
    }
    expect(keys.size).toBeGreaterThan(100);
    for (const key of keys) {
      expect(en.has(`texts.${key}`), key).toBe(true);
      expect(de.has(`texts.${key}`), key).toBe(true);
    }
  });

  it.each(['en', 'de'] as const)('use no dashes as punctuation in %s', (locale) => {
    expect(leaves(sharedMessages[locale].texts).filter(([, text]) => /[–—]/.test(text))).toEqual(
      [],
    );
  });
});

describe('renderText', () => {
  const title: TextValue = { key: 'incident.title.elevated', params: { label: 'Quad9' } };

  it('renders in the reader language', () => {
    expect(renderText(en, title, 'fallback')).toBe('Quad9: elevated failure rate');
    expect(renderText(de, title, 'fallback')).toBe('Quad9: erhöhte Fehlerrate');
  });

  it('builds plurals and nested texts', () => {
    const text: TextValue = {
      key: 'incident.title.widespread',
      params: { label: { key: 'incident.label.monitored_targets', params: { count: 1 } } },
    };
    expect(renderText(en, text, '')).toBe('Widespread failures across 1 monitored target');
    expect(
      renderText(
        de,
        {
          ...text,
          params: { label: { key: 'incident.label.monitored_targets', params: { count: 12 } } },
        },
        '',
      ),
    ).toBe('Verbreitete Ausfälle: 12 überwachte Ziele');
  });

  it('capitalises a nested text that opens the sentence', () => {
    const text: TextValue = {
      key: 'incident.diagnosis.alternatives_ok',
      params: {
        alternatives: { key: 'incident.comparison', params: { kind: 'cdns' } },
        label: 'Example CDN',
      },
    };
    expect(renderText(en, text, '')).toBe(
      'Other CDNs work from the affected area, which points at Example CDN rather than at the access networks.',
    );
    expect(renderText(de, text, '')).toMatch(/^Andere CDNs funktionieren/);
  });

  it('shows times in UTC, with the date only when the day changes', () => {
    const window = (from: string, to: string): TextValue => ({
      key: 'incident.observation.divergence',
      params: {
        bad: '6',
        good: '4',
        what: { key: 'incident.measurements', params: { type: 'dns', ip: 0 } },
        label: 'Quad9',
        share: 3.5,
        total: 1500,
        from,
        to,
      },
    });
    expect(renderText(en, window('2026-11-18T12:05:00Z', '2026-11-18T12:15:00Z'), '')).toBe(
      'IPv6 DNS queries to Quad9 failed for 3.5 % of 1,500 measurements between 12:05 and 12:15 UTC, while IPv4 kept working.',
    );
    expect(renderText(de, window('2026-11-18T23:55:00Z', '2026-11-19T00:10:00Z'), '')).toBe(
      'DNS-Abfragen über IPv6 an Quad9 schlugen zwischen 18.11.2026 23:55 und 19.11.2026 00:10 UTC bei 3,5 % von 1.500 Messungen fehl, über IPv4 funktionierten sie weiter.',
    );
  });

  it('joins lists with a comma', () => {
    const text: TextValue = {
      key: 'incident.title.platform',
      params: {
        reasons: [
          { key: 'incident.platform_reason', params: { reason: 'ingest_lag' } },
          { key: 'incident.platform_reason', params: { reason: 'volume_collapse' } },
        ],
      },
    };
    expect(renderText(en, text, '')).toBe(
      'Measurement platform: ingest lag, measurement volume collapsed',
    );
  });

  it.each([
    ['no text', null],
    ['an unknown key', { key: 'incident.title.something_new', params: { label: 'Quad9' } }],
    [
      'an unknown nested key',
      {
        key: 'incident.title.elevated',
        params: { label: { key: 'incident.label.new', params: {} } },
      },
    ],
    [
      'an unknown key in a list',
      { key: 'incident.title.platform', params: { reasons: [{ key: 'x.y', params: {} }] } },
    ],
    ['a missing param', { key: 'incident.title.elevated', params: {} }],
    ['params that are not an object', { key: 'incident.title.elevated', params: null }],
  ] as [string, TextValue | null][])('falls back to English for %s', (_, text) => {
    expect(renderText(de, text, 'English sentence')).toBe('English sentence');
  });
});
