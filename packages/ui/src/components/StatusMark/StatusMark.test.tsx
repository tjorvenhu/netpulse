import { I18nProvider } from '@netpulse/i18n/react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { NodeStatusMark, StatusMark } from './StatusMark';
import { StatusText } from './StatusText';

const STATES = ['operational', 'degraded', 'outage', 'unknown', 'insufficient_data'] as const;

describe('StatusMark', () => {
  it('gives each of the five observed states its own shape', () => {
    const shapes = STATES.map((state) => {
      const { container, unmount } = render(<StatusMark state={state} />);
      const shape = container.querySelector('svg')?.getAttribute('data-shape');
      unmount();
      return shape;
    });
    expect(shapes).toEqual(['circle', 'triangle', 'diamond', 'ring', 'hatched']);
    expect(new Set(shapes).size).toBe(STATES.length);
  });

  it('is hidden from assistive technology unless it stands alone', () => {
    const { container, rerender } = render(<StatusMark state="outage" />);
    expect(container.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
    rerender(<StatusMark state="outage" label="outage" />);
    expect(screen.getByRole('img', { name: 'outage' })).toBeInTheDocument();
  });

  it('gives node statuses distinct shapes too', () => {
    const statuses = [
      'pending',
      'online',
      'degraded',
      'offline',
      'maintenance',
      'updating',
      'quarantined',
      'revoked',
      'retired',
    ] as const;
    const shapes = statuses.map((status) => {
      const { container, unmount } = render(<NodeStatusMark status={status} />);
      const shape = container.querySelector('svg')?.getAttribute('data-shape');
      unmount();
      return shape;
    });
    expect(new Set(shapes).size).toBe(statuses.length);
  });
});

describe('StatusText', () => {
  it('writes the fixed word next to the mark', () => {
    render(<StatusText state="insufficient_data" />);
    expect(screen.getByText('insufficient data')).toBeInTheDocument();
  });

  it('uses the German words in the German locale', () => {
    render(
      <I18nProvider locale="de">
        <StatusText state="degraded" />
        <StatusText state="insufficient_data" />
      </I18nProvider>,
    );
    expect(screen.getByText('eingeschränkt')).toBeInTheDocument();
    expect(screen.getByText('zu wenig Daten')).toBeInTheDocument();
  });
});
