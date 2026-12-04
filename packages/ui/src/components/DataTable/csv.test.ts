import { afterEach, describe, expect, it, vi } from 'vitest';

import { downloadText, toCsv, type CsvColumn } from './csv';

interface Line {
  name: string;
  note: string | null;
  value: unknown;
}

const columns: CsvColumn<Line>[] = [
  { id: 'name', header: 'Name', value: (row) => row.name },
  { id: 'note', header: 'Note, short', value: (row) => row.note },
  { id: 'value', header: 'Value', value: (row) => row.value },
];

describe('toCsv', () => {
  it('writes a header record and ends every record with CRLF', () => {
    const csv = toCsv(columns, [{ name: 'a', note: 'b', value: 1 }]);
    expect(csv).toBe('Name,"Note, short",Value\r\na,b,1\r\n');
  });

  it('quotes fields with a comma, a quote or a line break and doubles quotes', () => {
    const csv = toCsv(columns, [
      { name: 'Frankfurt, DE', note: 'said "ok"', value: 'line 1\nline 2' },
      { name: 'plain', note: 'carriage\rreturn', value: '' },
    ]);
    expect(csv.split('\r\n').slice(1, 2)).toEqual(['"Frankfurt, DE","said ""ok""","line 1\nline 2"']);
    expect(csv).toContain('plain,"carriage\rreturn",\r\n');
  });

  it('writes nothing for missing values and never the word null', () => {
    const csv = toCsv(columns, [{ name: 'a', note: null, value: undefined }]);
    expect(csv).toBe('Name,"Note, short",Value\r\na,,\r\n');
    expect(toCsv(columns, [{ name: 'a', note: null, value: Number.NaN }])).toContain('a,,\r\n');
  });

  it('guards text that a spreadsheet would run as a formula', () => {
    const csv = toCsv(columns, [
      { name: '=SUM(A1:A9)', note: '+49 30 1234', value: '@cmd' },
      { name: '-2+3', note: '=HYPERLINK("http://x","y")', value: '\tpadded' },
    ]);
    const lines = csv.split('\r\n');
    expect(lines[1]).toBe("'=SUM(A1:A9),'+49 30 1234,'@cmd");
    expect(lines[2]).toBe(`'-2+3,"'=HYPERLINK(""http://x"",""y"")",'\tpadded`);
  });

  it('keeps real numbers as numbers, also negative ones', () => {
    const csv = toCsv(columns, [{ name: 'delta', note: null, value: -4.2 }]);
    expect(csv).toContain('delta,,-4.2\r\n');
  });

  it('serializes dates, booleans and lists', () => {
    const csv = toCsv(columns, [
      { name: 'a', note: null, value: new Date('2026-12-03T14:05:00Z') },
      { name: 'b', note: null, value: true },
      { name: 'c', note: null, value: ['x', 'y'] },
    ]);
    expect(csv).toContain('a,,2026-12-03T14:05:00.000Z\r\n');
    expect(csv).toContain('b,,true\r\n');
    expect(csv).toContain('c,,x; y\r\n');
  });

  it('writes only the header for no rows', () => {
    expect(toCsv(columns, [])).toBe('Name,"Note, short",Value\r\n');
  });
});

describe('downloadText', () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('clicks a temporary download link and removes it again', async () => {
    const blobs: Blob[] = [];
    vi.stubGlobal('URL', {
      createObjectURL: (blob: Blob) => {
        blobs.push(blob);
        return 'blob:test';
      },
      revokeObjectURL: vi.fn(),
    });
    const clicked: { download: string; href: string }[] = [];
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      clicked.push({ download: this.download, href: this.href });
    });

    downloadText('nodes.csv', 'a,b\r\n');

    expect(clicked).toEqual([{ download: 'nodes.csv', href: 'blob:test' }]);
    expect(document.querySelector('a[download]')).toBeNull();
    expect(blobs[0]?.type).toBe('text/csv;charset=utf-8');
    // Byte order mark (3 bytes) in front of the 5 bytes of text.
    expect(blobs[0]?.size).toBe(8);
  });

  it('adds no byte order mark to other types', () => {
    const blobs: Blob[] = [];
    vi.stubGlobal('URL', {
      createObjectURL: (blob: Blob) => {
        blobs.push(blob);
        return 'blob:test';
      },
      revokeObjectURL: vi.fn(),
    });
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});

    downloadText('nodes.json', '{}', 'application/json');
    expect(blobs[0]?.size).toBe(2);
  });
});
