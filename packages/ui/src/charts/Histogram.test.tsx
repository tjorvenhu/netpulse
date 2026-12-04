import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Histogram, type HistogramBin } from './Histogram';

const bins: HistogramBin[] = [
  { from: 0, to: 20, count: 4 },
  { from: 20, to: 40, count: 12 },
  { from: 40, to: 60, count: 0 },
  { from: 60, to: 80, count: 7 },
];

describe('Histogram', () => {
  it('draws one bar per bin', () => {
    const { container } = render(<Histogram aria-label="Latency distribution" bins={bins} unit="ms" />);
    expect(screen.getByRole('group', { name: 'Latency distribution' })).toBeInTheDocument();
    const bars = [...container.querySelectorAll('rect[data-bin]')];
    expect(bars).toHaveLength(bins.length);
    // An empty bin has no height. It is a measured 0, so it is still a bin.
    expect(bars[2]).toHaveAttribute('height', '0%');
    expect(bars[1]?.getAttribute('height')).not.toBe('0%');
  });

  it('names every bin with its range and count', () => {
    render(<Histogram aria-label="Latency distribution" bins={bins} unit="ms" />);
    expect(screen.getAllByRole('button')).toHaveLength(bins.length);
    expect(screen.getByRole('button', { name: '20 to 40 ms: 12' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '40 to 60 ms: 0' })).toBeInTheDocument();
  });

  it('shows range and count on focus and hover', () => {
    const { container } = render(<Histogram aria-label="Latency distribution" bins={bins} unit="ms" />);
    expect(container.querySelector('.tooltip')).toBeNull();
    const second = screen.getByRole('button', { name: '20 to 40 ms: 12' });
    fireEvent.focus(second);
    const tooltip = container.querySelector('.tooltip');
    expect(tooltip).toHaveTextContent('20 to 40 ms');
    expect(tooltip).toHaveTextContent('Count');
    expect(tooltip).toHaveTextContent('12');
    fireEvent.blur(second);
    expect(container.querySelector('.tooltip')).toBeNull();
    fireEvent.mouseEnter(screen.getByRole('button', { name: '60 to 80 ms: 7' }));
    expect(container.querySelector('.tooltip')).toHaveTextContent('60 to 80 ms');
  });

  it('is one tab stop and walks the bins with the arrow keys', () => {
    render(<Histogram aria-label="Latency distribution" bins={bins} unit="ms" />);
    const buttons = screen.getAllByRole('button');
    expect(buttons.map((button) => button.tabIndex)).toEqual([0, -1, -1, -1]);
    buttons[0]!.focus();
    fireEvent.keyDown(buttons[0]!, { key: 'ArrowRight' });
    expect(document.activeElement).toBe(buttons[1]);
    fireEvent.keyDown(buttons[1]!, { key: 'End' });
    expect(document.activeElement).toBe(buttons[3]);
    expect(screen.getAllByRole('button').map((button) => button.tabIndex)).toEqual([-1, -1, -1, 0]);
  });

  it('draws markers as rules with a label', () => {
    const { container } = render(
      <Histogram
        aria-label="Latency distribution"
        bins={bins}
        unit="ms"
        markers={[
          { value: 25, label: 'p50' },
          { value: 70, label: 'p95' },
        ]}
      />,
    );
    expect(container.querySelectorAll('line.markerRule')).toHaveLength(2);
    expect(screen.getByText('p50')).toHaveTextContent('p50: 25 ms');
  });

  it('says "no data" without bins', () => {
    const { container } = render(<Histogram aria-label="Latency distribution" bins={[]} />);
    expect(screen.getByText('no data')).toBeInTheDocument();
    expect(container.querySelectorAll('rect[data-bin]')).toHaveLength(0);
  });
});
