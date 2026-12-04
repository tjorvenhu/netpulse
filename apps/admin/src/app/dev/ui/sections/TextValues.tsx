'use client';

import { useState } from 'react';

import {
  AsnLabel,
  Button,
  CodeBlock,
  CopyButton,
  CountryLabel,
  CoverageLine,
  Kbd,
  NoData,
  Skeleton,
  Stat,
  Tag,
  TimeAgo,
  Value,
  type TagTone,
  type ValueUnit,
} from '@netpulse/ui';

import { COVERAGE, iso, SIZES } from '../fixtures';
import { Sample, useLoadedAt, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const VALUE_UNITS: { unit: ValueUnit; value: number }[] = [
  { unit: 'integer', value: 4812 },
  { unit: 'compact', value: 1_284_000 },
  { unit: 'decimal', value: 3.14159 },
  { unit: 'duration', value: 273_600 },
  { unit: 'ms', value: 24.8 },
  { unit: 'percent', value: 99.95 },
  { unit: 'ratio', value: 0.9871 },
  { unit: 'count', value: 214 },
  { unit: 'per_sec', value: 1840 },
  { unit: 'bytes', value: 52_400_000 },
];

const TAG_TONES: TagTone[] = ['neutral', 'accent', 'info', 'warn', 'crit'];

const INSTALL_COMMAND = [
  'docker run -d --name netpulse-agent \\',
  '  --restart unless-stopped \\',
  '  -e NETPULSE_CONTROLLER_URL=https://controller.example \\',
  '  -e NETPULSE_ENROLLMENT_TOKEN=<token> \\',
  '  registry.example/netpulse-agent:1.4.2',
].join('\n');

const LONG_LINE =
  'curl -fsS https://controller.example/api/v1/timeseries/availability?range=24h&resolution=5m&ip_version=6&network_type=RES';

const PLAN_YAML = ['interval_sec: 60', 'targets:', '  - resolver-a.example', '  - resolver-b.example'].join(
  '\n',
);

function ValueExample() {
  return (
    <>
      <Variant label="unit" layout="rowStart">
        {VALUE_UNITS.map(({ unit, value }) => (
          <Sample key={unit} caption={unit}>
            <Value value={value} unit={unit} />
          </Sample>
        ))}
      </Variant>
      <Variant label="format">
        <Value value={3} format={(value) => ({ value: String(value), unit: 'hops' })} />
      </Variant>
      <Variant label="value={null}">
        <Value value={null} unit="ms" />
      </Variant>
    </>
  );
}

function NoDataExample() {
  return (
    <>
      <Variant label="default">
        <NoData />
      </Variant>
      <Variant label="hatch">
        <NoData hatch />
      </Variant>
      <Variant label="label">
        <NoData hatch label="insufficient data" />
      </Variant>
    </>
  );
}

const STAT_STEPS = [4812, 4907, 4633];

function StatExample() {
  const [step, setStep] = useState(0);
  const value = STAT_STEPS[step % STAT_STEPS.length] ?? null;
  return (
    <>
      <Variant label="size" layout="rowStart">
        {SIZES.map((size) => (
          <Stat key={size} label={`Nodes online (${size})`} value={4812} size={size} />
        ))}
      </Variant>
      <Variant label="unit" layout="rowStart">
        <Stat label="Median resolution time" value={24.8} unit="ms" />
        <Stat label="Availability" value={0.9995} unit="ratio" />
        <Stat label="Measurements today" value={18_420_000} unit="compact" />
        <Stat label="Ingest rate" value={1840} unit="per_sec" />
      </Variant>
      <Variant label="change24h" layout="rowStart">
        <Stat label="Nodes online" value={4812} change24h={0.023} />
        <Stat label="Networks" value={612} change24h={-0.011} />
        <Stat label="Countries" value={94} change24h={0} />
      </Variant>
      <Variant label="note" layout="rowStart">
        <Stat label="Nodes online" value={4812} note="of 5,104 registered" />
        <Stat
          label="Median resolution time"
          value={24.8}
          unit="ms"
          note={<CoverageLine coverage={COVERAGE.enough} />}
        />
      </Variant>
      <Variant label="value={null}" layout="rowStart">
        <Stat label="Median resolution time" value={null} unit="ms" />
        <Stat label="Availability" value={null} unit="ratio" noDataLabel="insufficient data" />
      </Variant>
      <Variant label="inline" layout="block">
        <div className={styles.field}>
          <Stat inline label="Nodes online" value={4812} />
          <Stat inline label="Median resolution time" value={24.8} unit="ms" />
          <Stat inline label="Packet loss" value={null} unit="percent" />
        </div>
      </Variant>
      <Variant label="value changes" layout="rowStart">
        <Stat label="Nodes online" value={value} />
        <Button size="sm" onPress={() => setStep((current) => current + 1)}>
          Next value
        </Button>
      </Variant>
    </>
  );
}

const MINUTE = 60_000;

function TimeAgoExample() {
  const loadedAt = useLoadedAt();
  if (loadedAt === null) return <Skeleton variant="text" width={240} />;
  return (
    <>
      <Variant label="at">
        <TimeAgo at={iso(loadedAt - 0.5 * MINUTE)} />
        <TimeAgo at={iso(loadedAt - 4 * MINUTE)} />
        <TimeAgo at={iso(loadedAt - 3 * 60 * MINUTE)} />
        <TimeAgo at={iso(loadedAt - 5 * 24 * 60 * MINUTE)} />
        <TimeAgo at={iso(loadedAt - 70 * 24 * 60 * MINUTE)} />
      </Variant>
      <Variant label='timeZone="local"'>
        <TimeAgo at={iso(loadedAt - 4 * MINUTE)} timeZone="local" />
      </Variant>
      <Variant label="at={null}">
        <TimeAgo at={null} />
      </Variant>
      <Variant label="emptyLabel">
        <TimeAgo at={null} emptyLabel="never" />
      </Variant>
    </>
  );
}

function CountryLabelExample() {
  return (
    <>
      <Variant label="code">
        <CountryLabel code="DE" />
        <CountryLabel code="mn" />
        <CountryLabel code="BR" />
      </Variant>
      <Variant label="showName={false}">
        <CountryLabel code="DE" showName={false} />
      </Variant>
      <Variant label="code={null}">
        <CountryLabel code={null} />
      </Variant>
    </>
  );
}

function AsnLabelExample() {
  return (
    <>
      <Variant label="asn, name">
        <AsnLabel asn={64496} name="Example Transit" />
      </Variant>
      <Variant label="asn">
        <AsnLabel asn={64511} />
      </Variant>
      <Variant label="href">
        <AsnLabel asn={64497} name="Example Broadband" href="#c-asnlabel" />
      </Variant>
      <Variant label="asn={null}">
        <AsnLabel asn={null} />
      </Variant>
    </>
  );
}

function TagExample() {
  return (
    <>
      <Variant label="tone">
        {TAG_TONES.map((tone) => (
          <Tag key={tone} tone={tone}>
            {tone}
          </Tag>
        ))}
      </Variant>
      <Variant label='size="sm"'>
        {TAG_TONES.map((tone) => (
          <Tag key={tone} tone={tone} size="sm">
            {tone}
          </Tag>
        ))}
      </Variant>
      <Variant label="mono">
        <Tag mono>1.4.2</Tag>
        <Tag mono title="Residential">
          RES
        </Tag>
        <Tag mono>anycast</Tag>
        <Tag mono tone="info">
          IPv6
        </Tag>
      </Variant>
    </>
  );
}

function KbdExample() {
  return (
    <>
      <Variant label="children">
        <Kbd>Esc</Kbd>
        <Kbd>Enter</Kbd>
      </Variant>
      <Variant label="keys">
        <Kbd keys={['Ctrl', 'K']} />
        <Kbd keys={['Shift', 'Tab']} />
      </Variant>
    </>
  );
}

function CodeBlockExample() {
  return (
    <>
      <Variant label="title, language" layout="block">
        <CodeBlock code={INSTALL_COMMAND} title="Install the agent" language="bash" />
      </Variant>
      <Variant label="code" layout="block">
        <CodeBlock code="dig @192.0.2.53 resolver-a.example AAAA +short" />
      </Variant>
      <Variant label="wrap" layout="block">
        <CodeBlock code={LONG_LINE} language="bash" wrap />
      </Variant>
      <Variant label="copy={false}" layout="block">
        <CodeBlock code={PLAN_YAML} title="plan.yaml" language="yaml" copy={false} />
      </Variant>
    </>
  );
}

function CopyButtonExample() {
  return (
    <>
      <Variant label='size="sm"'>
        <span className="np-mono">2001:db8::53</span>
        <CopyButton value="2001:db8::53" label="Copy address" />
      </Variant>
      <Variant label='size="md"'>
        <span className="np-mono">0195c7a0-1000-7000-8000-000000000001</span>
        <CopyButton value="0195c7a0-1000-7000-8000-000000000001" label="Copy node ID" size="md" />
      </Variant>
    </>
  );
}

export const textValues: SectionDef = {
  id: 'text-values',
  title: 'Text and values',
  examples: [
    { name: 'Value', Component: ValueExample },
    { name: 'NoData', Component: NoDataExample },
    { name: 'Stat', Component: StatExample },
    { name: 'TimeAgo', Component: TimeAgoExample },
    { name: 'CountryLabel', Component: CountryLabelExample },
    { name: 'AsnLabel', Component: AsnLabelExample },
    { name: 'Tag', Component: TagExample },
    { name: 'Kbd', Component: KbdExample },
    { name: 'CodeBlock', Component: CodeBlockExample },
    { name: 'CopyButton', Component: CopyButtonExample },
  ],
};
