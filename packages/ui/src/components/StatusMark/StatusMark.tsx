import type { NodeStatus, ObservedState } from '@netpulse/api-client/types';

import { cx } from '../../utils/cx';
import styles from './StatusMark.module.css';

export type StatusMarkSize = 'sm' | 'md' | 'lg';

/**
 * The shapes. Each state has its own, so a state is never carried by color alone:
 *
 *   circle          operational, online
 *   triangle        degraded
 *   diamond         outage, offline
 *   ring            unknown, pending (dashed)
 *   hatched circle  insufficient data
 *   square outline  maintenance
 *   half circle     updating
 *   triangle outline quarantined
 *   cross           revoked
 *   bar             retired
 */
type Shape =
  | 'circle'
  | 'triangle'
  | 'diamond'
  | 'ring'
  | 'ring-dashed'
  | 'hatched'
  | 'square-outline'
  | 'half'
  | 'triangle-outline'
  | 'cross'
  | 'bar';

type Tone = 'ok' | 'warn' | 'crit' | 'info' | 'unknown';

const OBSERVED: Record<ObservedState, { shape: Shape; tone: Tone }> = {
  operational: { shape: 'circle', tone: 'ok' },
  degraded: { shape: 'triangle', tone: 'warn' },
  outage: { shape: 'diamond', tone: 'crit' },
  unknown: { shape: 'ring', tone: 'unknown' },
  insufficient_data: { shape: 'hatched', tone: 'unknown' },
};

const NODE: Record<NodeStatus, { shape: Shape; tone: Tone }> = {
  online: { shape: 'circle', tone: 'ok' },
  degraded: { shape: 'triangle', tone: 'warn' },
  offline: { shape: 'diamond', tone: 'crit' },
  pending: { shape: 'ring-dashed', tone: 'unknown' },
  maintenance: { shape: 'square-outline', tone: 'info' },
  updating: { shape: 'half', tone: 'info' },
  quarantined: { shape: 'triangle-outline', tone: 'warn' },
  revoked: { shape: 'cross', tone: 'crit' },
  retired: { shape: 'bar', tone: 'unknown' },
};

function ShapePath({ shape }: { shape: Shape }) {
  switch (shape) {
    case 'circle':
      return <circle cx="6" cy="6" r="4" fill="currentColor" />;
    case 'triangle':
      return <path d="M6 1.4 11 10.4H1Z" fill="currentColor" />;
    case 'diamond':
      return <path d="M6 0.8 11.2 6 6 11.2 0.8 6Z" fill="currentColor" />;
    case 'ring':
      return <circle cx="6" cy="6" r="3.75" fill="none" stroke="currentColor" strokeWidth="1.5" />;
    case 'ring-dashed':
      return (
        <circle
          cx="6"
          cy="6"
          r="3.75"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeDasharray="2.2 1.73"
        />
      );
    case 'hatched':
      return (
        <g fill="none" stroke="currentColor" strokeLinecap="round">
          <circle cx="6" cy="6" r="4.4" strokeWidth="1" />
          <path d="M3.5 8.5 8.5 3.5M5.6 9.6 9.6 5.6M2.4 6.4 6.4 2.4" strokeWidth="0.9" />
        </g>
      );
    case 'square-outline':
      return (
        <rect x="2.25" y="2.25" width="7.5" height="7.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
      );
    case 'half':
      return (
        <g>
          <circle cx="6" cy="6" r="3.75" fill="none" stroke="currentColor" strokeWidth="1.5" />
          <path d="M6 2.25A3.75 3.75 0 0 1 6 9.75Z" fill="currentColor" />
        </g>
      );
    case 'triangle-outline':
      return (
        <path
          d="M6 2.6 10 9.7H2Z"
          fill="none"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeLinejoin="round"
        />
      );
    case 'cross':
      return (
        <path d="M2.5 2.5 9.5 9.5M9.5 2.5 2.5 9.5" stroke="currentColor" strokeWidth="1.75" strokeLinecap="round" />
      );
    case 'bar':
      return <rect x="2" y="5" width="8" height="2" fill="currentColor" />;
  }
}

interface BaseProps {
  size?: StatusMarkSize;
  /**
   * Accessible name. Leave it out when the state is written next to the mark (StatusText does
   * that). Set it when the mark stands alone, e.g. in a dense table column.
   */
  label?: string;
  className?: string;
}

export interface StatusMarkProps extends BaseProps {
  /** One of the five observed states. */
  state: ObservedState;
}

export interface NodeStatusMarkProps extends BaseProps {
  status: NodeStatus;
}

function Mark({
  shape,
  tone,
  size = 'md',
  label,
  className,
  value,
}: BaseProps & { shape: Shape; tone: Tone; value: string }) {
  return (
    <svg
      className={cx(styles.mark, styles[size], styles[tone], className)}
      viewBox="0 0 12 12"
      data-state={value}
      data-shape={shape}
      focusable="false"
      {...(label ? { role: 'img', 'aria-label': label } : { 'aria-hidden': true })}
    >
      <ShapePath shape={shape} />
    </svg>
  );
}

/** The mark of an observed state: shape and color together. */
export function StatusMark({ state, ...rest }: StatusMarkProps) {
  const spec = OBSERVED[state] ?? OBSERVED.unknown;
  return <Mark {...rest} {...spec} value={state} />;
}

/** The mark of a node status. Same idea, with the extra lifecycle states of a node. */
export function NodeStatusMark({ status, ...rest }: NodeStatusMarkProps) {
  const spec = NODE[status] ?? NODE.pending;
  return <Mark {...rest} {...spec} value={status} />;
}
