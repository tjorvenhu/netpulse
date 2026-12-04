import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Sparkline, sparklineGeometry } from './Sparkline';

function vertices(d: string): number {
  return d.match(/[ML]/g)?.length ?? 0;
}

describe('Sparkline', () => {
  it('splits the line at every null', () => {
    const { container } = render(<Sparkline points={[1, 2, null, 3, 4, 5, null, null, 6, 7]} />);
    const segments = [...container.querySelectorAll('path[data-segment]')];
    expect(segments).toHaveLength(3);
    expect(segments.map((segment) => vertices(segment.getAttribute('d') ?? ''))).toEqual([2, 3, 2]);
  });

  it('draws no segment through a null', () => {
    const values = [4, null, 8, 6, null, 2, 1];
    const width = 70;
    const geometry = sparklineGeometry(values, width, 24);
    // Evenly spaced: the x of index i. No path may reach across the x of a null.
    const xOf = (i: number) => 2 + (i / (values.length - 1)) * (width - 4);
    const nullXs = values.flatMap((value, i) => (value === null ? [xOf(i)] : []));
    for (const d of geometry.paths) {
      const xs = [...d.matchAll(/[ML](-?[\d.]+) /g)].map((match) => Number(match[1]));
      const from = Math.min(...xs);
      const to = Math.max(...xs);
      for (const x of nullXs) expect(x > from && x < to).toBe(false);
    }
    expect(geometry.paths).toHaveLength(2);
    // The value between two nulls has no neighbor. It is a dot, not a line.
    expect(geometry.dots).toHaveLength(1);
    expect(geometry.dots[0]?.x).toBeCloseTo(xOf(0), 1);
  });

  it('draws a value without neighbors as a dot', () => {
    const { container } = render(<Sparkline points={[null, 5, null, 1, 2]} />);
    expect(container.querySelectorAll('circle[data-point="isolated"]')).toHaveLength(1);
    expect(container.querySelectorAll('path[data-segment]')).toHaveLength(1);
  });

  it('never treats null as 0', () => {
    const geometry = sparklineGeometry([10, null, 10], 96, 24, 0, 20);
    expect(geometry.paths).toHaveLength(0);
    expect(geometry.dots.map((dot) => dot.y)).toEqual([12, 12]);
  });

  it('accepts points with a time and places them by time', () => {
    const points = [
      { t: '2026-12-03T14:00:00Z', v: 1 },
      { t: '2026-12-03T14:01:00Z', v: 2 },
      { t: '2026-12-03T14:10:00Z', v: 3 },
    ];
    const geometry = sparklineGeometry(points, 104, 24);
    expect(geometry.paths).toHaveLength(1);
    expect(geometry.paths[0]).toMatch(/^M2 22 L12 12 L102 2$/);
  });

  it('shows the hatch when there is no value at all', () => {
    const { container } = render(<Sparkline points={[null, null]} />);
    expect(container.querySelector('svg')).toHaveAttribute('data-nodata', 'true');
    expect(container.querySelectorAll('path[data-segment]')).toHaveLength(0);
  });

  it('is decoration without a label and an image with one', () => {
    const { container, rerender } = render(<Sparkline points={[1, 2, 3]} />);
    expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
    rerender(<Sparkline points={[1, 2, 3]} aria-label="Latency, last 24 hours" showLast tone="warn" />);
    expect(screen.getByRole('img', { name: 'Latency, last 24 hours' })).toBeInTheDocument();
    expect(container.querySelectorAll('circle[data-point="last"]')).toHaveLength(1);
    rerender(<Sparkline points={[1, 2, null]} showLast />);
    expect(container.querySelectorAll('circle[data-point="last"]')).toHaveLength(0);
  });
});
