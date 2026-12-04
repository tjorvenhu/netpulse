import { I18nProvider } from '@netpulse/i18n/react';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { Select, type SelectItem } from './Select';

type Range = '1h' | '24h' | '7d';

const ITEMS: SelectItem<Range>[] = [
  { id: '1h', label: 'Last hour' },
  { id: '24h', label: 'Last 24 hours' },
  { id: '7d', label: 'Last 7 days', description: 'Hourly values' },
];

describe('Select', () => {
  it('opens with the keyboard, moves with the arrows and selects with Enter', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    render(<Select label="Time range" items={ITEMS} onSelectionChange={onSelectionChange} />);

    const trigger = screen.getByRole('button', { name: /Time range/ });
    expect(trigger).toHaveTextContent('Select');

    await user.tab();
    expect(trigger).toHaveFocus();
    await user.keyboard('{ArrowDown}');

    const listbox = await screen.findByRole('listbox');
    const options = within(listbox).getAllByRole('option');
    expect(options).toHaveLength(3);
    await waitFor(() => expect(options[0]).toHaveFocus());

    await user.keyboard('{ArrowDown}');
    expect(options[1]).toHaveFocus();
    await user.keyboard('{Enter}');

    expect(onSelectionChange).toHaveBeenCalledTimes(1);
    expect(onSelectionChange).toHaveBeenCalledWith('24h');
    await waitFor(() => expect(screen.queryByRole('listbox')).not.toBeInTheDocument());
    expect(trigger).toHaveTextContent('Last 24 hours');
  });

  it('closes on Escape and keeps the value', async () => {
    const user = userEvent.setup();
    const onSelectionChange = vi.fn();
    render(
      <Select
        aria-label="Time range"
        items={ITEMS}
        defaultSelectedKey="1h"
        onSelectionChange={onSelectionChange}
      />,
    );

    const trigger = screen.getByRole('button', { name: /Time range/ });
    await user.click(trigger);
    const listbox = await screen.findByRole('listbox');
    expect(within(listbox).getByRole('option', { name: /Last hour/ })).toHaveAttribute(
      'aria-selected',
      'true',
    );

    await user.keyboard('{ArrowDown}{Escape}');
    await waitFor(() => expect(screen.queryByRole('listbox')).not.toBeInTheDocument());
    expect(onSelectionChange).not.toHaveBeenCalled();
    expect(trigger).toHaveTextContent('Last hour');
  });

  it('shows the selected label of a controlled value and the German placeholder', () => {
    const { rerender } = render(
      <I18nProvider locale="de">
        <Select aria-label="Zeitraum" items={ITEMS} selectedKey={null} />
      </I18nProvider>,
    );
    expect(screen.getByRole('button')).toHaveTextContent('Auswählen');

    rerender(
      <I18nProvider locale="de">
        <Select aria-label="Zeitraum" items={ITEMS} selectedKey="7d" />
      </I18nProvider>,
    );
    expect(screen.getByRole('button')).toHaveTextContent('Last 7 days');
    // The description belongs to the list, not to the field.
    expect(screen.getByRole('button')).not.toHaveTextContent('Hourly values');
  });
});
