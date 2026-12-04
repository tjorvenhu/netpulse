import { describe, expect, it } from 'vitest';

import { MAX_FRAMES, SNAPSHOT_MS, replayFrames, replayPhase, windowStart } from './replay';

const NOW = Date.parse('2026-12-04T12:00:00Z');

describe('replayFrames', () => {
  const cases: { name: string; start: string; end: string | null; first: string; count: number }[] = [
    {
      name: 'short resolved incident: five-minute steps, one before the start',
      start: '2026-12-04T10:02:00Z',
      end: '2026-12-04T10:20:00Z',
      first: '2026-12-04T09:55:00.000Z',
      count: 6,
    },
    {
      name: 'open incident runs to now',
      start: '2026-12-04T11:30:00Z',
      end: null,
      first: '2026-12-04T11:25:00.000Z',
      count: 8,
    },
    {
      name: 'long incident gets longer steps',
      start: '2026-12-01T00:00:00Z',
      end: '2026-12-03T00:00:00Z',
      first: '2026-11-30T21:45:00.000Z',
      count: 23,
    },
  ];

  for (const c of cases) {
    it(c.name, () => {
      const frames = replayFrames(c.start, c.end, NOW);
      expect(frames[0]).toBe(c.first);
      expect(frames).toHaveLength(c.count);
      expect(frames.length).toBeLessThanOrEqual(MAX_FRAMES);
      for (const frame of frames) {
        expect(Date.parse(frame) % SNAPSHOT_MS).toBe(0);
        expect(Date.parse(frame)).toBeLessThanOrEqual(NOW);
      }
    });
  }

  it('returns nothing for an unreadable time', () => {
    expect(replayFrames('not a time', null, NOW)).toEqual([]);
  });
});

describe('replayPhase', () => {
  const start = '2026-12-04T10:00:00Z';
  const end = '2026-12-04T11:00:00Z';
  it.each([
    ['2026-12-04T09:55:00Z', end, 'before'],
    ['2026-12-04T10:00:00Z', end, 'during'],
    ['2026-12-04T11:00:00Z', end, 'after'],
    ['2026-12-04T13:00:00Z', null, 'during'],
  ] as const)('%s', (at, resolved, phase) => {
    expect(replayPhase(at, start, resolved)).toBe(phase);
  });
});

describe('windowStart', () => {
  it('floors to a snapshot', () => {
    expect(windowStart(Date.parse('2026-12-04T12:03:30Z'), 3_600_000)).toBe('2026-12-04T11:00:00.000Z');
  });
});
