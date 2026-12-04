import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { FilterBar, type FilterBarProps, type FilterDefinition } from './FilterBar';

const filters: FilterDefinition[] = [
  {
    id: 'status',
    label: 'Status',
    options: [
      { id: 'online', label: 'online' },
      { id: 'degraded', label: 'degraded' },
      { id: 'outage', label: 'outage' },
    ],
  },
  {
    id: 'region',
    label: 'Region',
    options: [
      { id: 'eu', label: 'Europe' },
      { id: 'na', label: 'North America' },
    ],
  },
  {
    id: 'kind',
    label: 'Kind',
    multiple: false,
    options: [
      { id: 'probe', label: 'Probe' },
      { id: 'anchor', label: 'Anchor' },
    ],
  },
];

/** Keeps the value like a page would, and reports every change. */
function Harness({
  initial = {},
  initialSearch,
  onChange,
  onSearchChange,
}: {
  initial?: Record<string, string[]>;
  initialSearch?: string;
  onChange?: FilterBarProps['onChange'];
  onSearchChange?: (query: string) => void;
}) {
  const [value, setValue] = useState(initial);
  const [search, setSearch] = useState(initialSearch ?? '');
  return (
    <FilterBar
      filters={filters}
      value={value}
      onChange={(next) => {
        setValue(next);
        onChange?.(next);
      }}
      {...(initialSearch !== undefined
        ? {
            search,
            onSearchChange: (query: string) => {
              setSearch(query);
              onSearchChange?.(query);
            },
          }
        : {})}
    />
  );
}

afterEach(() => {
  vi.useRealTimers();
});

describe('FilterBar chips', () => {
  it('shows one chip per active filter with its values', () => {
    render(<Harness initial={{ status: ['online', 'degraded'], region: [] }} />);
    const group = screen.getByRole('group', { name: 'Active filters' });
    expect(within(group).getByRole('button', { name: 'Status: online, degraded' })).toBeInTheDocument();
    expect(within(group).queryByRole('button', { name: /Region/ })).not.toBeInTheDocument();
  });

  it('shortens long value lists', () => {
    render(<Harness initial={{ status: ['online', 'degraded', 'outage'] }} />);
    expect(screen.getByRole('button', { name: 'Status: online, degraded +1' })).toBeInTheDocument();
  });

  it('removes a filter with its labeled button and keeps the others', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Harness initial={{ status: ['online'], region: ['eu'] }} onChange={onChange} />);

    await user.click(screen.getByRole('button', { name: 'Remove filter Status' }));
    expect(onChange).toHaveBeenCalledWith({ region: ['eu'] });
    expect(screen.queryByRole('button', { name: /^Status:/ })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Region: Europe' })).toBeInTheDocument();
  });

  it('edits the values of a chip in a menu with multiple selection', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Harness initial={{ status: ['online'] }} onChange={onChange} />);

    await user.click(screen.getByRole('button', { name: 'Status: online' }));
    const menu = await screen.findByRole('menu');
    expect(within(menu).getByRole('menuitemcheckbox', { name: 'online' })).toBeChecked();

    await user.click(within(menu).getByRole('menuitemcheckbox', { name: 'outage' }));
    expect(onChange).toHaveBeenLastCalledWith({ status: ['online', 'outage'] });

    // The menu stays open for more values. Taking the last one away removes the filter.
    await user.click(within(menu).getByRole('menuitemcheckbox', { name: 'online' }));
    await user.click(within(menu).getByRole('menuitemcheckbox', { name: 'outage' }));
    expect(onChange).toHaveBeenLastCalledWith({});
  });

  it('offers one value for a single-value filter', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Harness initial={{ kind: ['probe'] }} onChange={onChange} />);

    await user.click(screen.getByRole('button', { name: 'Kind: Probe' }));
    await user.click(await screen.findByRole('menuitemradio', { name: 'Anchor' }));
    expect(onChange).toHaveBeenLastCalledWith({ kind: ['anchor'] });
  });
});

describe('FilterBar add and clear', () => {
  it('adds a filter by picking one of its values', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Harness initial={{ status: ['online'] }} onChange={onChange} />);

    await user.click(screen.getByRole('button', { name: 'Add filter' }));
    const menu = await screen.findByRole('menu', { name: 'Add filter' });
    // Active filters are not offered again.
    expect(within(menu).queryByRole('menuitem', { name: 'degraded' })).not.toBeInTheDocument();

    await user.click(within(menu).getByRole('menuitem', { name: 'North America' }));
    expect(onChange).toHaveBeenCalledWith({ status: ['online'], region: ['na'] });
    expect(await screen.findByRole('button', { name: 'Region: North America' })).toBeInTheDocument();
  });

  it('adds a filter with the keyboard alone', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Harness onChange={onChange} />);

    screen.getByRole('button', { name: 'Add filter' }).focus();
    await user.keyboard('{Enter}');
    await screen.findByRole('menu', { name: 'Add filter' });
    await user.keyboard('{ArrowDown}{Enter}');
    expect(onChange).toHaveBeenCalledWith({ status: ['degraded'] });
  });

  it('hides "Add filter" when every filter is active and "Clear all" when none is', () => {
    const { rerender } = render(
      <FilterBar
        filters={filters}
        value={{ status: ['online'], region: ['eu'], kind: ['probe'] }}
        onChange={() => {}}
      />,
    );
    expect(screen.queryByRole('button', { name: 'Add filter' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Clear all' })).toBeInTheDocument();

    rerender(<FilterBar filters={filters} value={{}} onChange={() => {}} />);
    expect(screen.getByRole('button', { name: 'Add filter' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Clear all' })).not.toBeInTheDocument();
  });

  it('clears filters and search together', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    const onSearchChange = vi.fn();
    render(
      <Harness
        initial={{ status: ['online'] }}
        initialSearch="fra"
        onChange={onChange}
        onSearchChange={onSearchChange}
      />,
    );
    expect(screen.getByRole('searchbox', { name: 'Search' })).toHaveValue('fra');

    await user.click(screen.getByRole('button', { name: 'Clear all' }));
    expect(onChange).toHaveBeenCalledWith({});
    expect(onSearchChange).toHaveBeenCalledWith('');
    expect(screen.getByRole('searchbox', { name: 'Search' })).toHaveValue('');
    expect(screen.queryByRole('button', { name: 'Clear all' })).not.toBeInTheDocument();
  });

  it('renders extra controls at the end', () => {
    render(
      <FilterBar filters={filters} value={{}} onChange={() => {}}>
        <button type="button">Last 24 hours</button>
      </FilterBar>,
    );
    expect(screen.getByRole('button', { name: 'Last 24 hours' })).toBeInTheDocument();
  });
});

describe('FilterBar search', () => {
  it('shows no search field without onSearchChange', () => {
    render(<FilterBar filters={filters} value={{}} onChange={() => {}} />);
    expect(screen.queryByRole('searchbox')).not.toBeInTheDocument();
  });

  it('reports the query 250 ms after the last key', () => {
    vi.useFakeTimers();
    const onSearchChange = vi.fn();
    render(<Harness initialSearch="" onSearchChange={onSearchChange} />);
    const field = screen.getByRole('searchbox', { name: 'Search' });

    fireEvent.change(field, { target: { value: 'f' } });
    act(() => {
      vi.advanceTimersByTime(200);
    });
    fireEvent.change(field, { target: { value: 'fra' } });
    expect(field).toHaveValue('fra');
    expect(onSearchChange).not.toHaveBeenCalled();

    act(() => {
      vi.advanceTimersByTime(249);
    });
    expect(onSearchChange).not.toHaveBeenCalled();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(onSearchChange).toHaveBeenCalledTimes(1);
    expect(onSearchChange).toHaveBeenCalledWith('fra');
  });

  it('reports at once on Enter', () => {
    vi.useFakeTimers();
    const onSearchChange = vi.fn();
    render(<Harness initialSearch="" onSearchChange={onSearchChange} />);
    const field = screen.getByRole('searchbox');

    fireEvent.change(field, { target: { value: 'ams' } });
    fireEvent.keyDown(field, { key: 'Enter' });
    expect(onSearchChange).toHaveBeenCalledTimes(1);
    expect(onSearchChange).toHaveBeenCalledWith('ams');

    act(() => {
      vi.advanceTimersByTime(1000);
    });
    expect(onSearchChange).toHaveBeenCalledTimes(1);
  });

  it('keeps what was typed while a slow parent answers with an older query', () => {
    vi.useFakeTimers();
    const onSearchChange = vi.fn();
    const { rerender } = render(
      <FilterBar filters={filters} value={{}} onChange={() => {}} search="" onSearchChange={onSearchChange} />,
    );
    const field = screen.getByRole('searchbox');
    const type = (text: string) => fireEvent.change(field, { target: { value: text } });

    type('f');
    act(() => {
      vi.advanceTimersByTime(250);
    });
    expect(onSearchChange).toHaveBeenLastCalledWith('f');

    // The user types on. Only now the parent delivers the first query.
    type('fra');
    rerender(
      <FilterBar filters={filters} value={{}} onChange={() => {}} search="f" onSearchChange={onSearchChange} />,
    );
    expect(field).toHaveValue('fra');

    act(() => {
      vi.advanceTimersByTime(250);
    });
    expect(onSearchChange).toHaveBeenLastCalledWith('fra');

    // A value the field never sent is a change from outside and replaces the text.
    rerender(
      <FilterBar filters={filters} value={{}} onChange={() => {}} search="" onSearchChange={onSearchChange} />,
    );
    expect(field).toHaveValue('');
  });
});
