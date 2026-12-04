import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { PercentileBand, percentileGeometry, type PercentilePoint } from './PercentileBand';

const T0 = Date.parse('2026-12-03T14:00:00Z');

function point(minute: number, p5: number | null, p50: number | null, p95: number | null): PercentilePoint {
  return { t: new Date(T0 + minute * 60_000).toISOString(), p5, p50, p95 };
}

const points = [
  point(0, 10, 20, 40),
  point(1, 11, 21, 42),
  point(2, null, null, null),
  point(3, 12, 22, 44),
  point(4, 12, 23, 45),
  point(5, 13, 24, 48),
];

describe('PercentileBand', () => {
  it('breaks band and median where the values are null', () => {
    const geometry = percentileGeometry(points);
    expect(geometry.bands).toHaveLength(2);
    expect(geometry.medians).toHaveLength(2);
    expect(geometry.medians.map((d) => d.match(/[ML]/g)?.length)).toEqual([2, 3]);
    expect(geometry.dots).toHaveLength(0);
  });

  it('draws a lone point as a dot and a stem, never as a line to a neighbor', () => {
    const geometry = percentileGeometry([
      point(0, 10, 20, 40),
      point(1, null, null, null),
      point(2, 12, 22, 44),
      point(3, null, null, null),
    ]);
    expect(geometry.medians).toHaveLength(0);
    expect(geometry.bands).toHaveLength(0);
    expect(geometry.dots).toHaveLength(2);
    expect(geometry.stems).toHaveLength(2);
  });

  it('renders the figure with legend, axes and a hidden summary', () => {
    const { container } = render(<PercentileBand aria-label="Latency spread" points={points} unit="ms" />);
    const plot = screen.getByRole('img', { name: 'Latency spread' });
    const summary = document.getElementById(plot.getAttribute('aria-describedby') ?? '');
    expect(summary).toHaveTextContent('6 points, from 2026-12-03 14:00 UTC to 2026-12-03 14:05 UTC');
    expect(summary).toHaveTextContent('Last median: 24.0 ms');
    expect(screen.getByText('Median')).toBeInTheDocument();
    expect(screen.getByText('p5 to p95')).toBeInTheDocument();
    expect(container.querySelectorAll('path[data-band]')).toHaveLength(2);
    expect(container.querySelectorAll('path[data-median]')).toHaveLength(2);
    expect(container.querySelectorAll('.yTick')).toHaveLength(3);
    const xTicks = container.querySelectorAll('.xTick');
    expect(xTicks.length).toBeGreaterThanOrEqual(3);
    expect(xTicks.length).toBeLessThanOrEqual(5);
  });

  it('reads the values at a time with the arrow keys and says "no data" for a gap', () => {
    const { container } = render(<PercentileBand aria-label="Latency spread" points={points} unit="ms" />);
    const plot = screen.getByRole('img', { name: 'Latency spread' });
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    expect(container.querySelector('.tooltip')).toHaveTextContent('2026-12-03 14:00 UTC');
    expect(container.querySelector('.tooltip')).toHaveTextContent('Median20.0ms');
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    expect(container.querySelector('.tooltip')).toHaveTextContent('Medianno data');
    expect(container.querySelector('[aria-live="polite"]')).toHaveTextContent('Median: no data');
    fireEvent.blur(plot);
    expect(container.querySelector('.tooltip')).toBeNull();
  });

  it('says so when there is no data at all', () => {
    render(<PercentileBand aria-label="Latency spread" points={[point(0, null, null, null)]} unit="ms" />);
    expect(screen.getByText('No data in this range')).toBeInTheDocument();
  });
});
