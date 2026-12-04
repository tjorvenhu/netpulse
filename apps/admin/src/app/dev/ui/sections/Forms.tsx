'use client';

import { Globe, LayoutList, Search, Server } from 'lucide-react';
import { useState } from 'react';

import {
  Checkbox,
  Combobox,
  cx,
  Input,
  Kbd,
  RadioGroup,
  SegmentedControl,
  Select,
  Switch,
  Textarea,
  type RadioOption,
  type SegmentOption,
  type SelectItem,
} from '@netpulse/ui';

import { SIZES } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

type MeasurementType = 'ping' | 'dns' | 'http' | 'tcp' | 'tls' | 'traceroute';

const TYPE_ITEMS: SelectItem<MeasurementType>[] = [
  { id: 'ping', label: 'Ping', description: 'ICMP echo, round trip time and loss' },
  { id: 'dns', label: 'DNS', description: 'Resolution time and answer' },
  { id: 'http', label: 'HTTP', description: 'Status, time to first byte' },
  { id: 'tcp', label: 'TCP', description: 'Connect time to an allowed port' },
  { id: 'tls', label: 'TLS', description: 'Handshake time and certificate' },
  { id: 'traceroute', label: 'Traceroute', description: 'Path, rate limited', disabled: true },
];

const INTERVAL_ITEMS: SelectItem[] = [
  { id: '60', label: '1 minute' },
  { id: '300', label: '5 minutes' },
  { id: '900', label: '15 minutes' },
  { id: '3600', label: '1 hour' },
];

const SCOPE_ITEMS: SelectItem[] = [
  { id: 'global', label: 'Global', icon: <Globe /> },
  { id: 'node', label: 'Single node', icon: <Server /> },
];

const NETWORK_ITEMS: SelectItem[] = [
  { id: '64496', label: 'AS64496 Example Transit', description: 'Data center' },
  { id: '64497', label: 'AS64497 Example Broadband', description: 'Residential' },
  { id: '64498', label: 'AS64498 Example Mobile', description: 'Mobile' },
  { id: '64499', label: 'AS64499 Example Hosting', description: 'Data center' },
  { id: '64500', label: 'AS64500 Example University', description: 'Education' },
  { id: '64501', label: 'AS64501 Example Exchange', description: 'Data center' },
  { id: '64502', label: 'AS64502 Example Cloud', description: 'Data center' },
];

const SEARCH_DELAY_MS = 500;

/** Stands in for a request to the API: answers late, and not at all once the query changed. */
function searchNetworks(query: string, signal: AbortSignal): Promise<SelectItem[]> {
  return new Promise((resolve) => {
    const timer = setTimeout(() => {
      const text = query.trim().toLowerCase();
      resolve(NETWORK_ITEMS.filter((item) => item.label.toLowerCase().includes(text)));
    }, SEARCH_DELAY_MS);
    signal.addEventListener('abort', () => {
      clearTimeout(timer);
      resolve([]);
    });
  });
}

type Trust = 'trusted' | 'reduced' | 'quarantined';

const TRUST_OPTIONS: RadioOption<Trust>[] = [
  { id: 'trusted', label: 'Trusted', description: 'Results count in every aggregate.' },
  { id: 'reduced', label: 'Reduced', description: 'Results count with half the weight.' },
  { id: 'quarantined', label: 'Quarantined', description: 'Results are stored and left out.' },
];

const IP_OPTIONS: RadioOption[] = [
  { id: '4', label: 'IPv4' },
  { id: '6', label: 'IPv6' },
  { id: 'both', label: 'Both' },
  { id: 'auto', label: 'Automatic', disabled: true },
];

type Range = '1h' | '6h' | '24h' | '7d' | '30d';

const RANGE_OPTIONS: SegmentOption<Range>[] = [
  { id: '1h', label: '1 h' },
  { id: '6h', label: '6 h' },
  { id: '24h', label: '24 h' },
  { id: '7d', label: '7 d' },
  { id: '30d', label: '30 d', disabled: true },
];

type View = 'list' | 'map';

const VIEW_OPTIONS: SegmentOption<View>[] = [
  { id: 'list', label: 'List', icon: <LayoutList size={14} aria-hidden="true" /> },
  { id: 'map', label: 'Map', icon: <Globe size={14} aria-hidden="true" /> },
];

function InputExample() {
  const [host, setHost] = useState('resolver-a.example');
  const invalid = !/^[a-z0-9.-]+\.example$/.test(host);
  return (
    <>
      <Variant label="size" layout="rowStart">
        {SIZES.map((size) => (
          <Input key={size} label={`Name (${size})`} size={size} defaultValue="fra-01" className={styles.field} />
        ))}
      </Variant>
      <Variant label="description, isRequired" layout="block">
        <Input
          label="Host"
          description="A hostname under .example. The field is checked while you type."
          value={host}
          onChange={setHost}
          errorMessage={invalid ? 'Enter a hostname that ends in .example.' : undefined}
          isRequired
          mono
          className={styles.field}
        />
      </Variant>
      <Variant label="errorMessage" layout="block">
        <Input
          label="Prefix"
          defaultValue="192.0.2.0/33"
          errorMessage="The prefix length of an IPv4 prefix is at most 32."
          mono
          className={styles.field}
        />
      </Variant>
      <Variant label="iconStart, clearable, suffix" layout="rowStart">
        <Input
          aria-label="Search nodes"
          placeholder="Search name, ID, address"
          type="search"
          iconStart={<Search />}
          suffix={<Kbd keys={['Ctrl', 'K']} />}
          defaultValue="fra"
          clearable
          className={styles.field}
        />
        <Input label="Timeout" defaultValue="800" suffix="ms" inputMode="numeric" className={styles.field} />
      </Variant>
      <Variant label='type="password"' layout="block">
        <Input
          label="Password"
          type="password"
          defaultValue="example-only"
          autoComplete="off"
          className={styles.field}
        />
      </Variant>
      <Variant label="isDisabled, isReadOnly" layout="rowStart">
        <Input label="Public ID" defaultValue="np-fra-01" isDisabled mono className={styles.field} />
        <Input label="Address" defaultValue="2001:db8:1::1" isReadOnly mono className={styles.field} />
      </Variant>
    </>
  );
}

function TextareaExample() {
  return (
    <>
      <Variant label="description" layout="block">
        <Textarea
          label="Reason"
          description="Shown in the audit log."
          placeholder="Why is this node quarantined?"
          className={styles.fieldWide}
        />
      </Variant>
      <Variant label="mono, rows" layout="block">
        <Textarea
          label="Targets"
          mono
          rows={3}
          defaultValue={'resolver-a.example\nresolver-b.example\n192.0.2.53'}
          className={styles.fieldWide}
        />
      </Variant>
      <Variant label="errorMessage" layout="block">
        <Textarea
          label="Note"
          defaultValue=""
          isRequired
          errorMessage="A note is required for this change."
          className={styles.fieldWide}
        />
      </Variant>
      <Variant label="isDisabled" layout="block">
        <Textarea label="Comment" defaultValue="Archived plan." isDisabled className={styles.fieldWide} />
      </Variant>
    </>
  );
}

function SelectExample() {
  const [type, setType] = useState<MeasurementType>('dns');
  return (
    <>
      <Variant label="items, description" layout="rowStart">
        <Select
          label="Measurement type"
          items={TYPE_ITEMS}
          selectedKey={type}
          onSelectionChange={setType}
          description="Traceroute is not available in this plan."
        />
        <Select label="Scope" items={SCOPE_ITEMS} defaultSelectedKey="global" />
      </Variant>
      <Variant label="size" layout="rowStart">
        {SIZES.map((size) => (
          <Select
            key={size}
            label={`Interval (${size})`}
            items={INTERVAL_ITEMS}
            defaultSelectedKey="300"
            size={size}
          />
        ))}
      </Variant>
      <Variant label="placeholder, isRequired" layout="rowStart">
        <Select label="Interval" items={INTERVAL_ITEMS} isRequired />
        <Select aria-label="Interval without visible label" items={INTERVAL_ITEMS} placeholder="Interval" />
      </Variant>
      <Variant label="errorMessage, isDisabled" layout="rowStart">
        <Select label="Interval" items={INTERVAL_ITEMS} errorMessage="Choose an interval." />
        <Select label="Channel" items={INTERVAL_ITEMS} defaultSelectedKey="60" isDisabled />
      </Variant>
      <Variant label="fullWidth" layout="block">
        <div className={styles.field}>
          <Select label="Interval" items={INTERVAL_ITEMS} defaultSelectedKey="900" fullWidth />
        </div>
      </Variant>
    </>
  );
}

function ComboboxExample() {
  const [network, setNetwork] = useState<string | null>('64497');
  return (
    <>
      <Variant label="items" layout="block">
        <Combobox
          label="Network"
          items={NETWORK_ITEMS}
          selectedKey={network}
          onSelectionChange={setNetwork}
          description="Filters the list while you type."
          className={styles.field}
          fullWidth
        />
      </Variant>
      <Variant label="loadItems" layout="block">
        <Combobox
          label="Network, remote search"
          loadItems={searchNetworks}
          placeholder="Search by name or AS number"
          className={styles.field}
          fullWidth
        />
      </Variant>
      <Variant label="allowsCustomValue" layout="block">
        <Combobox
          label="Tag"
          items={[
            { id: 'anycast', label: 'anycast' },
            { id: 'ipv6', label: 'ipv6' },
            { id: 'residential', label: 'residential' },
          ]}
          allowsCustomValue
          className={styles.field}
          fullWidth
        />
      </Variant>
      <Variant label="errorMessage, isDisabled" layout="rowStart">
        <Combobox
          label="Provider"
          items={NETWORK_ITEMS}
          errorMessage="Choose a provider from the list."
          className={styles.field}
          fullWidth
        />
        <Combobox
          label="Region"
          items={NETWORK_ITEMS}
          defaultSelectedKey="64496"
          isDisabled
          className={styles.field}
          fullWidth
        />
      </Variant>
    </>
  );
}

function CheckboxExample() {
  const [selected, setSelected] = useState<string[]>(['v4']);
  const all = selected.length === 2;
  const toggle = (id: string, on: boolean) =>
    setSelected((current) => (on ? [...current, id] : current.filter((entry) => entry !== id)));
  return (
    <>
      <Variant label="isIndeterminate" layout="stack">
        <Checkbox
          isSelected={all}
          isIndeterminate={!all && selected.length > 0}
          onChange={(on) => setSelected(on ? ['v4', 'v6'] : [])}
        >
          Both address families
        </Checkbox>
        <Checkbox isSelected={selected.includes('v4')} onChange={(on) => toggle('v4', on)}>
          IPv4
        </Checkbox>
        <Checkbox isSelected={selected.includes('v6')} onChange={(on) => toggle('v6', on)}>
          IPv6
        </Checkbox>
      </Variant>
      <Variant label='size="sm"'>
        <Checkbox size="sm" defaultSelected>
          Dense rows
        </Checkbox>
        <Checkbox size="sm">Show retired nodes</Checkbox>
      </Variant>
      <Variant label="isDisabled">
        <Checkbox isDisabled>Not selected</Checkbox>
        <Checkbox isDisabled defaultSelected>
          Selected
        </Checkbox>
      </Variant>
      <Variant label="isInvalid">
        <Checkbox isInvalid>I checked the target list</Checkbox>
      </Variant>
      <Variant label="aria-label">
        <Checkbox aria-label="Select row fra-01.probe.example" />
      </Variant>
    </>
  );
}

function SwitchExample() {
  const [paused, setPaused] = useState(false);
  return (
    <>
      <Variant label="description" layout="stack">
        <Switch
          isSelected={paused}
          onChange={setPaused}
          description="The node keeps its plan and stops measuring until it is resumed."
        >
          Pause measurements
        </Switch>
        <code className={cx('np-mono', styles.readout)}>isSelected: {String(paused)}</code>
      </Variant>
      <Variant label="defaultSelected">
        <Switch defaultSelected>Live updates</Switch>
      </Variant>
      <Variant label="isDisabled">
        <Switch isDisabled>Public profile</Switch>
        <Switch isDisabled defaultSelected>
          Listed in rankings
        </Switch>
      </Variant>
      <Variant label="aria-label">
        <Switch aria-label="Enable target resolver-a.example" />
      </Variant>
    </>
  );
}

function RadioGroupExample() {
  const [trust, setTrust] = useState<Trust>('trusted');
  return (
    <>
      <Variant label="options, description" layout="block">
        <RadioGroup
          label="Trust level"
          options={TRUST_OPTIONS}
          value={trust}
          onChange={setTrust}
          description="Applies to results from now on."
        />
      </Variant>
      <Variant label='orientation="horizontal"' layout="block">
        <RadioGroup label="Address family" options={IP_OPTIONS} defaultValue="both" orientation="horizontal" />
      </Variant>
      <Variant label="errorMessage" layout="block">
        <RadioGroup
          label="Channel"
          options={[
            { id: 'stable', label: 'Stable' },
            { id: 'beta', label: 'Beta' },
          ]}
          isRequired
          errorMessage="Choose a channel."
          orientation="horizontal"
        />
      </Variant>
      <Variant label="isDisabled" layout="block">
        <RadioGroup
          label="Role"
          options={[
            { id: 'probe', label: 'Probe' },
            { id: 'anchor', label: 'Anchor' },
          ]}
          defaultValue="probe"
          isDisabled
          orientation="horizontal"
        />
      </Variant>
    </>
  );
}

function SegmentedControlExample() {
  const [range, setRange] = useState<Range>('24h');
  const [view, setView] = useState<View>('list');
  return (
    <>
      <Variant label='size="md"'>
        <SegmentedControl aria-label="Time range" options={RANGE_OPTIONS} value={range} onChange={setRange} />
      </Variant>
      <Variant label='size="sm"'>
        <SegmentedControl
          aria-label="Time range, small"
          options={RANGE_OPTIONS}
          value={range}
          onChange={setRange}
          size="sm"
        />
      </Variant>
      <Variant label="icon">
        <SegmentedControl aria-label="View" options={VIEW_OPTIONS} value={view} onChange={setView} />
      </Variant>
      <Variant label="isDisabled">
        <SegmentedControl
          aria-label="View, disabled"
          options={VIEW_OPTIONS}
          value="list"
          onChange={setView}
          isDisabled
        />
      </Variant>
    </>
  );
}

export const forms: SectionDef = {
  id: 'forms',
  title: 'Forms',
  examples: [
    { name: 'Input', Component: InputExample },
    { name: 'Textarea', Component: TextareaExample },
    { name: 'Select', Component: SelectExample },
    { name: 'Combobox', Component: ComboboxExample },
    { name: 'Checkbox', Component: CheckboxExample },
    { name: 'Switch', Component: SwitchExample },
    { name: 'RadioGroup', Component: RadioGroupExample },
    { name: 'SegmentedControl', Component: SegmentedControlExample },
  ],
};
