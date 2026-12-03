import type { CSSProperties } from 'react';

import { cx } from '../../utils/cx';
import styles from './Skeleton.module.css';

export interface SkeletonProps {
  /** text: one line of the current font size. block: a rectangle with explicit size. */
  variant?: 'text' | 'block';
  /** CSS length or px number. Text lines default to 100 %. */
  width?: number | string;
  height?: number | string;
  className?: string;
}

/**
 * Placeholder with the size of the content that is loading, so nothing jumps when it arrives.
 * Hidden from assistive technology: put aria-busy on the region that loads.
 */
export function Skeleton({ variant = 'text', width, height, className }: SkeletonProps) {
  const style: CSSProperties = {};
  if (width !== undefined) style.width = width;
  if (height !== undefined) style.height = height;
  return <span className={cx(styles.skeleton, styles[variant], className)} style={style} aria-hidden="true" />;
}
