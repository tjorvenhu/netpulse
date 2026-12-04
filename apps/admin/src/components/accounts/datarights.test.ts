import { describe, expect, it } from 'vitest';

import { en } from '../../messages/en';
import { de } from '../../messages/de';

import { erasureMark, erasureProgress, kindParam, statusParam } from './datarights';

describe('erasureProgress', () => {
  it('counts cleared tables of the request once', () => {
    expect(
      erasureProgress({
        tables: ['measurements', 'traceroutes', 'agg_node_1h'],
        tables_done: ['measurements', 'measurements', 'other'],
      }),
    ).toEqual({ done: 1, total: 3 });
  });

  it('is zero of zero for a request without tables', () => {
    expect(erasureProgress({ tables: [], tables_done: [] })).toEqual({ done: 0, total: 0 });
  });
});

describe('filters', () => {
  it('joins known statuses and drops the rest', () => {
    expect(statusParam(['pending', 'failed', 'bogus'])).toBe('pending,failed');
    expect(statusParam([])).toBeUndefined();
    expect(statusParam(undefined)).toBeUndefined();
  });

  it('sends a kind only when exactly one known kind is chosen', () => {
    expect(kindParam(['node'])).toBe('node');
    expect(kindParam(['node', 'network'])).toBeUndefined();
    expect(kindParam(['planet'])).toBeUndefined();
    expect(kindParam(undefined)).toBeUndefined();
  });
});

describe('erasureMark', () => {
  it('gives every status its own mark', () => {
    const marks = ['pending', 'running', 'done', 'failed'].map(erasureMark);
    expect(new Set(marks).size).toBe(4);
    expect(erasureMark('unknown')).toBe('waiting');
  });
});

describe('messages', () => {
  it('names every status, kind and origin in both languages', () => {
    for (const messages of [en, de]) {
      const { erasures } = messages.dataRights;
      expect(Object.keys(erasures.status).sort()).toEqual(['done', 'failed', 'pending', 'running']);
      expect(Object.keys(erasures.kind).sort()).toEqual(['network', 'node']);
      expect(Object.keys(erasures.origin).sort()).toEqual([
        'account_deletion',
        'admin',
        'opt_out',
        'owner',
      ]);
    }
  });

  it('uses no dashes as punctuation', () => {
    const texts = (value: unknown): string[] =>
      typeof value === 'string'
        ? [value]
        : value && typeof value === 'object'
          ? Object.values(value).flatMap(texts)
          : [];
    for (const messages of [en, de]) {
      for (const text of texts(messages.dataRights)) expect(text).not.toMatch(/[–—]/);
    }
  });
});
