import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { describe, expect, it } from 'vitest';

import { Banner } from '../Banner/Banner';
import { Button } from '../Button/Button';
import { Kbd } from '../Kbd/Kbd';
import { SegmentedControl } from '../SegmentedControl/SegmentedControl';
import { Select } from '../Select/Select';
import { Drawer } from './Drawer';

function Harness() {
  const [isOpen, setOpen] = useState(false);
  return (
    <>
      <Button onPress={() => setOpen(true)}>Details</Button>
      <Drawer
        isOpen={isOpen}
        onOpenChange={setOpen}
        title="Node fra-03"
        description="Frankfurt, AS3320"
        footer={(close) => <Button onPress={close}>Close</Button>}
      >
        <Select
          label="Role"
          items={[
            { id: 'probe', label: 'Probe' },
            { id: 'anchor', label: 'Anchor' },
          ]}
        />
      </Drawer>
    </>
  );
}

describe('Drawer', () => {
  it('opens as a modal panel, closes on Escape and returns focus', async () => {
    const user = userEvent.setup();
    render(<Harness />);

    const trigger = screen.getByRole('button', { name: 'Details' });
    await user.click(trigger);
    const panel = await screen.findByRole('dialog', { name: 'Node fra-03' });
    expect(panel).toHaveAccessibleDescription('Frankfurt, AS3320');
    await waitFor(() => expect(panel).toContainElement(document.activeElement as HTMLElement));

    await user.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it('lifts a select opened inside above the panel', async () => {
    const user = userEvent.setup();
    render(<Harness />);

    await user.click(screen.getByRole('button', { name: 'Details' }));
    await screen.findByRole('dialog');
    await user.click(screen.getByRole('button', { name: /Role/ }));
    const listbox = await screen.findByRole('listbox');
    const popover = listbox.closest('[data-trigger="Select"]') as HTMLElement;
    expect(popover.style.zIndex).toBe('calc(var(--np-z-dialog) + 1)');
  });
});

describe('Banner', () => {
  it('gives each tone its own icon and can be dismissed', async () => {
    const user = userEvent.setup();
    const tones = ['neutral', 'info', 'ok', 'warn', 'crit'] as const;
    function Dismissable() {
      const [shown, setShown] = useState(true);
      return shown ? (
        <Banner tone="warn" title="Coverage is low" onDismiss={() => setShown(false)}>
          4 of 31 nodes report.
        </Banner>
      ) : null;
    }
    const { container } = render(
      <>
        {tones.map((tone) => (
          <Banner key={tone} tone={tone}>
            Message {tone}
          </Banner>
        ))}
        <Dismissable />
      </>,
    );

    const icons = tones.map((tone) =>
      container.querySelector(`[data-tone="${tone}"] svg`)?.innerHTML,
    );
    expect(new Set(icons).size).toBe(tones.length);
    expect(screen.getByRole('alert')).toHaveTextContent('Message crit');

    await user.click(screen.getByRole('button', { name: 'Dismiss' }));
    expect(screen.queryByText('Coverage is low')).not.toBeInTheDocument();
  });
});

describe('SegmentedControl', () => {
  it('keeps exactly one segment selected', async () => {
    const user = userEvent.setup();
    function Range() {
      const [value, setValue] = useState<'1h' | '24h'>('1h');
      return (
        <SegmentedControl
          aria-label="Time range"
          value={value}
          onChange={setValue}
          options={[
            { id: '1h', label: '1 h' },
            { id: '24h', label: '24 h' },
          ]}
        />
      );
    }
    render(<Range />);

    const group = screen.getByRole('radiogroup', { name: 'Time range' });
    expect(group).toBeInTheDocument();
    const first = screen.getByRole('radio', { name: '1 h' });
    const second = screen.getByRole('radio', { name: '24 h' });
    expect(first).toBeChecked();

    await user.click(second);
    expect(second).toBeChecked();
    expect(first).not.toBeChecked();

    // Pressing the selected segment again does not clear the selection.
    await user.click(second);
    expect(second).toBeChecked();
  });
});

describe('Kbd', () => {
  it('renders one key or a sequence', () => {
    const { container } = render(
      <>
        <Kbd>Esc</Kbd>
        <Kbd keys={['Ctrl', 'K']} />
      </>,
    );
    expect([...container.querySelectorAll('kbd')].map((key) => key.textContent)).toEqual([
      'Esc',
      'Ctrl',
      'K',
    ]);
  });
});
