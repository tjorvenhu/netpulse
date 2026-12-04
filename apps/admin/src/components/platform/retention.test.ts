import { describe, expect, it } from 'vitest';

import type { RetentionSetting } from '@netpulse/api-client';

import { appliedDiffers, planRetention, retentionBody, shortens } from './retention';

function setting(
  key: string,
  days: number,
  min: number,
  max: number,
  applied: number | null = days,
): RetentionSetting {
  return {
    key,
    days,
    default_days: days,
    min_days: min,
    max_days: max,
    stored: false,
    table: key.replace(/^retention\./, ''),
    applied_days: applied,
    updated_at: null,
    updated_by: null,
  };
}

const raw = setting('retention.raw_days', 7, 1, 90);
const daily = setting('retention.agg_1d_days', 0, 0, 36500);

describe('shortens', () => {
  it.each([
    ['fewer days', raw, 7, 3, true],
    ['more days', raw, 7, 14, false],
    ['the same days', raw, 7, 7, false],
    ['from without limit to a limit', daily, 0, 3650, true],
    ['from a limit to without limit', daily, 3650, 0, false],
    ['a longer limit', daily, 1000, 3650, false],
    ['a shorter limit', daily, 3650, 1000, true],
  ])('%s', (_name, s, from, to, want) => {
    expect(shortens(s, from, to)).toBe(want);
  });
});

describe('planRetention', () => {
  it('sends only what changed and marks what deletes data', () => {
    const plan = planRetention([raw, daily], {
      'retention.raw_days': ' 3 ',
      'retention.agg_1d_days': '0',
    });
    expect(plan.invalid).toEqual([]);
    expect(plan.changes.map((c) => [c.setting.key, c.days, c.shorter])).toEqual([
      ['retention.raw_days', 3, true],
    ]);
    expect(retentionBody(plan.changes)).toEqual({ 'retention.raw_days': 3 });
  });

  it.each([
    ['below the minimum', '0'],
    ['above the maximum', '91'],
    ['a fraction', '7.5'],
    ['text', 'seven'],
    ['empty', ''],
  ])('refuses %s', (_name, text) => {
    const plan = planRetention([raw], { 'retention.raw_days': text });
    expect(plan.invalid).toEqual(['retention.raw_days']);
    expect(plan.changes).toEqual([]);
  });

  it('takes 0 for a setting without limit', () => {
    const limited = setting('retention.agg_1d_days', 3650, 0, 36500);
    const plan = planRetention([limited], { 'retention.agg_1d_days': '0' });
    expect(plan.changes).toMatchObject([{ days: 0, shorter: false }]);
  });
});

describe('appliedDiffers', () => {
  it.each([
    ['applied as set', setting('retention.raw_days', 7, 1, 90, 7), false],
    ['applied in part', setting('retention.raw_days', 7, 1, 90, 30), true],
    ['not readable', setting('retention.raw_days', 7, 1, 90, null), null],
  ])('%s', (_name, s, want) => {
    expect(appliedDiffers(s)).toBe(want);
  });
});
