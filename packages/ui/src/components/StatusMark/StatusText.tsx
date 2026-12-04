'use client';

import type { NodeStatus, ObservedState } from '@netpulse/api-client/types';
import { useSharedT } from '@netpulse/i18n/react';

import { cx } from '../../utils/cx';
import { NodeStatusMark, StatusMark, type StatusMarkSize } from './StatusMark';
import styles from './StatusText.module.css';

interface BaseProps {
  size?: StatusMarkSize;
  /** Start the word with a capital letter, for use as a heading or at the start of a line. */
  capitalize?: boolean;
  /** Dim the word, e.g. in secondary table columns. */
  quiet?: boolean;
  className?: string;
}

export interface StatusTextProps extends BaseProps {
  state: ObservedState;
}

export interface NodeStatusTextProps extends BaseProps {
  status: NodeStatus;
}

function capitalizeFirst(text: string): string {
  return text.charAt(0).toLocaleUpperCase() + text.slice(1);
}

/**
 * Mark and word of an observed state. The words are fixed: operational, degraded, outage,
 * unknown, insufficient data.
 */
export function StatusText({ state, size = 'md', capitalize, quiet, className }: StatusTextProps) {
  const t = useSharedT();
  const word = t.dynamic(`state.observed.${state}`, undefined, state);
  return (
    <span className={cx(styles.root, styles[size], quiet && styles.quiet, className)} data-state={state}>
      <StatusMark state={state} size={size} />
      <span>{capitalize ? capitalizeFirst(word) : word}</span>
    </span>
  );
}

/** Mark and word of a node status. */
export function NodeStatusText({ status, size = 'md', capitalize, quiet, className }: NodeStatusTextProps) {
  const t = useSharedT();
  const word = t.dynamic(`state.node.${status}`, undefined, status);
  return (
    <span className={cx(styles.root, styles[size], quiet && styles.quiet, className)} data-state={status}>
      <NodeStatusMark status={status} size={size} />
      <span>{capitalize ? capitalizeFirst(word) : word}</span>
    </span>
  );
}
