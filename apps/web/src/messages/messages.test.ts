import { describe, expect, it } from 'vitest';

import { de } from './de';
import { en } from './en';

function leaves(value: unknown, path = ''): [string, string][] {
  if (typeof value === 'string') return [[path, value]];
  if (value && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, child]) => leaves(child, path ? `${path}.${key}` : key));
  }
  return [];
}

describe('site messages', () => {
  for (const [locale, messages] of [
    ['en', en],
    ['de', de],
  ] as const) {
    it(`${locale}: no dashes used as punctuation`, () => {
      const offending = leaves(messages).filter(([, text]) => /[–—]/.test(text));
      expect(offending).toEqual([]);
    });

    it(`${locale}: no empty strings`, () => {
      expect(leaves(messages).filter(([, text]) => text.trim() === '')).toEqual([]);
    });
  }

  it('German has every key of English', () => {
    const german = new Set(leaves(de).map(([path]) => path));
    expect(leaves(en).map(([path]) => path).filter((path) => !german.has(path))).toEqual([]);
  });
});
