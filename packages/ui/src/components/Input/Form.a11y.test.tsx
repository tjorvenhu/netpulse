import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeAll, describe, expect, it, vi } from 'vitest';

import { Banner } from '../Banner/Banner';
import { Checkbox } from '../Checkbox/Checkbox';
import { Combobox } from '../Combobox/Combobox';
import { RadioGroup } from '../RadioGroup/RadioGroup';
import { SegmentedControl } from '../SegmentedControl/SegmentedControl';
import { Select } from '../Select/Select';
import { Switch } from '../Switch/Switch';
import { Tabs } from '../Tabs/Tabs';
import { Textarea } from '../Textarea/Textarea';
import { Input } from './Input';

// axe-core probes a canvas for its icon font check. jsdom has none and reports that on
// every run.
beforeAll(() => {
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
});

async function violations(container: Element): Promise<string[]> {
  const results = await axe.run(container, {
    rules: { region: { enabled: false }, 'color-contrast': { enabled: false } },
  });
  return results.violations.map(
    (violation) => `${violation.id}: ${violation.nodes.map((node) => node.html).join(' | ')}`,
  );
}

describe('the axe check', () => {
  it('reports a control without a name, so a clean result means something', async () => {
    const { container } = render(<button type="button" />);
    expect((await violations(container)).join('\n')).toMatch(/^button-name/);
  });
});

describe('form controls', () => {
  it('have no axe violations in a form', async () => {
    const { container } = render(
      <form aria-label="Measurement target">
        <Input label="Name" description="Shown in tables and alerts." isRequired />
        <Input label="Address" mono errorMessage="Enter a host name or an IP address." />
        <Input aria-label="Filter" clearable defaultValue="dns" />
        <Input label="Token" type="password" />
        <Textarea label="Notes" />
        <Select
          label="Protocol"
          items={[
            { id: 'icmp', label: 'ICMP' },
            { id: 'tcp', label: 'TCP' },
          ]}
          defaultSelectedKey="icmp"
        />
        <Checkbox>Include IPv6</Checkbox>
        <Checkbox aria-label="Select row" />
        <Switch description="Paused targets keep their history.">Enabled</Switch>
        <RadioGroup
          label="Interval"
          defaultValue="60"
          options={[
            { id: '30', label: '30 s' },
            { id: '60', label: '60 s', description: 'Recommended' },
            { id: '300', label: '5 min', disabled: true },
          ]}
        />
      </form>,
    );

    expect(await violations(container)).toEqual([]);
  });

  it('have no axe violations outside of a form', async () => {
    const { container } = render(
      <main>
        <Banner tone="warn" title="Coverage is low" onDismiss={() => {}}>
          4 of 31 nodes report.
        </Banner>
        <SegmentedControl
          aria-label="Time range"
          value="1h"
          onChange={() => {}}
          options={[
            { id: '1h', label: '1 h' },
            { id: '24h', label: '24 h' },
          ]}
        />
        <Combobox
          label="Network"
          items={[
            { id: 'as3320', label: 'AS3320' },
            { id: 'as13335', label: 'AS13335' },
          ]}
        />
        <Tabs
          aria-label="Node details"
          items={[
            { id: 'overview', label: 'Overview' },
            { id: 'results', label: 'Results', count: 12 },
          ]}
        >
          {(key) => <p>Panel {key}</p>}
        </Tabs>
      </main>,
    );

    expect(await violations(container)).toEqual([]);
  });
});

describe('Input', () => {
  it('links label, description and error to the field', () => {
    render(
      <Input
        label="Address"
        description="Host name or IP address."
        errorMessage="This host name does not resolve."
      />,
    );
    const field = screen.getByRole('textbox', { name: 'Address' });
    expect(field).toBeInvalid();
    expect(field).toHaveAccessibleDescription(
      'Host name or IP address. This host name does not resolve.',
    );
  });

  it('reports changes and clears through the clear button', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(<Input aria-label="Filter" clearable onChange={onChange} />);

    const field = screen.getByRole('textbox', { name: 'Filter' });
    expect(screen.queryByRole('button', { name: 'Clear' })).not.toBeInTheDocument();

    await user.type(field, 'as3320');
    expect(onChange).toHaveBeenLastCalledWith('as3320');

    await user.click(screen.getByRole('button', { name: 'Clear' }));
    expect(field).toHaveValue('');
    expect(onChange).toHaveBeenLastCalledWith('');
    expect(field).toHaveFocus();
  });

  it('reveals and hides a password', async () => {
    const user = userEvent.setup();
    render(<Input label="Token" type="password" defaultValue="secret" />);

    const field = screen.getByLabelText('Token');
    expect(field).toHaveAttribute('type', 'password');
    await user.click(screen.getByRole('button', { name: 'Show password' }));
    expect(field).toHaveAttribute('type', 'text');
    await user.click(screen.getByRole('button', { name: 'Hide password' }));
    expect(field).toHaveAttribute('type', 'password');
  });
});

describe('RadioGroup', () => {
  it('selects with the arrow keys', async () => {
    const user = userEvent.setup();
    const onChange = vi.fn();
    render(
      <RadioGroup
        label="Interval"
        defaultValue="30"
        onChange={onChange}
        options={[
          { id: '30', label: '30 s' },
          { id: '60', label: '60 s' },
        ]}
      />,
    );
    expect(screen.getByRole('radiogroup', { name: 'Interval' })).toBeInTheDocument();
    await user.tab();
    expect(screen.getByRole('radio', { name: '30 s' })).toHaveFocus();
    await user.keyboard('{ArrowDown}');
    expect(screen.getByRole('radio', { name: '60 s' })).toBeChecked();
    expect(onChange).toHaveBeenLastCalledWith('60');
  });
});
