'use client';

import type { CoverageSummary, Freshness as FreshnessData } from '@netpulse/api-client';
import { useSharedT } from '@netpulse/i18n/react';
import {
  CoverageLine,
  Freshness,
  NodeStatusMark,
  NodeStatusText,
  SeverityTag,
  StatusMark,
  StatusText,
} from '@netpulse/ui';

import {
  COVERAGE,
  FRESHNESS,
  NODE_STATUSES,
  OBSERVED_STATES,
  SEVERITIES,
  SIZES,
} from '../fixtures';
import { Sample, Variant, type SectionDef } from '../parts';

const COVERAGE_LEVELS: CoverageSummary['level'][] = ['enough', 'limited', 'insufficient'];
const FRESHNESS_STATES: FreshnessData['state'][] = ['live', 'delayed', 'stale', 'no_data'];

function StatusMarkExample() {
  const t = useSharedT();
  return (
    <>
      {SIZES.map((size) => (
        <Variant key={size} label={`size="${size}"`}>
          {OBSERVED_STATES.map((state) => (
            <Sample key={state} caption={state}>
              {/* A mark that stands alone carries the word of the state as its name. */}
              <StatusMark state={state} size={size} label={t(`state.observed.${state}`)} />
            </Sample>
          ))}
        </Variant>
      ))}
    </>
  );
}

function StatusTextExample() {
  return (
    <>
      {SIZES.map((size) => (
        <Variant key={size} label={`size="${size}"`}>
          {OBSERVED_STATES.map((state) => (
            <StatusText key={state} state={state} size={size} />
          ))}
        </Variant>
      ))}
      <Variant label="capitalize">
        {OBSERVED_STATES.map((state) => (
          <StatusText key={state} state={state} capitalize />
        ))}
      </Variant>
      <Variant label="quiet">
        {OBSERVED_STATES.map((state) => (
          <StatusText key={state} state={state} quiet />
        ))}
      </Variant>
    </>
  );
}

function NodeStatusMarkExample() {
  const t = useSharedT();
  return (
    <>
      {SIZES.map((size) => (
        <Variant key={size} label={`size="${size}"`}>
          {NODE_STATUSES.map((status) => (
            <Sample key={status} caption={status}>
              <NodeStatusMark status={status} size={size} label={t(`state.node.${status}`)} />
            </Sample>
          ))}
        </Variant>
      ))}
    </>
  );
}

function NodeStatusTextExample() {
  return (
    <>
      {SIZES.map((size) => (
        <Variant key={size} label={`size="${size}"`}>
          {NODE_STATUSES.map((status) => (
            <NodeStatusText key={status} status={status} size={size} />
          ))}
        </Variant>
      ))}
      <Variant label="capitalize">
        {NODE_STATUSES.map((status) => (
          <NodeStatusText key={status} status={status} capitalize />
        ))}
      </Variant>
      <Variant label="quiet">
        {NODE_STATUSES.map((status) => (
          <NodeStatusText key={status} status={status} quiet />
        ))}
      </Variant>
    </>
  );
}

function SeverityTagExample() {
  return (
    <>
      <Variant label="severity">
        {SEVERITIES.map((severity) => (
          <SeverityTag key={severity} severity={severity} />
        ))}
      </Variant>
      <Variant label="markOnly">
        {SEVERITIES.map((severity) => (
          <Sample key={severity} caption={severity}>
            <SeverityTag severity={severity} markOnly />
          </Sample>
        ))}
      </Variant>
    </>
  );
}

function FreshnessExample() {
  return (
    <>
      <Variant label="freshness.state">
        {FRESHNESS_STATES.map((state) => (
          <Freshness key={state} freshness={FRESHNESS[state]} />
        ))}
      </Variant>
      <Variant label="compact">
        {FRESHNESS_STATES.map((state) => (
          <Freshness key={state} freshness={FRESHNESS[state]} compact />
        ))}
      </Variant>
      <Variant label="freshness={null}">
        <Freshness freshness={null} />
      </Variant>
    </>
  );
}

function CoverageLineExample() {
  return (
    <>
      {COVERAGE_LEVELS.map((level) => (
        <Variant key={level} label={`level: ${level}`}>
          <CoverageLine coverage={COVERAGE[level]} />
        </Variant>
      ))}
      <Variant label="quietWhenEnough={false}">
        <CoverageLine coverage={COVERAGE.enough} quietWhenEnough={false} />
      </Variant>
      <Variant label="coverage={null}">
        <CoverageLine coverage={null} />
      </Variant>
    </>
  );
}

export const status: SectionDef = {
  id: 'status',
  title: 'Status',
  examples: [
    { name: 'StatusMark', Component: StatusMarkExample },
    { name: 'StatusText', Component: StatusTextExample },
    { name: 'NodeStatusMark', Component: NodeStatusMarkExample },
    { name: 'NodeStatusText', Component: NodeStatusTextExample },
    { name: 'SeverityTag', Component: SeverityTagExample },
    { name: 'Freshness', Component: FreshnessExample },
    { name: 'CoverageLine', Component: CoverageLineExample },
  ],
};
