export interface CsvColumn<T> {
  id: string;
  header: string;
  value: (row: T) => unknown;
}

/** A spreadsheet runs a cell as a formula when it starts with one of these. */
const FORMULA_START = /^[=+\-@\t\r]/;
const NEEDS_QUOTES = /[",\r\n]/;

function toText(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'string') return value;
  if (typeof value === 'number') return Number.isFinite(value) ? String(value) : '';
  if (typeof value === 'bigint' || typeof value === 'boolean') return String(value);
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? '' : value.toISOString();
  if (Array.isArray(value)) return value.map(toText).join('; ');
  try {
    return JSON.stringify(value) ?? '';
  } catch {
    return '';
  }
}

function toField(value: unknown): string {
  let text = toText(value);
  // A value typed as a number cannot carry a formula: -4.2 stays a number in the sheet.
  const isNumber = typeof value === 'number' || typeof value === 'bigint';
  if (!isNumber && FORMULA_START.test(text)) text = `'${text}`;
  return NEEDS_QUOTES.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
}

/**
 * Serializes rows as CSV after RFC 4180: comma separated, CRLF after every record, fields with
 * a comma, a quote or a line break are quoted, quotes are doubled. The first record holds the
 * headers. Text that starts with `=`, `+`, `-` or `@` gets a leading single quote, so that a
 * spreadsheet does not run it as a formula.
 */
export function toCsv<T>(columns: CsvColumn<T>[], rows: T[]): string {
  const lines = [columns.map((column) => toField(column.header)).join(',')];
  for (const row of rows) {
    lines.push(columns.map((column) => toField(column.value(row))).join(','));
  }
  return `${lines.join('\r\n')}\r\n`;
}

/**
 * Offers text as a file download. CSV gets a byte order mark, without it Excel reads UTF-8 as
 * the local code page and breaks every non-ASCII character.
 */
export function downloadText(filename: string, text: string, mime = 'text/csv;charset=utf-8'): void {
  if (typeof document === 'undefined') return;
  const parts = mime.startsWith('text/csv') && !text.startsWith('﻿') ? ['﻿', text] : [text];
  const url = URL.createObjectURL(new Blob(parts, { type: mime }));
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.rel = 'noopener';
  link.style.display = 'none';
  document.body.append(link);
  link.click();
  link.remove();
  // Revoking in the same task cancels the download in some browsers.
  setTimeout(() => URL.revokeObjectURL(url), 0);
}
