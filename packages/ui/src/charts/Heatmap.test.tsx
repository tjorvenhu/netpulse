import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { Heatmap } from './Heatmap';

const rows = [
  { id: 'fra', label: 'Frankfurt' },
  { id: 'sin', label: 'Singapore' },
];
const columns = [
  { id: 'h0', label: '00:00' },
  { id: 'h1', label: '01:00' },
  { id: 'h2', label: '02:00' },
];
const cells = [
  [0, 30, 60],
  [null, 12, 59.9],
];

function cell(row: number, column: number): HTMLElement {
  const found = document.querySelector<HTMLElement>(`[data-cell="${row}:${column}"]`);
  if (!found) throw new Error(`no cell ${row}:${column}`);
  return found;
}

describe('Heatmap', () => {
  it('is a grid with headers and one cell per value', () => {
    render(<Heatmap aria-label="Latency by site and hour" rows={rows} columns={columns} cells={cells} unit="ms" />);
    expect(screen.getByRole('grid', { name: 'Latency by site and hour' })).toBeInTheDocument();
    expect(screen.getAllByRole('row')).toHaveLength(3);
    expect(screen.getAllByRole('gridcell')).toHaveLength(6);
    expect(screen.getAllByRole('rowheader').map((head) => head.textContent)).toEqual(['Frankfurt', 'Singapore']);
  });

  it('labels a null cell as no data and gives it the hatch, not a ramp step', () => {
    render(<Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} unit="ms" />);
    const missing = cell(1, 0);
    expect(missing).toHaveAttribute('aria-label', 'Singapore, 00:00: no data');
    expect(missing).toHaveAttribute('data-nodata', 'true');
    expect(missing).not.toHaveAttribute('data-step');
  });

  it('puts value cells on the six steps of the ramp, a measured 0 on the first', () => {
    render(<Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} unit="ms" />);
    expect(cell(0, 0)).toHaveAttribute('data-step', '1');
    expect(cell(0, 0)).not.toHaveAttribute('data-nodata');
    expect(cell(0, 1)).toHaveAttribute('data-step', '4');
    expect(cell(0, 2)).toHaveAttribute('data-step', '6');
    expect(cell(1, 1)).toHaveAttribute('data-step', '2');
    expect(cell(1, 2)).toHaveAttribute('data-step', '6');
    expect(cell(0, 1)).toHaveAttribute('aria-label', 'Frankfurt, 01:00: 30.0 ms');
  });

  it('honors a fixed scale', () => {
    render(<Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} min={0} max={120} />);
    expect(cell(0, 2)).toHaveAttribute('data-step', '4');
  });

  it('has one tab stop and moves with the arrow keys', () => {
    render(<Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} />);
    const grid = screen.getByRole('grid');
    expect(screen.getAllByRole('gridcell').filter((item) => item.tabIndex === 0)).toEqual([cell(0, 0)]);
    cell(0, 0).focus();
    fireEvent.keyDown(grid, { key: 'ArrowRight' });
    expect(document.activeElement).toBe(cell(0, 1));
    fireEvent.keyDown(grid, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(cell(1, 1));
    fireEvent.keyDown(grid, { key: 'End' });
    expect(document.activeElement).toBe(cell(1, 2));
    fireEvent.keyDown(grid, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(cell(1, 2));
    expect(screen.getAllByRole('gridcell').filter((item) => item.tabIndex === 0)).toEqual([cell(1, 2)]);
  });

  it('shows the value of the focused cell and prints values on request', () => {
    const { rerender } = render(
      <Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} unit="ms" />,
    );
    expect(cell(0, 1)).toHaveTextContent('');
    fireEvent.focus(cell(1, 0));
    expect(cell(1, 0).querySelector('.tooltip')).toHaveTextContent('Singapore, 00:00no data');
    fireEvent.blur(cell(1, 0));
    expect(cell(1, 0).querySelector('.tooltip')).toBeNull();
    rerender(
      <Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} unit="ms" showValues cellSize={40} />,
    );
    expect(cell(0, 1)).toHaveTextContent('30.0');
    // A null cell prints nothing. It never prints 0.
    expect(cell(1, 0).textContent).toBe('');
  });

  it('explains the ramp and the hatch in a legend', () => {
    const { container, rerender } = render(
      <Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} unit="ms" />,
    );
    const legend = container.querySelector('.legend');
    expect(legend).toHaveTextContent('0.0ms');
    expect(legend).toHaveTextContent('60.0ms');
    expect(legend).toHaveTextContent('no data');
    expect(legend?.querySelectorAll('.ramp [data-step]')).toHaveLength(6);
    rerender(<Heatmap aria-label="Latency" rows={rows} columns={columns} cells={cells} legend={false} />);
    expect(container.querySelector('.legend')).toBeNull();
  });
});
