'use client';

import {
  CHART_SERIES_TOKENS,
  cx,
  Logo,
  PulseMark,
  SEQUENTIAL_TOKENS,
  usePrefersReducedMotion,
} from '@netpulse/ui';

import { SIZES } from '../fixtures';
import { Sample, useBrandName, useTokenValue, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

type Token = `--np-${string}`;

const COLOR_GROUPS: { label: string; tokens: readonly Token[] }[] = [
  {
    label: 'surfaces',
    tokens: ['--np-bg', '--np-bg-raised', '--np-surface', '--np-surface-2', '--np-surface-3', '--np-overlay'],
  },
  { label: 'lines', tokens: ['--np-line', '--np-line-strong', '--np-line-faint'] },
  {
    label: 'text',
    tokens: ['--np-text', '--np-text-2', '--np-text-3', '--np-text-disabled', '--np-text-inverse'],
  },
  {
    label: 'accent',
    tokens: ['--np-accent', '--np-accent-strong', '--np-accent-dim', '--np-accent-bg', '--np-accent-line'],
  },
  {
    label: 'status',
    tokens: [
      '--np-ok',
      '--np-ok-bg',
      '--np-warn',
      '--np-warn-bg',
      '--np-crit',
      '--np-crit-bg',
      '--np-info',
      '--np-info-bg',
      '--np-unknown',
      '--np-unknown-bg',
    ],
  },
  {
    label: 'severity',
    tokens: [
      '--np-sev-informational',
      '--np-sev-minor',
      '--np-sev-moderate',
      '--np-sev-major',
      '--np-sev-critical',
    ],
  },
  { label: 'chart series', tokens: CHART_SERIES_TOKENS },
  {
    label: 'chart frame',
    tokens: ['--np-chart-grid', '--np-chart-axis', '--np-chart-band', '--np-chart-nodata'],
  },
  { label: 'sequential ramp', tokens: SEQUENTIAL_TOKENS },
  {
    label: 'globe',
    tokens: [
      '--np-globe-space',
      '--np-globe-atmosphere',
      '--np-globe-border',
      '--np-globe-graticule',
      '--np-globe-node',
      '--np-globe-link',
      '--np-globe-incident',
      '--np-globe-critical',
    ],
  },
  { label: 'no data', tokens: ['--np-hatch-line', '--np-hatch'] },
];

const TEXT_SIZES: Token[] = [
  '--np-text-2xs',
  '--np-text-xs',
  '--np-text-sm',
  '--np-text-md',
  '--np-text-lg',
  '--np-text-xl',
  '--np-text-2xl',
  '--np-text-3xl',
  '--np-text-4xl',
];

const WEIGHTS: Token[] = ['--np-weight-regular', '--np-weight-medium', '--np-weight-semibold'];

const SPACES: Token[] = [
  '--np-space-1',
  '--np-space-2',
  '--np-space-3',
  '--np-space-4',
  '--np-space-5',
  '--np-space-6',
  '--np-space-8',
  '--np-space-10',
  '--np-space-12',
  '--np-space-16',
  '--np-space-20',
];

const RADII: Token[] = [
  '--np-radius-xs',
  '--np-radius-sm',
  '--np-radius-md',
  '--np-radius-lg',
  '--np-radius-full',
];

const SHADOWS: Token[] = ['--np-shadow-pop', '--np-shadow-dialog', '--np-focus-ring'];

const MEASURES: Token[] = [
  '--np-nav-height',
  '--np-sidebar-width',
  '--np-sidebar-collapsed',
  '--np-content-max',
  '--np-page-gutter',
  '--np-row-height',
  '--np-row-height-dense',
  '--np-control-height-sm',
  '--np-control-height',
  '--np-control-height-lg',
  '--np-section-tick',
];

const DURATIONS: Token[] = ['--np-dur-fast', '--np-dur', '--np-dur-slow', '--np-dur-pulse'];

const SAMPLE_SENTENCE = 'Resolution time is 24.8 ms from 14 of 31 nodes';
const SAMPLE_TECHNICAL = '2001:db8::53 AS64500 192.0.2.0/24 v1.4.2';

function TokenText({ token, showValue = true }: { token: Token; showValue?: boolean }) {
  const value = useTokenValue(token);
  return (
    <span>
      <code className={cx('np-mono', styles.tokenName)}>{token}</code>
      {showValue ? <code className={cx('np-mono', styles.tokenValue)}>{value}</code> : null}
    </span>
  );
}

function Swatch({ token }: { token: Token }) {
  return (
    <li className={styles.swatch}>
      <span className={styles.swatchColor} style={{ background: `var(${token})` }} aria-hidden="true" />
      {/* The hatch is a pattern, its value is a long gradient. */}
      <TokenText token={token} showValue={token !== '--np-hatch'} />
    </li>
  );
}

function Colors() {
  return (
    <>
      {COLOR_GROUPS.map((group) => (
        <Variant key={group.label} label={group.label} layout="block">
          <ul className={styles.swatches}>
            {group.tokens.map((token) => (
              <Swatch key={token} token={token} />
            ))}
          </ul>
        </Variant>
      ))}
    </>
  );
}

function Typography() {
  return (
    <>
      <Variant label="--np-font-sans" layout="block">
        <div className={styles.scale}>
          {TEXT_SIZES.map((token) => (
            <div key={token} className={styles.scaleRow}>
              <TokenText token={token} />
              <span className={styles.typeSample} style={{ fontSize: `var(${token})` }}>
                {SAMPLE_SENTENCE}
              </span>
            </div>
          ))}
        </div>
      </Variant>
      <Variant label="--np-font-mono" layout="block">
        <div className={styles.scale}>
          {TEXT_SIZES.slice(0, 5).map((token) => (
            <div key={token} className={styles.scaleRow}>
              <TokenText token={token} />
              <span className={cx('np-mono', styles.typeSample)} style={{ fontSize: `var(${token})` }}>
                {SAMPLE_TECHNICAL}
              </span>
            </div>
          ))}
        </div>
      </Variant>
      <Variant label="weights" layout="block">
        <div className={styles.scale}>
          {WEIGHTS.map((token) => (
            <div key={token} className={styles.scaleRow}>
              <TokenText token={token} />
              <span
                className={styles.typeSample}
                style={{ fontSize: 'var(--np-text-lg)', fontWeight: `var(${token})` }}
              >
                {SAMPLE_SENTENCE}
              </span>
            </div>
          ))}
        </div>
      </Variant>
      <Variant label="heading" layout="block">
        <span
          className={styles.typeSample}
          style={{
            fontFamily: 'var(--np-font-display)',
            fontSize: 'var(--np-text-2xl)',
            fontWeight: 'var(--np-weight-medium)',
            letterSpacing: 'var(--np-tracking-tight)',
          }}
        >
          {SAMPLE_SENTENCE}
        </span>
      </Variant>
    </>
  );
}

function Spacing() {
  return (
    <div className={styles.scale}>
      {SPACES.map((token) => (
        <div key={token} className={styles.scaleRow}>
          <TokenText token={token} />
          <span className={styles.spaceBar} style={{ width: `var(${token})` }} aria-hidden="true" />
        </div>
      ))}
    </div>
  );
}

function Radii() {
  return (
    <div className={styles.row}>
      {RADII.map((token) => (
        <span key={token} className={styles.sample}>
          <span className={styles.box} style={{ borderRadius: `var(${token})` }} aria-hidden="true" />
          <TokenText token={token} />
        </span>
      ))}
    </div>
  );
}

function Elevation() {
  return (
    <div className={styles.row}>
      {SHADOWS.map((token) => (
        <span key={token} className={styles.sample}>
          <span className={styles.shadowBox} style={{ boxShadow: `var(${token})` }} aria-hidden="true" />
          <TokenText token={token} showValue={false} />
        </span>
      ))}
    </div>
  );
}

function Measures() {
  return (
    <ul className={styles.swatches}>
      {MEASURES.map((token) => (
        <li key={token}>
          <TokenText token={token} />
        </li>
      ))}
    </ul>
  );
}

function Motion() {
  const reduced = usePrefersReducedMotion();
  return (
    <>
      <Variant label="durations" layout="block">
        <ul className={styles.swatches}>
          {DURATIONS.map((token) => (
            <li key={token}>
              <TokenText token={token} />
            </li>
          ))}
        </ul>
      </Variant>
      <Variant label="usePrefersReducedMotion()">
        <code className={cx('np-mono', styles.readout)}>{String(reduced)}</code>
      </Variant>
    </>
  );
}

function Utilities() {
  return (
    <>
      <Variant label=".np-mono">
        <span className="np-mono">{SAMPLE_TECHNICAL}</span>
      </Variant>
      <Variant label=".np-label">
        <span className="np-label">Resolution time</span>
      </Variant>
      <Variant label=".np-visually-hidden">
        <span>
          <span aria-hidden="true">AS64500</span>
          <span className="np-visually-hidden">Autonomous system 64500</span>
        </span>
      </Variant>
    </>
  );
}

function LogoExample() {
  const brand = useBrandName();
  return (
    <>
      <Variant label="size">
        {SIZES.map((size) => (
          <Sample key={size} caption={size}>
            <Logo name={brand} size={size} />
          </Sample>
        ))}
      </Variant>
      <Variant label="suffix">
        <Logo name={brand} suffix="Operations" />
      </Variant>
      <Variant label="markOnly">
        <Logo name={brand} markOnly />
      </Variant>
      <Variant label="href">
        <Logo name={brand} href="#c-logo" />
      </Variant>
    </>
  );
}

function PulseMarkExample() {
  return (
    <>
      <Variant label="size">
        {[14, 20, 28, 40].map((size) => (
          <Sample key={size} caption={String(size)}>
            <PulseMark size={size} />
          </Sample>
        ))}
      </Variant>
      <Variant label="quiet">
        <PulseMark quiet />
      </Variant>
      <Variant label="label">
        <PulseMark label="live" />
      </Variant>
    </>
  );
}

export const foundations: SectionDef = {
  id: 'foundations',
  title: 'Foundations',
  examples: [
    { name: 'Colors', entry: 'css', Component: Colors },
    { name: 'Typography', entry: 'css', Component: Typography },
    { name: 'Spacing', entry: 'css', Component: Spacing },
    { name: 'Radii', entry: 'css', Component: Radii },
    { name: 'Elevation', entry: 'css', Component: Elevation },
    { name: 'Measures', entry: 'css', Component: Measures },
    { name: 'Motion', entry: 'css', Component: Motion },
    { name: 'Utilities', entry: 'css', Component: Utilities },
    { name: 'Logo', Component: LogoExample },
    { name: 'PulseMark', Component: PulseMarkExample },
  ],
};
