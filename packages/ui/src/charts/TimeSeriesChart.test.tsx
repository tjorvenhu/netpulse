import type { Series, TimeseriesResponse } from '@netpulse/api-client/types';
import { I18nProvider } from '@netpulse/i18n/react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';

import { TimeSeriesChart } from './TimeSeriesChart';

// jsdom has no canvas and no Path2D. uPlot only needs the calls to exist: every member of the
// fake context that is not listed here is a function that does nothing.
function fakeContext(): CanvasRenderingContext2D {
  const members: Record<string | symbol, unknown> = {
    measureText: () => ({ width: 10 }),
    createLinearGradient: () => ({ addColorStop: () => undefined }),
  };
  return new Proxy(members, {
    get: (target, key) => (key in target ? target[key] : () => undefined),
    set: (target, key, value) => {
      target[key] = value;
      return true;
    },
  }) as unknown as CanvasRenderingContext2D;
}

class Path2DStub {
  moveTo(): void {}
  lineTo(): void {}
  rect(): void {}
  arc(): void {}
  closePath(): void {}
  bezierCurveTo(): void {}
  quadraticCurveTo(): void {}
}

beforeAll(() => {
  vi.stubGlobal('Path2D', Path2DStub);
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockImplementation(
    (() => fakeContext()) as unknown as HTMLCanvasElement['getContext'],
  );
});

afterAll(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const T0 = Date.parse('2026-12-03T14:00:00Z');

function points(values: (number | null)[]): Series['points'] {
  return values.map((v, i) => ({ t: new Date(T0 + i * 60_000).toISOString(), v }));
}

const latency: Series = { key: 'latency', label: 'Latency', unit: 'ms', points: points([12, 13, null, 14]) };
const loss: Series = { key: 'drops', label: 'Loss', unit: 'percent', points: points([null, null, null, null]) };
const queries: Series = { key: 'queries', label: 'Queries', unit: 'count', points: points([5, 6, 7, 8]) };

const annotations: TimeseriesResponse['annotations'] = [
  {
    incident_id: '0190',
    public_id: 'NP-2026-0001',
    title: 'Resolver outage',
    severity: 'major',
    from: new Date(T0 + 60_000).toISOString(),
    to: null,
  },
];

async function plotCreated(container: HTMLElement): Promise<void> {
  await waitFor(() => expect(container.querySelector('.uplot')).not.toBeNull());
}

describe('TimeSeriesChart', () => {
  it('renders the frame and a skeleton before the plot exists, then mounts uPlot', async () => {
    const { container, unmount } = render(
      <TimeSeriesChart
        aria-label="Latency and loss"
        series={[latency, loss]}
        annotations={annotations}
        showNoDataBand
        title="Resolution time"
        demo
      />,
    );
    expect(screen.getByRole('img', { name: 'Latency and loss' })).toBeInTheDocument();
    expect(container.querySelector('.skeleton')).not.toBeNull();
    expect(container.querySelector('.uplot')).toBeNull();
    expect(screen.getByText('Resolution time')).toBeInTheDocument();
    expect(container.querySelector('[data-demo="true"]')).not.toBeNull();

    await plotCreated(container);
    await waitFor(() => expect(container.querySelector('.skeleton')).toBeNull());
    expect(container.querySelectorAll('.uplot')).toHaveLength(1);

    unmount();
    expect(document.querySelector('.uplot')).toBeNull();
  });

  it('lists every series as a legend button and toggles it', async () => {
    const { container } = render(<TimeSeriesChart aria-label="Latency and loss" series={[latency, loss]} />);
    const legend = screen.getByRole('list', { name: 'Legend' });
    expect(legend.querySelectorAll('button')).toHaveLength(2);
    const button = screen.getByRole('button', { name: /Latency/ });
    expect(button).toHaveAttribute('aria-pressed', 'true');

    await plotCreated(container);
    fireEvent.click(button);
    expect(button).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(button);
    expect(button).toHaveAttribute('aria-pressed', 'true');
  });

  it('has no legend for a single series unless asked', () => {
    const { rerender } = render(<TimeSeriesChart aria-label="Latency" series={[latency]} />);
    expect(screen.queryByRole('list', { name: 'Legend' })).toBeNull();
    rerender(<TimeSeriesChart aria-label="Latency" series={[latency]} legend />);
    expect(screen.getByRole('list', { name: 'Legend' })).toBeInTheDocument();
  });

  it('describes the chart in a hidden summary: series, range and last values', () => {
    render(<TimeSeriesChart aria-label="Latency and loss" series={[latency, loss]} />);
    const plot = screen.getByRole('img', { name: 'Latency and loss' });
    const summary = document.getElementById(plot.getAttribute('aria-describedby') ?? '');
    expect(summary).toHaveClass('np-visually-hidden');
    expect(summary).toHaveTextContent('2 series, 4 points, from 2026-12-03 14:00 UTC to 2026-12-03 14:03 UTC');
    expect(summary).toHaveTextContent('Latency: last value 14.0 ms');
    expect(summary).toHaveTextContent('Loss: no data');
  });

  it('draws at most two units and says so for a third', () => {
    render(<TimeSeriesChart aria-label="Three units" series={[latency, loss, queries]} />);
    const third = screen.getByRole('button', { name: /Queries/ });
    expect(third).toBeDisabled();
    expect(third).toHaveAttribute('title', 'Not drawn. A chart shows at most two units.');
    expect(screen.getByRole('button', { name: /Loss/ })).toBeEnabled();
  });

  it('offers UTC and local time, UTC first, and reports the choice', () => {
    const onTimeZoneChange = vi.fn();
    render(<TimeSeriesChart aria-label="Latency" series={[latency]} onTimeZoneChange={onTimeZoneChange} />);
    const utc = screen.getByRole('button', { name: 'UTC' });
    const local = screen.getByRole('button', { name: 'Local' });
    expect(utc).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(local);
    expect(onTimeZoneChange).toHaveBeenCalledWith('local');
    expect(local).toHaveAttribute('aria-pressed', 'true');
    expect(utc).toHaveAttribute('aria-pressed', 'false');
  });

  it('names a series the API knows in the language of the page and keeps the label of any other', () => {
    const p50: Series = { key: 'p50', label: 'Median latency', unit: 'ms', points: points([12, 13, 14, 15]) };
    render(
      <I18nProvider locale="de">
        <TimeSeriesChart aria-label="Latenz" series={[p50, queries]} />
      </I18nProvider>,
    );
    const summary = document.getElementById(screen.getByRole('img', { name: 'Latenz' }).getAttribute('aria-describedby') ?? '');
    expect(summary).toHaveTextContent('Latenz (Median)');
    expect(summary).toHaveTextContent('Queries');
  });

  it('says "no data" when no series holds a value', async () => {
    const { container } = render(
      <I18nProvider locale="de">
        <TimeSeriesChart aria-label="Verlust" series={[loss]} showTimeZoneToggle={false} />
      </I18nProvider>,
    );
    await plotCreated(container);
    await waitFor(() => expect(container.querySelector('.empty')).toHaveTextContent('Keine Daten in diesem Zeitraum'));
  });

  it('accepts new data and new series without a new mount crashing', async () => {
    const { container, rerender } = render(<TimeSeriesChart aria-label="Latency" series={[latency]} />);
    await plotCreated(container);
    const longer: Series = { ...latency, points: points([12, 13, null, 14, 15]) };
    rerender(<TimeSeriesChart aria-label="Latency" series={[longer]} loading />);
    expect(container.querySelector('.mount')).toHaveAttribute('data-stale');
    rerender(<TimeSeriesChart aria-label="Latency" series={[longer, queries]} />);
    await waitFor(() => expect(screen.getAllByRole('button', { name: /Latency|Queries/ })).toHaveLength(2));
    await plotCreated(container);
  });
});
