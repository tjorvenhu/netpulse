import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Checkbox } from './Checkbox';

describe('Checkbox', () => {
  it('toggles with the mouse and with Space', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Checkbox onChange={onChange}>Include IPv6</Checkbox>);

    const checkbox = screen.getByRole('checkbox', { name: 'Include IPv6' });
    expect(checkbox).not.toBeChecked();

    await user.click(screen.getByText('Include IPv6'));
    expect(checkbox).toBeChecked();
    expect(onChange).toHaveBeenLastCalledWith(true);

    await user.keyboard(' ');
    expect(checkbox).not.toBeChecked();
    expect(onChange).toHaveBeenLastCalledWith(false);
  });

  it('shows the indeterminate state and respects disabled', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <>
        <Checkbox aria-label="Select all" isIndeterminate onChange={onChange} />
        <Checkbox aria-label="Locked" isDisabled onChange={onChange} />
      </>,
    );

    const all = screen.getByRole('checkbox', { name: 'Select all' }) as HTMLInputElement;
    expect(all.indeterminate).toBe(true);

    const locked = screen.getByRole('checkbox', { name: 'Locked' });
    expect(locked).toBeDisabled();
    await user.click(locked);
    expect(onChange).not.toHaveBeenCalled();
  });
});
