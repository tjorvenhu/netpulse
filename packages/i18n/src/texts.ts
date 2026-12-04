import type { Locale } from './locale';
import type { MessageParams } from './message';

/**
 * Generated sentences of the server as key and params (LocalizedText in @netpulse/api-client).
 * Declared structurally here, so this package does not depend on the API client.
 */
export interface TextValue {
  key: string;
  params?: Record<string, TextParamValue> | null;
}

export type TextParamValue = string | number | boolean | null | undefined | TextValue | TextValue[];

/** The part of a Translator that renderText needs. Its dictionary holds the namespace "texts". */
export interface TextTranslator {
  locale: Locale;
  dynamic: (key: string, params?: MessageParams, fallback?: string) => string;
  has: (key: string) => boolean;
}

const ISO_TIME = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/;
const UNRESOLVED = /\{[A-Za-z0-9_]+\}/;

function isText(value: unknown): value is TextValue {
  return (
    typeof value === 'object' &&
    value !== null &&
    !Array.isArray(value) &&
    typeof (value as TextValue).key === 'string'
  );
}

function pad(n: number): string {
  return String(n).padStart(2, '0');
}

/** UTC clock time, with the date when the times of one text fall on different UTC days. */
function formatTime(iso: string, withDate: boolean, locale: Locale): string {
  const d = new Date(iso);
  const clock = `${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())}`;
  if (!withDate) return clock;
  const [year, month, day] = [d.getUTCFullYear(), pad(d.getUTCMonth() + 1), pad(d.getUTCDate())];
  return locale === 'de' ? `${day}.${month}.${year} ${clock}` : `${year}-${month}-${day} ${clock}`;
}

function capitalize(s: string, locale: Locale): string {
  return s.charAt(0).toLocaleUpperCase(locale) + s.slice(1);
}

function renderList(t: TextTranslator, list: unknown[]): string | null {
  const parts: string[] = [];
  for (const item of list) {
    if (!isText(item)) return null;
    const part = tryRenderText(t, item);
    if (part === null) return null;
    parts.push(part);
  }
  return parts.join(', ');
}

/**
 * Renders a generated sentence from the dictionary, or returns null when the text, a nested text
 * or a param it needs is unknown. Nested texts are rendered first; one that opens the sentence
 * gets a capital letter.
 */
export function tryRenderText(
  t: TextTranslator,
  text: TextValue | null | undefined,
): string | null {
  if (!isText(text)) return null;
  const key = `texts.${text.key}`;
  if (!t.has(key)) return null;
  const params = text.params ?? {};
  const times = Object.values(params).filter(
    (v): v is string => typeof v === 'string' && ISO_TIME.test(v),
  );
  const withDate = new Set(times.map((v) => v.slice(0, 10))).size > 1;

  const values: MessageParams = {};
  const nested: [string, string][] = [];
  for (const [name, value] of Object.entries(params)) {
    if (isText(value)) {
      const rendered = tryRenderText(t, value);
      if (rendered === null) return null;
      // A marker keeps the position visible, so a nested text at the start can be capitalised.
      const marker = `\u0001${nested.length}\u0002`;
      nested.push([marker, rendered]);
      values[name] = marker;
    } else if (Array.isArray(value)) {
      const rendered = renderList(t, value);
      if (rendered === null) return null;
      values[name] = rendered;
    } else if (typeof value === 'boolean') {
      values[name] = String(value);
    } else if (typeof value === 'string' && ISO_TIME.test(value)) {
      values[name] = formatTime(value, withDate, t.locale);
    } else if (typeof value === 'string' || typeof value === 'number') {
      values[name] = value;
    }
  }
  let out = t.dynamic(key, values);
  if (UNRESOLVED.test(out)) return null;
  for (const [marker, rendered] of nested) {
    const value = out.startsWith(marker) ? capitalize(rendered, t.locale) : rendered;
    out = out.replaceAll(marker, value);
  }
  return out;
}

/**
 * A generated sentence of the server in the reader's language. Falls back to the English sentence
 * of the API when the text is absent or the dictionary does not know a key of it.
 */
export function renderText(
  t: TextTranslator,
  text: TextValue | null | undefined,
  fallback: string,
): string {
  return tryRenderText(t, text) ?? fallback;
}

/**
 * Items with an English `title` and its `title_text` (incidents on charts and on the globe) with
 * the title in the reader's language.
 */
export function localizeTitles<T extends { title: string; title_text?: TextValue | null }>(
  t: TextTranslator,
  items: readonly T[],
): T[] {
  return items.map((item) => ({ ...item, title: renderText(t, item.title_text, item.title) }));
}
