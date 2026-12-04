import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { Button } from '../Button/Button';
import { Tooltip } from '../Tooltip/Tooltip';
import { Popover } from './Popover';

describe('Popover', () => {
  it('opens from its trigger and closes through the close function', async () => {
    const user = userEvent.setup();
    render(
      <Popover trigger={<Button>Columns</Button>} aria-label="Columns" width={240}>
        {(close) => (
          <>
            <p>Pick the columns to show.</p>
            <Button onPress={close}>Done</Button>
          </>
        )}
      </Popover>,
    );

    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Columns' }));
    const dialog = await screen.findByRole('dialog', { name: 'Columns' });
    expect(dialog).toHaveTextContent('Pick the columns to show.');

    await user.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    await user.click(screen.getByRole('button', { name: 'Columns' }));
    await screen.findByRole('dialog');
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
  });
});

describe('Tooltip', () => {
  it('shows on keyboard focus of a design system button', async () => {
    const user = userEvent.setup();
    render(
      <Tooltip content="Reload the table">
        <Button>Reload</Button>
      </Tooltip>,
    );
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument();
    await user.tab();
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Reload the table');
    expect(screen.getByRole('button', { name: 'Reload' })).toHaveAccessibleDescription(
      'Reload the table',
    );
    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('tooltip')).not.toBeInTheDocument());
  });

  it('shows on keyboard focus of a plain focusable element', async () => {
    const user = userEvent.setup();
    render(
      <Tooltip content="Median over 5 minutes">
        <span tabIndex={0} role="note">
          p50
        </span>
      </Tooltip>,
    );
    await user.tab();
    expect(await screen.findByRole('tooltip')).toHaveTextContent('Median over 5 minutes');
  });

  it('renders only the trigger without content', () => {
    render(
      <Tooltip content="">
        <Button>Plain</Button>
      </Tooltip>,
    );
    expect(screen.getByRole('button', { name: 'Plain' })).toBeInTheDocument();
  });
});
