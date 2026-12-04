'use client';

import {
  AsnLabel,
  CountryLabel,
  CoverageLine,
  DefinitionList,
  Freshness,
  Link,
  NodeStatusText,
  Panel,
  Section,
  Skeleton,
  Stat,
  Tag,
  Value,
  type DefinitionItem,
} from '@netpulse/ui';

import { COVERAGE, FRESHNESS } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

/** Id of the PageHeader at the top of the page. It is the live example of that component. */
export const PAGE_HEADER_ID = 'reference-header';

const KEY_FIGURES: DefinitionItem[] = [
  { id: 'nodes', term: 'Nodes online', value: <Value value={4812} />, note: 'of 5,104 registered' },
  { id: 'networks', term: 'Networks', value: <Value value={612} /> },
  { id: 'latency', term: 'Median resolution time', value: <Value value={24.8} unit="ms" /> },
  { id: 'loss', term: 'Packet loss', value: <Value value={null} unit="percent" /> },
];

const NODE_FACTS: DefinitionItem[] = [
  { id: 'status', term: 'Status', value: <NodeStatusText status="online" /> },
  { id: 'country', term: 'Country', value: <CountryLabel code="DE" /> },
  { id: 'network', term: 'Network', value: <AsnLabel asn={64496} name="Example Transit" /> },
  { id: 'ipv4', term: 'IPv4', value: <span className="np-mono">192.0.2.10</span> },
  { id: 'ipv6', term: 'IPv6', value: <span className="np-mono">2001:db8:1::1</span> },
  { id: 'version', term: 'Version', value: <Tag mono>1.4.2</Tag> },
];

function SectionExample() {
  return (
    <>
      <Variant label="level={4}, count, aside" layout="block">
        <Section
          title="Open incidents"
          level={4}
          count={3}
          aside={<Link href="#c-section">All incidents</Link>}
        >
          <DefinitionList items={KEY_FIGURES.slice(0, 2)} />
        </Section>
      </Variant>
      <Variant label="description" layout="block">
        <Section
          title="Resolvers"
          level={4}
          description="Public DNS resolvers measured from every node."
          aside={<Freshness freshness={FRESHNESS.live} />}
        />
      </Variant>
    </>
  );
}

function PanelExample() {
  return (
    <>
      <Variant label="title, aside, footer" layout="block">
        <Panel
          title="Resolution time"
          aside={<Freshness freshness={FRESHNESS.delayed} />}
          footer={<CoverageLine coverage={COVERAGE.enough} />}
        >
          <Stat label="Median, last hour" value={24.8} unit="ms" change24h={-0.031} />
        </Panel>
      </Variant>
      <Variant label="demo" layout="block">
        <Panel title="Availability" demo footer={<CoverageLine coverage={COVERAGE.limited} />}>
          <Stat label="Last 24 hours" value={0.9995} unit="ratio" />
        </Panel>
      </Variant>
      <Variant label="padded={false}" layout="block">
        <Panel title="Node" padded={false}>
          <DefinitionList items={NODE_FACTS.slice(0, 3)} dense />
        </Panel>
      </Variant>
      <Variant label="busy" layout="block">
        <Panel title="Packet loss" busy>
          <Skeleton variant="text" width="40%" />
          <Skeleton variant="block" height={96} />
        </Panel>
      </Variant>
      <Variant label="no title" layout="block">
        <Panel>
          <Stat label="Nodes reporting" value={214} />
        </Panel>
      </Variant>
    </>
  );
}

function DefinitionListExample() {
  return (
    <>
      <Variant label='variant="rows"' layout="block">
        <div className={styles.fieldWide}>
          <DefinitionList items={KEY_FIGURES} />
        </div>
      </Variant>
      <Variant label="dense" layout="block">
        <div className={styles.fieldWide}>
          <DefinitionList items={KEY_FIGURES} dense />
        </div>
      </Variant>
      <Variant label='variant="stacked"' layout="block">
        <DefinitionList items={NODE_FACTS.slice(0, 3)} variant="stacked" />
      </Variant>
      <Variant label='variant="columns"' layout="block">
        <DefinitionList items={NODE_FACTS} variant="columns" />
      </Variant>
    </>
  );
}

export const structure: SectionDef = {
  id: 'structure',
  title: 'Page structure',
  examples: [
    { name: 'PageHeader', target: PAGE_HEADER_ID },
    { name: 'Section', Component: SectionExample },
    { name: 'Panel', Component: PanelExample },
    { name: 'DefinitionList', Component: DefinitionListExample },
  ],
};
