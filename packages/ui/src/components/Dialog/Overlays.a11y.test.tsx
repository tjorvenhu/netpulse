import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeAll, describe, expect, it, vi } from 'vitest';

import { Button } from '../Button/Button';
import { CommandPalette } from '../CommandPalette/CommandPalette';
import { ConfirmDialog } from '../ConfirmDialog/ConfirmDialog';
import { Drawer } from '../Drawer/Drawer';
import { Input } from '../Input/Input';
import { Menu } from '../Menu/Menu';
import { Select } from '../Select/Select';
import { Dialog } from './Dialog';

beforeAll(() => {
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
});

async function violations(): Promise<string[]> {
  const results = await axe.run(document.body, {
    rules: { region: { enabled: false }, 'color-contrast': { enabled: false } },
  });
  return results.violations.map(
    (violation) => `${violation.id}: ${violation.nodes.map((node) => node.html).join(' | ')}`,
  );
}

describe('overlays', () => {
  it('an open dialog with an open select has no axe violations', async () => {
    const user = userEvent.setup();
    render(
      <Dialog
        isOpen
        title="Edit target"
        description="Changes apply to the next round."
        footer={<Button variant="primary">Save</Button>}
      >
        <Input label="Name" />
        <Select
          label="Protocol"
          items={[
            { id: 'icmp', label: 'ICMP' },
            { id: 'tcp', label: 'TCP', description: 'Port 443' },
          ]}
        />
      </Dialog>,
    );
    await screen.findByRole('dialog');
    expect(await violations()).toEqual([]);

    await user.click(screen.getByRole('button', { name: /Protocol/ }));
    await screen.findByRole('listbox');
    expect(await violations()).toEqual([]);
  });

  it('an open confirmation and an open drawer have no axe violations', async () => {
    const { unmount } = render(
      <ConfirmDialog
        isOpen
        onOpenChange={() => {}}
        title="Revoke node fra-03?"
        description="This cannot be undone."
        confirmLabel="Revoke"
        tone="danger"
        errorMessage="The controller did not answer."
        onConfirm={() => {}}
      />,
    );
    await screen.findByRole('alertdialog');
    expect(await violations()).toEqual([]);
    unmount();

    render(
      <Drawer isOpen onOpenChange={() => {}} title="Node fra-03" description="Frankfurt">
        <p>Details</p>
      </Drawer>,
    );
    await screen.findByRole('dialog');
    expect(await violations()).toEqual([]);
  });

  it('an open menu has no axe violations', async () => {
    const user = userEvent.setup();
    render(
      <Menu
        trigger={<Button>Actions</Button>}
        items={[
          { id: 'edit', label: 'Edit', kbd: 'E' },
          { id: 'docs', label: 'Documentation', href: '/docs', description: 'Opens the guide' },
          { type: 'separator', id: 'sep' },
          {
            type: 'section',
            id: 'danger',
            title: 'Danger',
            items: [{ id: 'revoke', label: 'Revoke', danger: true }],
          },
        ]}
      />,
    );
    await user.click(screen.getByRole('button', { name: 'Actions' }));
    await screen.findByRole('menu');
    expect(screen.getByRole('menuitem', { name: /Documentation/ })).toHaveAttribute('href', '/docs');
    expect(await violations()).toEqual([]);
  });

  it('the open command palette has no axe violations', async () => {
    render(
      <CommandPalette
        isOpen
        onOpenChange={() => {}}
        sections={[
          {
            id: 'pages',
            title: 'Pages',
            items: [
              { id: 'nodes', label: 'Nodes', detail: 'Operations' },
              { id: 'incidents', label: 'Incidents' },
            ],
          },
        ]}
      />,
    );
    await screen.findByPlaceholderText('Search or jump to');
    expect(await violations()).toEqual([]);
  });
});
