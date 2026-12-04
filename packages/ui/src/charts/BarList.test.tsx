import { I18nProvider } from '@netpulse/i18n/react';
import { render, screen, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { BarList, type BarListItem } from './BarList';

const items: BarListItem[] = [
  { id: 'a', label: 'AS3320', value: 200, detail: 'Deutsche Telekom', href: '/networks/3320' },
  { id: 'b', label: 'AS1299', value: 50 },
  { id: 'c', label: 'AS174', value: 0 },
  { id: 'd', label: 'AS6939', value: null },
];

describe('BarList', () => {
  it('is a real list with one row per item', () => {
    render(<BarList aria-label="Latency by network" items={items} unit="ms" />);
    const list = screen.getByRole('list', { name: 'Latency by network' });
    expect(within(list).getAllByRole('listitem')).toHaveLength(4);
    expect(screen.getByRole('link', { name: 'AS3320' })).toHaveAttribute('href', '/networks/3320');
    expect(screen.getByText('Deutsche Telekom')).toBeInTheDocument();
  });

  it('writes "no data" for null and draws the hatch, not an empty bar', () => {
    render(<BarList aria-label="Latency by network" items={items} unit="ms" />);
    const rows = screen.getAllByRole('listitem');
    const missing = rows[3]!;
    expect(missing).toHaveAttribute('data-nodata', 'true');
    expect(within(missing).getByText('no data')).toBeInTheDocument();
    expect(missing.querySelector('.bar')).toBeNull();
    // A measured 0 is a number, not a gap.
    const zero = rows[2]!;
    expect(zero).not.toHaveAttribute('data-nodata');
    expect(zero).toHaveTextContent('0.0ms');
    expect(within(zero).queryByText('no data')).toBeNull();
  });

  it('scales the bars to the largest value or to max', () => {
    const { container, rerender } = render(<BarList aria-label="x" items={items} unit="ms" />);
    const widths = () => [...container.querySelectorAll<HTMLElement>('.bar')].map((bar) => bar.style.width);
    expect(widths()).toEqual(['100%', '25%']);
    rerender(<BarList aria-label="x" items={items} unit="ms" max={400} />);
    expect(widths()).toEqual(['50%', '12.5%']);
  });

  it('cuts the list at the limit and says how many more there are', () => {
    render(
      <I18nProvider locale="de">
        <BarList aria-label="Latenz nach Netz" items={items} limit={2} formatValue={(value) => `${value} Punkte`} />
      </I18nProvider>,
    );
    expect(screen.getAllByRole('listitem')).toHaveLength(2);
    expect(screen.getByText('2 weitere')).toBeInTheDocument();
    expect(screen.getByText('200 Punkte')).toBeInTheDocument();
  });
});
