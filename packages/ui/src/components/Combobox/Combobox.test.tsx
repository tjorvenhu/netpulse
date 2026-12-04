import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import type { SelectItem } from '../Select/Option';
import { Combobox } from './Combobox';

const NETWORKS: SelectItem[] = [
  { id: 'as3320', label: 'AS3320 Deutsche Telekom' },
  { id: 'as6830', label: 'AS6830 Liberty Global' },
  { id: 'as13335', label: 'AS13335 Cloudflare' },
];

describe('Combobox', () => {
  it('filters local items by the typed text and selects with Enter', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    render(<Combobox label="Network" items={NETWORKS} onSelectionChange={onSelectionChange} />);

    const input = screen.getByRole('combobox', { name: 'Network' });
    await user.type(input, 'cloud');

    const listbox = await screen.findByRole('listbox');
    expect(within(listbox).getAllByRole('option')).toHaveLength(1);
    await user.keyboard('{ArrowDown}{Enter}');

    expect(onSelectionChange).toHaveBeenLastCalledWith('as13335');
    expect(input).toHaveValue('AS13335 Cloudflare');
    await waitFor(() => expect(screen.queryByRole('listbox')).not.toBeInTheDocument());
  });

  it('shows the empty row when nothing matches', async () => {
    const user = userEvent.setup();
    render(<Combobox aria-label="Network" items={NETWORKS} />);
    await user.type(screen.getByRole('combobox'), 'zzz');
    expect(await screen.findByText('No match')).toBeInTheDocument();
  });

  it('asks loadItems after the debounce, once per pause, and shows the result', async () => {
    const user = userEvent.setup();
    const loadItems = vi.fn(async (query: string, signal: AbortSignal): Promise<SelectItem[]> => {
      expect(signal.aborted).toBe(false);
      return NETWORKS.filter((item) => item.label.toLowerCase().includes(query.toLowerCase()));
    });
    const onSelectionChange = vi.fn();
    render(
      <Combobox
        label="Network"
        loadItems={loadItems}
        onSelectionChange={onSelectionChange}
      />,
    );

    const input = screen.getByRole('combobox', { name: 'Network' });
    await user.type(input, 'lib');
    expect(await screen.findByText('Searching')).toBeInTheDocument();

    const option = await screen.findByRole('option', { name: 'AS6830 Liberty Global' });
    expect(screen.queryByText('Searching')).not.toBeInTheDocument();
    // Typing three letters quickly leads to one request, not three.
    const queries = loadItems.mock.calls.map((call) => call[0]);
    expect(queries[queries.length - 1]).toBe('lib');
    expect(queries.length).toBeLessThan(3);

    await user.click(option);
    expect(onSelectionChange).toHaveBeenLastCalledWith('as6830');
    expect(input).toHaveValue('AS6830 Liberty Global');

    // The label of the value survives leaving the field.
    await user.tab();
    await waitFor(() => expect(input).not.toHaveFocus());
    expect(input).toHaveValue('AS6830 Liberty Global');
  });
});
