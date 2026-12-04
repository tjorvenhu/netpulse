import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { ErrorState } from './ErrorState';

const problem = (code: string, status: number, detail: string) => ({
  type: `urn:netpulse:problem:${code}`,
  title: 'Problem',
  status,
  code,
  detail,
});

describe('ErrorState', () => {
  it('explains a rate limit from the dictionary, not with the English sentence of the server', () => {
    render(
      <ErrorState problem={problem('rate_limited', 429, 'Rate limit exceeded. Retry later.')} />,
    );
    expect(screen.getByText('Too many requests. Wait a moment and try again.')).toBeInTheDocument();
    expect(screen.queryByText('Rate limit exceeded. Retry later.')).not.toBeInTheDocument();
  });

  it('shows the detail of the server for other problems', () => {
    render(<ErrorState problem={problem('unavailable', 503, 'ClickHouse is not reachable.')} />);
    expect(screen.getByText('ClickHouse is not reachable.')).toBeInTheDocument();
  });
});
