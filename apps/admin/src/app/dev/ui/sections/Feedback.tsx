'use client';

import { useState } from 'react';

import {
  Banner,
  Button,
  cx,
  DemoBanner,
  DemoTag,
  EmptyState,
  ErrorState,
  Skeleton,
  toast,
  TOAST_TIMEOUT_MS,
  useToast,
  type BannerTone,
  type ToastTone,
} from '@netpulse/ui';

import { PROBLEM_FORBIDDEN, PROBLEM_UNAVAILABLE } from '../fixtures';
import { Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const TONES: BannerTone[] = ['neutral', 'info', 'ok', 'warn', 'crit'];

const BANNER_TEXT: Record<BannerTone, string> = {
  neutral: 'The plan was changed 4 minutes ago. Nodes pick it up with their next heartbeat.',
  info: 'Agent 1.4.2 is available on the stable channel.',
  ok: 'All 214 nodes run the current plan.',
  warn: 'Ingest lag is 4 minutes. Figures on this page are delayed.',
  crit: 'ClickHouse does not answer. Results are queued and not stored.',
};

const TOAST_TEXT: Record<ToastTone, { title: string; description?: string }> = {
  neutral: { title: 'Plan refresh requested' },
  info: { title: 'Agent 1.4.2 is available', description: 'Stable channel, released today.' },
  ok: { title: 'Target saved' },
  warn: { title: 'Saved with a warning', description: 'The target answers on IPv4 only.' },
  crit: { title: 'Could not save the target', description: 'The API answered with status 503.' },
};

function BannerExample() {
  const [dismissed, setDismissed] = useState(false);
  return (
    <>
      <Variant label="tone" layout="block">
        {TONES.map((tone) => (
          <Banner key={tone} tone={tone}>
            {BANNER_TEXT[tone]}
          </Banner>
        ))}
      </Variant>
      <Variant label="title, actions" layout="block">
        <Banner
          tone="warn"
          title="3 nodes wait for review"
          actions={
            <Button size="sm" href="#c-banner">
              Review
            </Button>
          }
        >
          New nodes do not measure before they are validated.
        </Banner>
      </Variant>
      <Variant label="onDismiss" layout="block">
        {dismissed ? (
          <Button size="sm" variant="ghost" onPress={() => setDismissed(false)}>
            Show the banner again
          </Button>
        ) : (
          <Banner tone="info" onDismiss={() => setDismissed(true)}>
            Saved views are shared with every operator of this installation.
          </Banner>
        )}
      </Variant>
    </>
  );
}

function ToastExample() {
  const toasts = useToast();
  const [last, setLast] = useState<string | null>(null);
  return (
    <>
      <Variant label="tone">
        {TONES.map((tone) => (
          <Button key={tone} size="sm" onPress={() => toast.show({ ...TOAST_TEXT[tone], tone })}>
            {tone}
          </Button>
        ))}
      </Variant>
      <Variant label="toast.ok(), toast.error()">
        <Button size="sm" onPress={() => toast.ok('Node resumed', 'fra-02.probe.example measures again.')}>
          toast.ok
        </Button>
        <Button
          size="sm"
          onPress={() => toast.error('Could not resume the node', 'The API answered with status 503.')}
        >
          toast.error
        </Button>
      </Variant>
      <Variant label="action">
        <Button
          size="sm"
          onPress={() =>
            toast.show({
              title: 'View deleted',
              tone: 'ok',
              action: { label: 'Undo', onAction: () => toast.show({ title: 'View restored' }) },
            })
          }
        >
          With action
        </Button>
      </Variant>
      <Variant label="timeout: 0, useToast().dismiss(id)">
        <Button
          size="sm"
          onPress={() => setLast(toasts.show({ title: 'Export is running', description: 'Stays until dismissed.', timeout: 0 }))}
        >
          Show persistent
        </Button>
        <Button
          size="sm"
          variant="ghost"
          isDisabled={last === null}
          onPress={() => {
            if (last !== null) toasts.dismiss(last);
            setLast(null);
          }}
        >
          Dismiss it
        </Button>
      </Variant>
      <Variant label="TOAST_TIMEOUT_MS">
        <code className={cx('np-mono', styles.readout)}>{TOAST_TIMEOUT_MS}</code>
      </Variant>
    </>
  );
}

function EmptyStateExample() {
  return (
    <>
      <Variant label="default" layout="block">
        <EmptyState />
      </Variant>
      <Variant label="title, description, action" layout="block">
        <EmptyState
          title="No open incidents"
          description="The correlation engine opened no incident in the last 24 hours."
          action={
            <Button size="sm" href="#c-emptystate">
              All incidents
            </Button>
          }
        />
      </Variant>
      <Variant label="compact" layout="block">
        <EmptyState compact title="No routing events" description="Nothing notable in BGP data since midnight UTC." />
      </Variant>
    </>
  );
}

function ErrorStateExample() {
  return (
    <>
      <Variant label="problem, onRetry" layout="block">
        <ErrorState problem={PROBLEM_UNAVAILABLE} onRetry={() => toast.show({ title: 'Retry requested' })} />
      </Variant>
      <Variant label="problem without detail" layout="block">
        <ErrorState problem={PROBLEM_FORBIDDEN} />
      </Variant>
      <Variant label="title, description, action" layout="block">
        <ErrorState
          title="The session could not be checked"
          description="Sign in again to continue."
          action={
            <Button size="sm" variant="primary" href="#c-errorstate">
              Sign in
            </Button>
          }
        />
      </Variant>
      <Variant label="compact" layout="block">
        <ErrorState compact onRetry={() => toast.show({ title: 'Retry requested' })} />
      </Variant>
    </>
  );
}

function SkeletonExample() {
  return (
    <>
      <Variant label='variant="text"' layout="block">
        <div className={styles.field} aria-busy="true">
          <Skeleton />
          <Skeleton width="72%" />
          <Skeleton width={120} />
        </div>
      </Variant>
      <Variant label='variant="block"' layout="block">
        <div className={cx(styles.fieldWide, styles.block)} aria-busy="true">
          <Skeleton variant="block" />
          <Skeleton variant="block" height={120} />
        </div>
      </Variant>
    </>
  );
}

function DemoBannerExample() {
  return <DemoBanner />;
}

function DemoTagExample() {
  return (
    <Variant label="meta.demo === true">
      <span>Availability, last 24 hours</span>
      <DemoTag />
    </Variant>
  );
}

export const feedback: SectionDef = {
  id: 'feedback',
  title: 'Feedback and states',
  examples: [
    { name: 'Banner', Component: BannerExample },
    { name: 'toast', Component: ToastExample },
    { name: 'EmptyState', Component: EmptyStateExample },
    { name: 'ErrorState', Component: ErrorStateExample },
    { name: 'Skeleton', Component: SkeletonExample },
    { name: 'DemoBanner', Component: DemoBannerExample },
    { name: 'DemoTag', Component: DemoTagExample },
  ],
};
