import { cx } from '../../utils/cx';
import styles from './Logo.module.css';

export interface PulseMarkProps {
  /** Edge length in px. Default 20. */
  size?: number;
  /** Accessible name. Omit when the mark is decorative or next to its meaning. */
  label?: string;
  /** Uses the text color instead of the accent, e.g. on the stale state. */
  quiet?: boolean;
  className?: string;
}

/** Path of the pulse mark on a 24 x 24 grid. Shared with the icon generator. */
export const PULSE_MARK_PATH = 'M2 12.5h4.6l2.1-6.2 4 12.4 3.1-9.6 1.7 3.4H22';

/**
 * The pulse mark: a short waveform. It is the logo mark and the sign for "live".
 */
export function PulseMark({ size = 20, label, quiet, className }: PulseMarkProps) {
  return (
    <svg
      className={cx(styles.mark, quiet && styles.quiet, className)}
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      focusable="false"
      {...(label ? { role: 'img', 'aria-label': label } : { 'aria-hidden': true })}
    >
      <path
        d={PULSE_MARK_PATH}
        stroke="currentColor"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}
