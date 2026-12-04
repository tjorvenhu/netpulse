import type { Series } from '@netpulse/api-client/types';
import { createFormatters } from '@netpulse/i18n';
import { describe, expect, it } from 'vitest';

import { extent, niceTicks, rampStep } from './scale';
import {
  alignSeries,
  annotationAt,
  assignAxes,
  chooseAxisFormat,
  formatTimeTick,
  gapRanges,
  lastValue,
  nearestIndex,
  timeTicks,
} from './timeseries-data';

const T0 = Date.parse('2026-12-03T14:00:00Z') / 1000;

function at(minute: number): string {
  return new Date((T0 + minute * 60) * 1000).toISOString();
}

function series(key: string, unit: Series['unit'], points: [number, number | null][]): Series {
  return { key, label: key, unit, points: points.map(([minute, v]) => ({ t: at(minute), v })) };
}

describe('alignSeries', () => {
  it('uses the union of all timestamps and fills what is missing with null', () => {
    const a = series('a', 'ms', [
      [0, 10],
      [1, 11],
      [3, 13],
    ]);
    const b = series('b', 'ms', [
      [1, 21],
      [2, 22],
    ]);
    const aligned = alignSeries([a, b]);
    expect(aligned.times).toEqual([T0, T0 + 60, T0 + 120, T0 + 180]);
    expect(aligned.values).toEqual([
      [10, 11, null, 13],
      [null, 21, 22, null],
    ]);
  });

  it('sorts timestamps and never turns null into 0', () => {
    const a = series('a', 'ms', [
      [2, null],
      [0, 0],
      [1, null],
    ]);
    const aligned = alignSeries([a]);
    expect(aligned.times).toEqual([T0, T0 + 60, T0 + 120]);
    expect(aligned.values[0]).toEqual([0, null, null]);
    expect(aligned.values[0]?.filter((v) => v === 0)).toHaveLength(1);
  });

  it('drops unreadable timestamps and treats values that are not finite as no data', () => {
    const aligned = alignSeries([
      {
        points: [
          { t: 'not a date', v: 5 },
          { t: at(0), v: Number.NaN },
          { t: at(1), v: 7 },
        ],
      },
    ]);
    expect(aligned.times).toEqual([T0, T0 + 60]);
    expect(aligned.values[0]).toEqual([null, 7]);
  });

  it('returns an empty axis for no series', () => {
    expect(alignSeries([])).toEqual({ times: [], values: [] });
  });
});

describe('gapRanges', () => {
  const times = [0, 10, 20, 30, 40, 50];

  it('finds the stretches where every series is null', () => {
    const values = [
      [1, null, null, 4, null, 6],
      [1, null, null, null, 5, 6],
    ];
    expect(gapRanges(times, values)).toEqual([{ from: 0, to: 30 }]);
  });

  it('starts and ends at the edges of the axis', () => {
    const values = [[null, null, 3, 4, null, null]];
    expect(gapRanges(times, values)).toEqual([
      { from: 0, to: 20 },
      { from: 30, to: 50 },
    ]);
  });

  it('ignores hidden series', () => {
    const values = [
      [1, 2, 3, 4, 5, 6],
      [1, null, null, 4, 5, 6],
    ];
    expect(gapRanges(times, values)).toEqual([]);
    expect(gapRanges(times, values, [false, true])).toEqual([{ from: 0, to: 30 }]);
  });

  it('claims nothing without a visible series and covers everything when all is null', () => {
    expect(gapRanges(times, [[1, null, 3, 4, 5, 6]], [false])).toEqual([]);
    expect(gapRanges(times, [[null, null, null, null, null, null]])).toEqual([{ from: 0, to: 50 }]);
    expect(gapRanges([], [[]])).toEqual([]);
  });

  it('does not count 0 as a gap', () => {
    expect(gapRanges(times, [[0, 0, 0, 0, 0, 0]])).toEqual([]);
  });
});

describe('nearestIndex', () => {
  const times = [0, 10, 20, 40];

  it('returns the closest timestamp', () => {
    expect(nearestIndex(times, -5)).toBe(0);
    expect(nearestIndex(times, 4)).toBe(0);
    expect(nearestIndex(times, 6)).toBe(1);
    expect(nearestIndex(times, 29)).toBe(2);
    expect(nearestIndex(times, 31)).toBe(3);
    expect(nearestIndex(times, 1000)).toBe(3);
  });

  it('prefers the earlier timestamp on a tie and handles short axes', () => {
    expect(nearestIndex(times, 5)).toBe(0);
    expect(nearestIndex([7], 100)).toBe(0);
    expect(nearestIndex([], 1)).toBe(-1);
  });
});

describe('lastValue', () => {
  it('skips trailing nulls and keeps a real 0', () => {
    expect(
      lastValue([
        { t: at(0), v: 4 },
        { t: at(1), v: 0 },
        { t: at(2), v: null },
      ]),
    ).toEqual({ t: at(1), v: 0 });
    expect(lastValue([{ t: at(0), v: null }])).toBeNull();
  });
});

describe('assignAxes', () => {
  it('puts the first unit left, the second right and draws no third', () => {
    const result = assignAxes([
      { unit: 'ms' },
      { unit: 'percent' },
      { unit: 'ms' },
      { unit: 'count' },
      { unit: 'percent' },
    ]);
    expect(result.left).toBe('ms');
    expect(result.right).toBe('percent');
    expect(result.sides).toEqual(['left', 'right', 'left', null, 'right']);
  });

  it('uses one axis for one unit', () => {
    expect(assignAxes([{ unit: 'ms' }, { unit: 'ms' }])).toEqual({
      left: 'ms',
      right: null,
      sides: ['left', 'left'],
    });
  });
});

describe('chooseAxisFormat', () => {
  const fmt = createFormatters('en');

  it('keeps milliseconds below ten seconds and switches the whole axis to seconds above', () => {
    const small = chooseAxisFormat('ms', 480, fmt);
    expect(small.unit).toBe('ms');
    expect(small.format(250)).toBe('250');
    const large = chooseAxisFormat('ms', 30_000, fmt);
    expect(large.unit).toBe('s');
    expect(large.format(15_000)).toBe('15');
  });

  it('writes percent as it is and a ratio as percent', () => {
    expect(chooseAxisFormat('percent', 100, fmt).format(99.5)).toBe('99.5');
    const ratio = chooseAxisFormat('ratio', 1, fmt);
    expect(ratio.unit).toBe('%');
    expect(ratio.format(0.07)).toBe('7');
    expect(ratio.format(0.995)).toBe('99.5');
  });

  it('writes counts in full below ten thousand and compact above', () => {
    const small = chooseAxisFormat('count', 2000, fmt);
    expect(small.unit).toBe('');
    expect(small.format(1500)).toBe('1,500');
    expect(chooseAxisFormat('count', 40_000, fmt).format(20_000)).toBe('20K');
    const rate = chooseAxisFormat('per_sec', 40_000, fmt);
    expect(rate.unit).toBe('/s');
    expect(rate.format(12_500)).toBe('12.5K');
  });

  it('scales bytes by the largest value of the axis', () => {
    const axis = chooseAxisFormat('bytes', 3_200_000, fmt);
    expect(axis.unit).toBe('MB');
    expect(axis.format(1_500_000)).toBe('1.5');
    expect(chooseAxisFormat('bytes', 800, fmt).unit).toBe('B');
    const memory = chooseAxisFormat('megabytes', 1800, fmt);
    expect(memory.unit).toBe('GB');
    expect(memory.format(900)).toBe('0.9');
    expect(chooseAxisFormat('megabytes', 300, fmt).unit).toBe('MB');
  });

  it('writes rates per minute', () => {
    const rate = chooseAxisFormat('per_minute', 4200, fmt);
    expect(rate.unit).toBe('/min');
    expect(rate.format(4200)).toBe('4,200');
  });

  it('falls back to plain numbers without a unit', () => {
    expect(chooseAxisFormat(undefined, 10, fmt)).toMatchObject({ unit: '' });
  });
});

describe('time ticks', () => {
  const fmt = createFormatters('en');

  it('places at most the asked number of ticks on round steps', () => {
    const { ticks, step } = timeTicks(T0, T0 + 6 * 3600, 5);
    expect(step).toBe(7200);
    expect(ticks).toEqual([T0, T0 + 7200, T0 + 14_400, T0 + 21_600]);
    expect(timeTicks(T0 + 1, T0 + 86_400 * 7, 5).ticks.length).toBeLessThanOrEqual(5);
  });

  it('labels time of day, the date at midnight and the date for long steps', () => {
    const midnight = Date.parse('2026-12-04T00:00:00Z') / 1000;
    expect(formatTimeTick(T0, 3600, 'utc', fmt)).toBe('14:00');
    expect(formatTimeTick(midnight, 3600, 'utc', fmt)).toBe('12-04');
    expect(formatTimeTick(T0, 86_400, 'utc', fmt)).toBe('12-03');
    expect(formatTimeTick(T0 + 5, 5, 'utc', fmt)).toBe('14:00:05');
  });
});

describe('annotationAt', () => {
  const base = { incident_id: 'i', public_id: 'NP-1', severity: 'major' as const };
  const annotations = [
    { ...base, title: 'closed', from: at(0), to: at(10) },
    { ...base, title: 'ongoing', from: at(30), to: null },
  ];

  it('finds the incident around a time and treats a missing end as ongoing', () => {
    expect(annotationAt(annotations, T0 + 300)?.title).toBe('closed');
    expect(annotationAt(annotations, T0 + 20 * 60)).toBeNull();
    expect(annotationAt(annotations, T0 + 500 * 60)?.title).toBe('ongoing');
    expect(annotationAt(undefined, T0)).toBeNull();
  });
});

describe('scale helpers', () => {
  it('builds round ticks that enclose the data', () => {
    expect(niceTicks(0, 87, 2)).toEqual([0, 50, 100]);
    expect(niceTicks(12, 48, 2)).toEqual([0, 25, 50]);
    expect(niceTicks(0, 0, 2)).toEqual([0, 0.5, 1]);
    const ticks = niceTicks(0.2, 0.9, 4);
    expect(ticks[0]).toBeLessThanOrEqual(0.2);
    expect(ticks[ticks.length - 1]).toBeGreaterThanOrEqual(0.9);
    expect(ticks.length).toBeLessThanOrEqual(5);
  });

  it('quantizes values onto the six ramp steps', () => {
    expect(rampStep(0, 0, 60)).toBe(1);
    expect(rampStep(9.9, 0, 60)).toBe(1);
    expect(rampStep(10, 0, 60)).toBe(2);
    expect(rampStep(60, 0, 60)).toBe(6);
    expect(rampStep(500, 0, 60)).toBe(6);
    expect(rampStep(-5, 0, 60)).toBe(1);
    expect(rampStep(5, 5, 5)).toBe(3);
  });

  it('ignores nulls when it looks for the extent', () => {
    expect(extent([null, 3, undefined, -1, null])).toEqual([-1, 3]);
    expect(extent([null, null])).toBeNull();
  });
});
