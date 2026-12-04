import { describe, expect, it } from 'vitest';

import { createApiClient, type LocalizedText } from '@netpulse/api-client';
import { createDemoTransport } from '@netpulse/api-client/demo';
import { createTranslator, renderText, tryRenderText } from '@netpulse/i18n';

import { dictionaries } from '../i18n/dictionaries';

// The demo sends its generated sentences in English and as keys, as the server does. Rendering
// the keys from the dictionary must give the English sentence again, and German must know every
// key, so that demo mode reads the same as the server in both languages.

const NOW = Date.UTC(2026, 11, 4, 10, 30, 0);
const client = createApiClient(
  createDemoTransport({ seed: 7, now: () => NOW, getCookie: () => '', setCookie: () => undefined }),
);
const en = createTranslator('en', dictionaries.en);
const de = createTranslator('de', dictionaries.de);

/** Digit grouping is the only difference between the demo and the dictionary ("1500", "1,500"). */
function normalize(s: string): string {
  return s.replace(/(\d),(?=\d{3}\b)/g, '$1');
}

interface Sample {
  en: string;
  text: LocalizedText | null | undefined;
}

async function samples(): Promise<Sample[]> {
  const out: Sample[] = [];
  const incidents = await client.public.incidents.list({ limit: 200 });
  for (const incident of incidents.data) {
    out.push({ en: incident.title, text: incident.title_text });
    const detail = (await client.public.incidents.get(incident.public_id)).data;
    out.push({ en: detail.summary, text: detail.summary_text });
    detail.analysis.observations.forEach((text, index) => {
      out.push({ en: text, text: detail.analysis.observations_text?.[index] });
    });
    detail.analysis.hypotheses.forEach((text, index) => {
      out.push({ en: text, text: detail.analysis.hypotheses_text?.[index] });
    });
  }
  const events = await client.public.routing.events({ limit: 200 });
  for (const event of events.data) out.push({ en: event.summary, text: event.summary_text });
  return out;
}

describe('generated sentences of the demo', () => {
  it('carry a key for every sentence and render in English as written', async () => {
    const all = await samples();
    expect(all.length).toBeGreaterThan(50);
    const wrong = all
      .map((sample) => ({ want: sample.en, got: tryRenderText(en, sample.text) }))
      .filter(({ want, got }) => got === null || normalize(got) !== normalize(want));
    expect(wrong).toEqual([]);
  });

  it('render completely in German', async () => {
    const missing = (await samples())
      .map((sample) => ({ en: sample.en, got: tryRenderText(de, sample.text) }))
      .filter(({ got }) => got === null || /[{}]/.test(got));
    expect(missing).toEqual([]);
  });

  it('fall back to the English sentence without a key', () => {
    expect(renderText(de, null, 'Quad9: elevated failure rate')).toBe('Quad9: elevated failure rate');
    expect(renderText(de, { key: 'incident.title.elevated', params: { label: 'Quad9' } }, '')).toBe(
      'Quad9: erhöhte Fehlerrate',
    );
  });
});
