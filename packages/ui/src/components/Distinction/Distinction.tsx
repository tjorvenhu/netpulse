'use client';

import type { AchievementCategory } from '@netpulse/api-client';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import styles from './Distinction.module.css';

export type DistinctionSize = 'sm' | 'md' | 'lg';

/** A category of the API, or 'milestone': the neutral mark for a key the catalog does not know. */
export type DistinctionCategory = AchievementCategory | 'milestone';

export interface DistinctionProps {
  /** Name of the distinction, already translated by the app. */
  name: string;
  /** Picks the line mark. */
  category: DistinctionCategory;
  /** 1 to 3 for graded distinctions (shown as I, II, III). 0 or undefined for single-grade ones. */
  grade?: number;
  /** Limited distinctions (founding, early adopter) get a double outline. Same color. */
  limited?: boolean;
  /** RFC 3339 time of the award. Shown at md and lg. */
  awardedAt?: string | null;
  /** The criteria in one sentence. Shown at lg. */
  description?: ReactNode;
  /** Not earned yet: dashed outline, dimmed mark. For catalog and progress views. */
  locked?: boolean;
  size?: DistinctionSize;
  className?: string;
}

const ROMAN = ['', 'I', 'II', 'III'] as const;

/** Line marks on a 24 x 24 grid, stroke only. One per category. */
function CategoryMark({ category }: { category: DistinctionCategory }) {
  switch (category) {
    case 'founding':
      // A survey benchmark: the fixed point everything else is measured from.
      return (
        <>
          <path d="M12 4.5 19.5 18.5H4.5Z" />
          <circle cx="12" cy="13.8" r="1.1" fill="currentColor" stroke="none" />
        </>
      );
    case 'coverage':
      // A graticule.
      return (
        <>
          <circle cx="12" cy="12" r="7.5" />
          <ellipse cx="12" cy="12" rx="3.2" ry="7.5" />
          <path d="M4.5 12h15" />
        </>
      );
    case 'network':
      // Three connected nodes.
      return (
        <>
          <circle cx="12" cy="6" r="1.9" />
          <circle cx="5.8" cy="17.2" r="1.9" />
          <circle cx="18.2" cy="17.2" r="1.9" />
          <path d="M11 7.7 6.8 15.5M13 7.7l4.2 7.8M7.7 17.2h8.6" />
        </>
      );
    case 'reliability':
      // A steady waveform.
      return <path d="M3.5 12.5h4l1.8-5 3.4 10 2.6-7.5 1.2 2.5h4" />;
    case 'quality':
      // A check inside calibration marks.
      return (
        <>
          <path d="M8 12.3 11 15.3 16.2 9" />
          <path d="M4.5 8.5v-4h4M19.5 8.5v-4h-4M4.5 15.5v4h4M19.5 15.5v4h-4" />
        </>
      );
    case 'longevity':
      // Growth rings.
      return (
        <>
          <circle cx="12" cy="12" r="1.6" />
          <path d="M16.6 12a4.6 4.6 0 1 1-2.3-4" />
          <path d="M19.8 12a7.8 7.8 0 1 1-3.9-6.75" />
        </>
      );
    case 'milestone':
      // A milestone.
      return (
        <>
          <path d="M8 19.5V9a4 4 0 0 1 8 0v10.5" />
          <path d="M5 19.5h14M10.4 12.5h3.2" />
        </>
      );
  }
}

const SHIELD = 'M24 2.5 42.5 8.5V23c0 10.6-7.6 18.2-18.5 22.5C13.1 41.2 5.5 33.6 5.5 23V8.5Z';
const SHIELD_INNER = 'M24 6.2 39 11v12c0 8.8-6.1 15.1-15 18.8C15.1 38.1 9 31.8 9 23V11Z';

interface InsigniaProps {
  category: DistinctionCategory;
  grade: number;
  limited: boolean;
  locked: boolean;
}

/** The insignia alone: outline, line mark, grade strokes. 48 x 48 grid. */
function Insignia({ category, grade, limited, locked }: InsigniaProps) {
  const shield = category === 'founding';
  const hasGrade = grade >= 1 && grade <= 3;
  const dash = locked ? { strokeDasharray: '2.5 2.5' } : {};
  // Grade strokes: one, two or three short verticals under the mark, like an engraved numeral.
  const gradeXs = hasGrade
    ? Array.from({ length: grade }, (_, index) => 24 + (index - (grade - 1) / 2) * 4.5)
    : [];
  return (
    <svg className={styles.insignia} viewBox="0 0 48 48" fill="none" aria-hidden="true" focusable="false">
      <g className={styles.outline} strokeWidth="1.1" {...dash}>
        {shield ? <path d={SHIELD} /> : <circle cx="24" cy="24" r="22" />}
        {limited ? (
          shield ? (
            <path d={SHIELD_INNER} strokeWidth="0.8" />
          ) : (
            <circle cx="24" cy="24" r="18.8" strokeWidth="0.8" />
          )
        ) : null}
      </g>
      <g
        className={styles.glyph}
        transform={hasGrade ? 'translate(12 8.5)' : shield ? 'translate(12 10.5)' : 'translate(12 12)'}
        stroke="currentColor"
        strokeWidth="1.4"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <CategoryMark category={category} />
      </g>
      {gradeXs.length > 0 ? (
        <g className={styles.gradeMarks} stroke="currentColor" strokeWidth="1.3" strokeLinecap="square">
          {gradeXs.map((x) => (
            <path key={x} d={`M${x} 34v5`} />
          ))}
          <path d={`M${(gradeXs[0] ?? 24) - 1.6} 34h${(gradeXs.length - 1) * 4.5 + 3.2}`} strokeWidth="0.8" />
          <path d={`M${(gradeXs[0] ?? 24) - 1.6} 39h${(gradeXs.length - 1) * 4.5 + 3.2}`} strokeWidth="0.8" />
        </g>
      ) : null}
    </svg>
  );
}

/**
 * A distinction of a contributor, shown as a small insignia: a monochrome line mark inside a
 * thin ring (a shield for founding distinctions), the name in small capitals, the grade as a
 * Roman numeral, the date. It reads as an engraved mark of recognition, not as a game badge:
 * one color, no fill, no gradient. Limited distinctions differ by a double outline only.
 */
export function Distinction({
  name,
  category,
  grade = 0,
  limited = false,
  awardedAt,
  description,
  locked = false,
  size = 'md',
  className,
}: DistinctionProps) {
  const t = useSharedT();
  const fmt = useFormatters();
  const numeral = ROMAN[grade] ?? '';
  const date = awardedAt ? fmt.date(awardedAt) : null;
  const titleParts = [
    name + (numeral ? ` ${numeral}` : ''),
    limited ? t('ui.distinction.limited') : '',
    locked ? t('ui.distinction.locked') : date ? t('ui.distinction.awarded', { date }) : '',
  ].filter(Boolean);

  return (
    <div
      className={cx(styles.root, styles[size], locked && styles.locked, className)}
      data-limited={limited || undefined}
      data-category={category}
      title={size === 'sm' ? titleParts.join('. ') : undefined}
    >
      <Insignia category={category} grade={grade} limited={limited} locked={locked} />
      <div className={styles.text}>
        <div className={styles.name}>
          <span>{name}</span>
          {numeral ? (
            <span className={styles.numeral}>
              <span aria-hidden="true">{numeral}</span>
              <span className="np-visually-hidden">{t('ui.distinction.grade', { grade })}</span>
            </span>
          ) : null}
        </div>
        {size !== 'sm' && (date || locked) ? (
          <div className={styles.date}>
            {locked ? t('ui.distinction.locked') : date}
          </div>
        ) : null}
        {size !== 'sm' && limited ? (
          <span className="np-visually-hidden">{t('ui.distinction.limited')}</span>
        ) : null}
        {size === 'lg' && description ? <p className={styles.description}>{description}</p> : null}
      </div>
    </div>
  );
}

export interface DistinctionListItem extends Omit<DistinctionProps, 'size' | 'className'> {
  id: string;
}

export interface DistinctionListProps {
  items: DistinctionListItem[];
  size?: DistinctionSize;
  /** Shown when the list is empty. Default "No distinctions yet". */
  emptyLabel?: string;
  /** Shows at most this many and then "n more". For table cells, where a wrapping row would overflow. */
  max?: number;
  'aria-label'?: string;
  className?: string;
}

/** Several distinctions: a wrapping row at sm, a grid at md, a list with rules at lg. */
export function DistinctionList({
  items,
  size = 'md',
  emptyLabel,
  max,
  'aria-label': ariaLabel,
  className,
}: DistinctionListProps) {
  const t = useSharedT();
  if (items.length === 0) {
    return <p className={cx(styles.empty, className)}>{emptyLabel ?? t('ui.distinction.empty')}</p>;
  }
  const shown = max === undefined ? items : items.slice(0, max);
  const hidden = items.length - shown.length;
  return (
    <ul className={cx(styles.list, styles[`list-${size}`], className)} aria-label={ariaLabel}>
      {shown.map(({ id, ...item }) => (
        <li key={id}>
          <Distinction {...item} size={size} />
        </li>
      ))}
      {hidden > 0 ? <li className={styles.more}>{t('ui.distinction.more', { count: hidden })}</li> : null}
    </ul>
  );
}
