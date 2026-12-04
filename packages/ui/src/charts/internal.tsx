import type { ValueParts } from '@netpulse/i18n';

import { SERIES_COLORS, seriesDash } from './scale';
import shared from './shared.module.css';

/** The short line sample in legends and tooltips. Its color follows the series, not its rank. */
export function SeriesKey({ index }: { index: number }) {
  return (
    <svg
      className={shared.key}
      data-color={index < SERIES_COLORS ? index + 1 : undefined}
      viewBox="0 0 14 8"
      aria-hidden="true"
      focusable="false"
    >
      <line
        x1="0"
        y1="4"
        x2="14"
        y2="4"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeDasharray={seriesDash(index)?.join(' ')}
      />
    </svg>
  );
}

/** A value with its unit set apart, smaller and dimmer. */
export function ValueText({ parts }: { parts: ValueParts }) {
  return (
    <>
      {parts.value}
      {parts.unit ? <span className={shared.unit}>{parts.unit}</span> : null}
    </>
  );
}
