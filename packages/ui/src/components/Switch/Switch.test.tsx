import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Switch } from './Switch';

describe('Switch', () => {
  it('toggles with the mouse and with Space', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <Switch onChange={onChange} description="Pauses all measurements of this node.">
        Maintenance
      </Switch>,
    );

    const control = screen.getByRole('switch', { name: 'Maintenance' });
    expect(control).not.toBeChecked();
    expect(control).toHaveAccessibleDescription('Pauses all measurements of this node.');

    await user.click(screen.getByText('Maintenance'));
    expect(control).toBeChecked();
    expect(onChange).toHaveBeenLastCalledWith(true);

    await user.keyboard(' ');
    expect(control).not.toBeChecked();
    expect(onChange).toHaveBeenLastCalledWith(false);
  });

  it('follows a controlled value', () => {
    const { rerender } = render(<Switch aria-label="Alerts" isSelected={false} />);
    expect(screen.getByRole('switch', { name: 'Alerts' })).not.toBeChecked();
    rerender(<Switch aria-label="Alerts" isSelected />);
    expect(screen.getByRole('switch', { name: 'Alerts' })).toBeChecked();
  });
});
