import { describe, expect, it } from 'vitest';

import { COUNTRY_CODES, countryItems } from './countries';

describe('country list', () => {
  it('holds the 249 assigned codes and XK, each once', () => {
    expect(COUNTRY_CODES).toHaveLength(250);
    expect(new Set(COUNTRY_CODES).size).toBe(COUNTRY_CODES.length);
    for (const code of COUNTRY_CODES) expect(code).toMatch(/^[A-Z]{2}$/);
  });

  it('sorts by the name in the active language', () => {
    const names: Record<string, string> = { DE: 'Deutschland', AT: 'Österreich', CH: 'Schweiz' };
    const items = countryItems((code) => names[code] ?? `~${code}`, 'de').filter(
      (item) => item.id in names,
    );
    expect(items.map((item) => item.id)).toEqual(['DE', 'AT', 'CH']);
  });
});
