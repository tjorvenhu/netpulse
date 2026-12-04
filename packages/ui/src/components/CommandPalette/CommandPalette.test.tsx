import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import {
  CommandPalette,
  useCommandPaletteShortcut,
  type CommandSection,
} from './CommandPalette';

function sections(onSelect: () => void): CommandSection[] {
  return [
    {
      id: 'pages',
      title: 'Pages',
      items: [
        { id: 'nodes', label: 'Nodes', href: '/nodes' },
        { id: 'incidents', label: 'Incidents', onSelect, keywords: ['outage'] },
      ],
    },
    {
      id: 'actions',
      title: 'Actions',
      items: [{ id: 'invite', label: 'Invite operator', detail: 'Settings' }],
    },
  ];
}

describe('CommandPalette', () => {
  it('filters while typing and runs the item on Enter', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();
    const onOpenChange = vi.fn();
    render(<CommandPalette isOpen onOpenChange={onOpenChange} sections={sections(onSelect)} />);

    const input = await screen.findByPlaceholderText('Search or jump to');
    await waitFor(() => expect(input).toHaveFocus());
    expect(screen.getAllByRole('menuitem')).toHaveLength(3);
    expect(screen.getByText('Pages')).toBeInTheDocument();

    await user.type(input, 'inc');
    await waitFor(() => expect(screen.getAllByRole('menuitem')).toHaveLength(1));
    expect(screen.getByRole('menuitem', { name: 'Incidents' })).toBeInTheDocument();
    expect(screen.queryByText('Actions')).not.toBeInTheDocument();

    await user.keyboard('{ArrowDown}{Enter}');
    await waitFor(() => expect(onSelect).toHaveBeenCalledTimes(1));
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it('finds items by keyword, navigates through onNavigate and shows the empty state', async () => {
    const user = userEvent.setup();
    const onNavigate = vi.fn();
    render(
      <CommandPalette
        isOpen
        onOpenChange={() => {}}
        sections={sections(() => {})}
        onNavigate={onNavigate}
      />,
    );
    const input = await screen.findByPlaceholderText('Search or jump to');

    await user.type(input, 'outage');
    expect(await screen.findByRole('menuitem', { name: 'Incidents' })).toBeInTheDocument();

    await user.clear(input);
    await user.type(input, 'zzz');
    expect(await screen.findByText('No result')).toBeInTheDocument();

    await user.clear(input);
    await user.type(input, 'nodes');
    await user.click(await screen.findByRole('menuitem', { name: 'Nodes' }));
    expect(onNavigate).toHaveBeenCalledWith('/nodes');
  });

  it('appends the sections of the search provider after the local ones', async () => {
    const user = userEvent.setup();
    const search = vi.fn(async (query: string): Promise<CommandSection[]> => [
      {
        id: 'networks',
        title: 'Networks',
        items: [{ id: 'as3320', label: `AS3320 ${query}`, detail: 'Deutsche Telekom' }],
      },
    ]);
    render(
      <CommandPalette isOpen onOpenChange={() => {}} sections={sections(() => {})} search={search} />,
    );
    const input = await screen.findByPlaceholderText('Search or jump to');

    await user.type(input, 'no');
    expect(await screen.findByText('Searching')).toBeInTheDocument();
    expect(await screen.findByRole('menuitem', { name: /AS3320 no/ })).toBeInTheDocument();
    expect(search).toHaveBeenCalledTimes(1);
    expect(search.mock.calls[0]?.[0]).toBe('no');

    const items = screen.getAllByRole('menuitem');
    expect(items[0]).toHaveTextContent('Nodes');
    expect(items[items.length - 1]).toHaveTextContent('AS3320 no');
    expect(screen.queryByText('Searching')).not.toBeInTheDocument();
  });
});

describe('useCommandPaletteShortcut', () => {
  it('binds Ctrl+K and Cmd+K', () => {
    const onOpen = vi.fn();
    function Probe() {
      useCommandPaletteShortcut(onOpen);
      return null;
    }
    const { unmount } = render(<Probe />);

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    fireEvent.keyDown(window, { key: 'K', metaKey: true });
    fireEvent.keyDown(window, { key: 'k' });
    expect(onOpen).toHaveBeenCalledTimes(2);

    unmount();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(onOpen).toHaveBeenCalledTimes(2);
  });
});
