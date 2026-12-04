const CONTINENTS = ['AF', 'AN', 'AS', 'EU', 'NA', 'OC', 'SA'] as const;
export type ContinentKey = (typeof CONTINENTS)[number] | 'unknown';

/** Continent codes of the API to message keys (data.continents.*). Other codes become "unknown". */
export function continentKey(code: string | null | undefined): ContinentKey {
  return (CONTINENTS as readonly string[]).includes(code ?? '') ? (code as ContinentKey) : 'unknown';
}
