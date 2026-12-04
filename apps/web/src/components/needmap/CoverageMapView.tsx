'use client';

import { useMemo, useState } from 'react';

import type {
  CoverageCountry,
  CoverageNeed,
  NeedLevel as NeedLevelValue,
} from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import { NeedLevel } from '@netpulse/ui';

import { NeedPlace } from '@/components/community/NeedPlace';
import { useT } from '@/i18n/client';

import styles from './coverage.module.css';

export interface CoverageMapViewProps {
  /** Outlines with the country name, named on the server so the HTML matches after hydration. */
  outlines: { code: string; d: string; name: string }[];
  viewBox: { x: number; y: number; width: number; height: number };
  countries: CoverageCountry[];
  needs: CoverageNeed[];
}

const NO_DATA_FILL = { fill: 'url(#coverage-no-data)' };
const LEVELS: NeedLevelValue[] = ['none', 'low', 'medium', 'high', 'critical'];
const MARK_RADIUS: Record<Exclude<NeedLevelValue, 'none'>, number> = {
  low: 1.1,
  medium: 1.5,
  high: 1.9,
  critical: 2.4,
};

type Focus =
  | { kind: 'country'; country: CoverageCountry; name: string }
  | { kind: 'need'; need: CoverageNeed }
  | null;

/**
 * Flat world map of the coverage needs. Countries are shaded by their need level, open needs
 * sit as rings at the center of their country or region. Nothing here is finer than that: the
 * API gives no node positions for this view, and the map shows none.
 */
export function CoverageMapView({ outlines, viewBox, countries, needs }: CoverageMapViewProps) {
  const t = useT();
  const fmt = useFormatters();
  const [focus, setFocus] = useState<Focus>(null);

  const byCode = useMemo(
    () => new Map(countries.map((country) => [country.code, country])),
    [countries],
  );
  const marks = useMemo(
    () =>
      needs
        .filter(
          (need): need is CoverageNeed & { lat: number; lon: number } =>
            need.lat !== null && need.lon !== null,
        )
        // Highest need last, so it is drawn on top.
        .sort((a, b) => LEVELS.indexOf(a.level) - LEVELS.indexOf(b.level)),
    [needs],
  );

  const countryText = (country: CoverageCountry, name: string) =>
    country.suppressed
      ? t('coverage.map.tooltipCountryWithheld', { country: name, level: t(`state.need.${country.need_level}`) })
      : t('coverage.map.tooltipCountry', {
          country: name,
          level: t(`state.need.${country.need_level}`),
          nodes: fmt.integer(country.nodes_online),
          wanted: fmt.integer(country.nodes_wanted),
        });

  return (
    <figure className={styles.figure}>
      <svg
        className={styles.map}
        viewBox={`${viewBox.x} ${viewBox.y} ${viewBox.width} ${viewBox.height}`}
        role="img"
        aria-label={t('coverage.map.label')}
        onMouseLeave={() => setFocus(null)}
      >
        <defs>
          <pattern
            id="coverage-no-data"
            width="2"
            height="2"
            patternUnits="userSpaceOnUse"
            patternTransform="rotate(45)"
          >
            <line x1="0" y1="0" x2="0" y2="2" className={styles.hatch} />
          </pattern>
        </defs>
        <rect
          x={viewBox.x}
          y={viewBox.y}
          width={viewBox.width}
          height={viewBox.height}
          className={styles.sea}
        />
        <g>
          {outlines.map((outline) => {
            const country = byCode.get(outline.code);
            return (
              <path
                key={outline.code}
                d={outline.d}
                className={styles.country}
                data-need={country?.need_level ?? 'unknown'}
                style={country ? undefined : NO_DATA_FILL}
                onMouseEnter={() =>
                  setFocus(country ? { kind: 'country', country, name: outline.name } : null)
                }
              >
                <title>
                  {country
                    ? countryText(country, outline.name)
                    : `${outline.name}: ${t('coverage.map.noData')}`}
                </title>
              </path>
            );
          })}
        </g>
        <g>
          {marks.map((need) => (
            <circle
              key={need.id}
              cx={need.lon + 180}
              cy={90 - need.lat}
              r={MARK_RADIUS[need.level]}
              className={styles.mark}
              data-level={need.level}
              onMouseEnter={() => setFocus({ kind: 'need', need })}
            >
              <title>{`${t(`state.need.${need.level}`)}: ${t(`state.needReason.${need.reason_code}`)}`}</title>
            </circle>
          ))}
        </g>
      </svg>

      <figcaption className={styles.caption}>
        <p className={styles.readout} aria-live="polite">
          {focus?.kind === 'country' ? (
            countryText(focus.country, focus.name)
          ) : focus?.kind === 'need' ? (
            <>
              <NeedLevel level={focus.need.level} /> <NeedPlace need={focus.need} />,{' '}
              {t(`state.needReason.${focus.need.reason_code}`)}
            </>
          ) : (
            t('coverage.map.hint')
          )}
        </p>
        <div className={styles.legend}>
          <span className={styles.legendTitle}>{t('coverage.map.legend')}</span>
          <ul className={styles.legendList}>
            {LEVELS.map((level) => (
              <li key={level}>
                <svg className={styles.swatch} viewBox="0 0 12 12" aria-hidden="true">
                  <rect
                    x="0.5"
                    y="0.5"
                    width="11"
                    height="11"
                    className={styles.country}
                    data-need={level}
                  />
                </svg>
                <NeedLevel level={level} />
              </li>
            ))}
            <li>
              <svg className={styles.swatch} viewBox="0 0 12 12" aria-hidden="true">
                <rect
                  x="0.5"
                  y="0.5"
                  width="11"
                  height="11"
                  className={styles.country}
                  style={NO_DATA_FILL}
                />
              </svg>
              <span>{t('coverage.map.noData')}</span>
            </li>
            <li>
              <svg className={styles.swatch} viewBox="0 0 12 12" aria-hidden="true">
                <circle cx="6" cy="6" r="4" className={styles.mark} />
              </svg>
              <span>{t('coverage.map.needs')}</span>
            </li>
          </ul>
        </div>
      </figcaption>
    </figure>
  );
}
