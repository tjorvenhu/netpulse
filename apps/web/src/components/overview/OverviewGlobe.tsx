'use client';

import { useEffect, useMemo, useRef } from 'react';

import type { GlobeData } from '@netpulse/api-client';
import type { CellActivity, EntityRef, GlobeEntity, GlobeHandle } from '@netpulse/globe';
import { localizeTitles } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import { Combobox, SegmentedControl, type SelectItem } from '@netpulse/ui';

import { SiteGlobe } from '@/components/globe/SiteGlobe';
import { useT } from '@/i18n/client';

import styles from './OverviewGlobe.module.css';

export const GLOBE_WINDOWS = ['live', '1h', '6h', '24h'] as const;
export type GlobeWindow = (typeof GLOBE_WINDOWS)[number];

export interface OverviewGlobeProps {
  data: GlobeData | undefined;
  /** Newest measurement behind `data`, for the data age in the readout. */
  dataTime: string | null | undefined;
  /** The moment shown when a past window is selected. */
  replayAt: string | null;
  window: GlobeWindow;
  onWindowChange: (window: GlobeWindow) => void;
  activity: readonly CellActivity[];
  selectedCountry: string | null;
  onSelectCountry: (code: string | null) => void;
  demo: boolean | undefined;
  loading: boolean;
}

/**
 * Center of a country for the camera: the mean position of its probe cells, weighted by nodes.
 * Without cells there is no position to fly to and the camera stays.
 */
export function countryCenter(data: GlobeData | undefined, code: string): { lat: number; lon: number } | null {
  if (!data) return null;
  let weight = 0;
  let lat = 0;
  let x = 0;
  let y = 0;
  for (const cell of data.cells) {
    if (cell.country !== code) continue;
    const w = Math.max(1, cell.nodes);
    weight += w;
    lat += cell.lat * w;
    x += Math.cos((cell.lon * Math.PI) / 180) * w;
    y += Math.sin((cell.lon * Math.PI) / 180) * w;
  }
  if (weight === 0) {
    const incident = data.incidents.find((entry) => entry.countries.includes(code) && entry.lat !== null && entry.lon !== null);
    return incident && incident.lat !== null && incident.lon !== null ? { lat: incident.lat, lon: incident.lon } : null;
  }
  return { lat: lat / weight, lon: (Math.atan2(y, x) * 180) / Math.PI };
}

/** The globe of the overview with the time window and the country highlight above it. */
export function OverviewGlobe({
  data,
  dataTime,
  replayAt,
  window,
  onWindowChange,
  activity,
  selectedCountry,
  onSelectCountry,
  demo,
  loading,
}: OverviewGlobeProps) {
  const t = useT();
  const fmt = useFormatters();
  const ref = useRef<GlobeHandle>(null);

  const countryItems = useMemo<SelectItem[]>(
    () =>
      (data?.countries ?? [])
        .map((country) => ({ id: country.code, label: fmt.countryName(country.code), description: country.code }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    [data?.countries, fmt],
  );

  const localized = useMemo(
    () => (data ? { ...data, incidents: localizeTitles(t, data.incidents) } : data),
    [data, t],
  );

  const selected = useMemo<EntityRef | null>(
    () => (selectedCountry ? { type: 'country', id: selectedCountry } : null),
    [selectedCountry],
  );

  // Fly to a country when it is picked outside the globe (list, search field).
  const lastFlown = useRef<string | null>(null);
  useEffect(() => {
    if (!selectedCountry || lastFlown.current === selectedCountry) return;
    const center = countryCenter(data, selectedCountry);
    if (!center) return;
    lastFlown.current = selectedCountry;
    ref.current?.flyTo({ ...center, altitude: 1.6 }, { duration: 1200 });
  }, [selectedCountry, data]);

  const onSelect = (entity: GlobeEntity | null) => {
    if (entity?.type === 'country') {
      lastFlown.current = entity.id;
      onSelectCountry(entity.id);
    } else {
      onSelectCountry(null);
    }
  };

  return (
    <div className={styles.frame}>
      <div className={styles.controls}>
        <SegmentedControl<GlobeWindow>
          aria-label={t('overview.globe.window')}
          size="sm"
          value={window}
          onChange={onWindowChange}
          options={GLOBE_WINDOWS.map((id) => ({ id, label: t(`overview.globe.windows.${id}`) }))}
        />
        <Combobox
          aria-label={t('overview.globe.highlight')}
          placeholder={t('overview.globe.highlightPlaceholder')}
          items={countryItems}
          selectedKey={selectedCountry}
          onSelectionChange={(key) => onSelectCountry(key)}
          size="sm"
          className={styles.country}
        />
      </div>
      {replayAt ? (
        <p className={styles.replay} role="status">
          {t('overview.globe.replayNote', { time: fmt.stamp(replayAt) })}
        </p>
      ) : null}
      <SiteGlobe
        ref={ref}
        data={loading && !data ? undefined : localized}
        dataTime={dataTime ?? null}
        time={replayAt ?? undefined}
        activity={replayAt ? undefined : activity}
        selected={selected}
        onSelect={onSelect}
        autoRotate={!selectedCountry}
        demo={demo}
        className={styles.globe}
      />
    </div>
  );
}
