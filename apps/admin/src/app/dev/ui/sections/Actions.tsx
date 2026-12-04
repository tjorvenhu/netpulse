'use client';

import { ArrowRight, Download, Pause, Pencil, Plus, RefreshCw, Settings, Trash2 } from 'lucide-react';
import { useState } from 'react';

import {
  Button,
  cx,
  IconButton,
  isExternalHref,
  Link,
  Tooltip,
  type ButtonVariant,
} from '@netpulse/ui';

import { SIZES } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const BUTTON_VARIANTS: ButtonVariant[] = ['primary', 'secondary', 'outline', 'ghost', 'danger'];
const ICON_VARIANTS = ['ghost', 'secondary'] as const;
const HREFS = ['/nodes', '#c-link', 'https://docs.example/agent', 'mailto:noc@netpulse.example'];

function ButtonExample() {
  const [loading, setLoading] = useState(true);
  return (
    <>
      {BUTTON_VARIANTS.map((variant) => (
        <Variant key={variant} label={`variant="${variant}"`}>
          {SIZES.map((size) => (
            <Button key={size} variant={variant} size={size}>
              Size {size}
            </Button>
          ))}
          <Button variant={variant} isDisabled>
            Disabled
          </Button>
          <Button variant={variant} loading={loading}>
            Loading
          </Button>
        </Variant>
      ))}
      <Variant label="loading">
        <Button size="sm" variant="ghost" onPress={() => setLoading((current) => !current)}>
          {loading ? 'Stop loading' : 'Start loading'}
        </Button>
      </Variant>
      <Variant label="iconStart, iconEnd">
        <Button variant="primary" iconStart={<Plus />}>
          Add target
        </Button>
        <Button iconStart={<RefreshCw />}>Refresh plan</Button>
        <Button variant="ghost" iconEnd={<ArrowRight />}>
          All incidents
        </Button>
        <Button variant="danger" size="sm" iconStart={<Trash2 />}>
          Revoke
        </Button>
      </Variant>
      <Variant label="href">
        <Button href="#c-button" variant="outline">
          Join network
        </Button>
        <Button href="https://docs.example/agent" iconEnd={<ArrowRight />}>
          Agent documentation
        </Button>
      </Variant>
      <Variant label="fullWidth" layout="block">
        <div className={styles.field}>
          <Button variant="primary" fullWidth>
            Sign in
          </Button>
        </div>
      </Variant>
    </>
  );
}

function IconButtonExample() {
  const [paused, setPaused] = useState(false);
  return (
    <>
      {ICON_VARIANTS.map((variant) => (
        <Variant key={variant} label={`variant="${variant}"`}>
          {SIZES.map((size) => (
            <IconButton key={size} label={`Settings, size ${size}`} variant={variant} size={size}>
              <Settings />
            </IconButton>
          ))}
          <IconButton label="Settings, disabled" variant={variant} isDisabled>
            <Settings />
          </IconButton>
        </Variant>
      ))}
      <Variant label="active">
        <IconButton
          label="Pause measurements"
          active={paused}
          aria-pressed={paused}
          onPress={() => setPaused((current) => !current)}
        >
          <Pause />
        </IconButton>
      </Variant>
      <Variant label="with Tooltip">
        <Tooltip content="Edit node">
          <IconButton label="Edit node">
            <Pencil />
          </IconButton>
        </Tooltip>
        <Tooltip content="Export CSV">
          <IconButton label="Export CSV" variant="secondary">
            <Download />
          </IconButton>
        </Tooltip>
      </Variant>
    </>
  );
}

function LinkExample() {
  return (
    <>
      <Variant label='variant="inline"'>
        <span>
          Resolution time is measured by <Link href="#c-link">214 nodes</Link> in 61 networks.
        </span>
      </Variant>
      <Variant label='variant="quiet"'>
        <Link href="#c-link" variant="quiet">
          fra-01.probe.example
        </Link>
      </Variant>
      <Variant label='variant="plain"'>
        <Link href="#c-link" variant="plain">
          Example Transit
        </Link>
      </Variant>
      <Variant label="mono">
        <Link href="#c-link" mono>
          AS64496
        </Link>
        <Link href="#c-link" variant="quiet" mono>
          192.0.2.0/24
        </Link>
      </Variant>
      <Variant label="external href">
        <Link href="https://docs.example/agent">Agent documentation</Link>
      </Variant>
      <Variant label="isExternalHref()" layout="stack">
        {HREFS.map((href) => (
          <code key={href} className={cx('np-mono', styles.readout)}>
            {href}: {String(isExternalHref(href))}
          </code>
        ))}
      </Variant>
    </>
  );
}

export const actions: SectionDef = {
  id: 'actions',
  title: 'Actions',
  examples: [
    { name: 'Button', Component: ButtonExample },
    { name: 'IconButton', Component: IconButtonExample },
    { name: 'Link', Component: LinkExample },
  ],
};
