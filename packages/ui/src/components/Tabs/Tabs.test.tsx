import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Tabs, type TabItem } from './Tabs';

type Key = 'overview' | 'results' | 'audit';

const ITEMS: TabItem<Key>[] = [
  { id: 'overview', label: 'Overview' },
  { id: 'results', label: 'Results', count: 1280 },
  { id: 'audit', label: 'Audit log' },
];

describe('Tabs', () => {
  it('moves between tabs with the arrow keys and shows the panel', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    render(
      <Tabs aria-label="Node details" items={ITEMS} onSelectionChange={onSelectionChange}>
        {(key) => <p>Panel {key}</p>}
      </Tabs>,
    );

    const tabs = screen.getAllByRole('tab');
    expect(tabs).toHaveLength(3);
    expect(tabs[0]).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tabpanel')).toHaveTextContent('Panel overview');
    expect(tabs[1]).toHaveTextContent('1,280');

    await user.tab();
    expect(tabs[0]).toHaveFocus();
    await user.keyboard('{ArrowRight}');
    expect(tabs[1]).toHaveFocus();
    expect(tabs[1]).toHaveAttribute('aria-selected', 'true');
    expect(onSelectionChange).toHaveBeenLastCalledWith('results');
    expect(screen.getByRole('tabpanel')).toHaveTextContent('Panel results');

    await user.keyboard('{ArrowLeft}{ArrowLeft}');
    expect(tabs[2]).toHaveAttribute('aria-selected', 'true');
    expect(screen.getByRole('tabpanel')).toHaveTextContent('Panel audit');
  });

  it('renders route tabs as links', () => {
    render(
      <Tabs
        aria-label="Sections"
        selectedKey="b"
        items={[
          { id: 'a', label: 'Nodes', href: '/nodes' },
          { id: 'b', label: 'Networks', href: '/networks' },
        ]}
      />,
    );
    const tabs = screen.getAllByRole('tab');
    expect(tabs[0]).toHaveAttribute('href', '/nodes');
    expect(tabs[1]).toHaveAttribute('aria-selected', 'true');
    expect(screen.queryByRole('tabpanel')).not.toBeInTheDocument();
  });
});
