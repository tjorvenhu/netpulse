/**
 * Small parsers for the form fields of the operations center. The fields are text inputs; these
 * turn the text into what the API takes and back.
 */

/** "a, b  c" becomes ["a", "b", "c"]. Commas, semicolons and white space separate. */
export function parseList(text: string): string[] {
  return text
    .split(/[\s,;]+/)
    .map((entry) => entry.trim())
    .filter((entry) => entry !== '');
}

/** AS numbers from "AS64500, 64501". Null when one entry is not an AS number. */
export function parseAsnList(text: string): number[] | null {
  const out: number[] = [];
  for (const entry of parseList(text)) {
    const match = /^(?:as)?(\d{1,10})$/i.exec(entry);
    if (!match) return null;
    const asn = Number(match[1]);
    if (!Number.isSafeInteger(asn) || asn <= 0 || asn > 4_294_967_295) return null;
    out.push(asn);
  }
  return out;
}

/** Country codes from "de, FR". Null when one entry is not two letters. */
export function parseCountryList(text: string): string[] | null {
  const out: string[] = [];
  for (const entry of parseList(text)) {
    if (!/^[a-z]{2}$/i.test(entry)) return null;
    out.push(entry.toUpperCase());
  }
  return out;
}

/**
 * A time typed as "2026-12-04", "2026-12-04 14:30" or RFC 3339. Without a zone the time is
 * UTC. Empty text is null, text that is not a time is undefined.
 */
export function parseTime(text: string): string | null | undefined {
  const value = text.trim();
  if (value === '') return null;
  const plain = /^(\d{4}-\d{2}-\d{2})(?:[ T](\d{2}:\d{2})(?::(\d{2}))?)?$/.exec(value);
  const candidate = plain ? `${plain[1]}T${plain[2] ?? '00:00'}:${plain[3] ?? '00'}Z` : value;
  const ms = Date.parse(candidate);
  return Number.isFinite(ms) ? new Date(ms).toISOString() : undefined;
}

/** The input form of a time: "2026-12-04 14:30" in UTC. Null is the empty string. */
export function formatTimeInput(iso: string | null | undefined): string {
  if (!iso) return '';
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return '';
  return new Date(ms).toISOString().slice(0, 16).replace('T', ' ');
}

/** A whole number in [min, max] from text, or null. */
export function parseInteger(text: string, min: number, max: number): number | null {
  if (!/^-?\d+$/.test(text.trim())) return null;
  const value = Number(text.trim());
  return Number.isSafeInteger(value) && value >= min && value <= max ? value : null;
}

/** A number in [min, max] from text with a dot or a comma, or null. */
export function parseNumber(text: string, min: number, max: number): number | null {
  const normalized = text.trim().replace(',', '.');
  if (!/^-?\d+(?:\.\d+)?$/.test(normalized)) return null;
  const value = Number(normalized);
  return Number.isFinite(value) && value >= min && value <= max ? value : null;
}
