import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Button } from '../Button/Button';
import { Menu, type MenuEntry } from './Menu';

describe('Menu', () => {
  it('opens and activates an item with the keyboard', async () => {
    const user = userEvent.setup();
    const onAction = vi.fn();
    const onRestart = vi.fn();
    const items: MenuEntry[] = [
      { id: 'edit', label: 'Edit' },
      { id: 'restart', label: 'Restart agent', kbd: 'Ctrl R', onAction: onRestart },
      { type: 'separator', id: 'sep' },
      { id: 'revoke', label: 'Revoke', danger: true },
    ];
    render(<Menu trigger={<Button>Actions</Button>} items={items} onAction={onAction} />);

    await user.tab();
    await user.keyboard('{Enter}');
    const menu = await screen.findByRole('menu');
    expect(menu).toBeInTheDocument();
    expect(screen.getAllByRole('menuitem')).toHaveLength(3);
    await waitFor(() => expect(screen.getByRole('menuitem', { name: 'Edit' })).toHaveFocus());

    await user.keyboard('{ArrowDown}{Enter}');
    expect(onRestart).toHaveBeenCalledTimes(1);
    expect(onAction).toHaveBeenCalledWith('restart');
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument());
  });

  it('reports the selection of a single-select menu', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    render(
      <Menu
        trigger={<Button>Density</Button>}
        aria-label="Density"
        selectionMode="single"
        selectedKeys={['normal']}
        onSelectionChange={onSelectionChange}
        items={[
          {
            type: 'section',
            id: 'density',
            title: 'Row height',
            items: [
              { id: 'normal', label: 'Normal' },
              { id: 'dense', label: 'Dense' },
            ],
          },
        ]}
      />,
    );

    await user.click(screen.getByRole('button', { name: 'Density' }));
    await screen.findByRole('menu');
    expect(screen.getByRole('menuitemradio', { name: 'Normal' })).toHaveAttribute(
      'aria-checked',
      'true',
    );
    await user.click(screen.getByRole('menuitemradio', { name: 'Dense' }));
    expect(onSelectionChange).toHaveBeenCalledWith(['dense']);
  });
});
