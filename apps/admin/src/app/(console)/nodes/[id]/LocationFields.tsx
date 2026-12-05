'use client';

import { ChevronDown, ChevronRight } from 'lucide-react';
import { useId, useMemo } from 'react';

import { useApiClient } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { Button, Combobox, countryItems, Input, type SelectItem } from '@netpulse/ui';

import type { FieldErrors } from '@/components/ops/FormDialog';
import styles from '@/components/ops/ops.module.css';
import { useT } from '@/i18n/client';

import { cityLabel, type LocationValue } from './location';

export interface LocationFieldsProps {
  value: LocationValue;
  onChange: (value: LocationValue) => void;
  errors: FieldErrors;
}

/** Country and place of a node. Coordinates by hand only behind the disclosure. */
export function LocationFields({ value, onChange, errors }: LocationFieldsProps) {
  const t = useT();
  const fmt = useFormatters();
  const api = useApiClient();
  const manualId = useId();
  const countries = useMemo(() => countryItems(fmt.countryName, fmt.locale), [fmt]);
  const set = (patch: Partial<LocationValue>) => onChange({ ...value, ...patch });

  const loadCities = async (query: string, signal: AbortSignal): Promise<SelectItem[]> => {
    if (!value.country) return [];
    const page = await api.admin.geo.cities(
      { country: value.country, q: query.trim() || undefined, limit: 20 },
      { signal },
    );
    return page.data.map((city) => ({
      id: String(city.id),
      label: cityLabel(city),
      description:
        city.population === null
          ? t('opsNodes.actions.cityPopulationUnknown')
          : t('opsNodes.actions.cityPopulation', { count: fmt.integer(city.population) }),
    }));
  };

  return (
    <>
      <Combobox
        label={t('opsNodes.actions.country')}
        placeholder={t('opsNodes.actions.countrySearch')}
        items={countries}
        selectedKey={value.country}
        onSelectionChange={(country) => {
          if (country !== value.country) set({ country, cityId: null });
        }}
        errorMessage={errors.country}
        isRequired
        fullWidth
      />
      {value.manual ? null : (
        <Combobox
          // A new country starts a new search.
          key={value.country ?? ''}
          label={t('opsNodes.actions.city')}
          placeholder={t('opsNodes.actions.citySearch')}
          description={t('opsNodes.actions.cityHint')}
          loadItems={loadCities}
          selectedKey={value.cityId}
          onSelectionChange={(cityId) => set({ cityId })}
          errorMessage={errors.city_id}
          isDisabled={!value.country}
          isRequired
          fullWidth
        />
      )}
      <div className={styles.actions}>
        <Button
          variant="ghost"
          size="sm"
          iconStart={value.manual ? <ChevronDown /> : <ChevronRight />}
          aria-expanded={value.manual}
          aria-controls={value.manual ? manualId : undefined}
          onPress={() => set({ manual: !value.manual })}
        >
          {value.manual ? t('opsNodes.actions.manualClose') : t('opsNodes.actions.manualOpen')}
        </Button>
        {value.manual ? null : <span className={styles.hint}>{t('opsNodes.actions.manualHint')}</span>}
      </div>
      {value.manual ? (
        <div id={manualId} className={styles.grid}>
          <Input
            className={styles.full}
            label={t('opsNodes.actions.cityName')}
            value={value.city}
            onChange={(city) => set({ city })}
            maxLength={100}
            errorMessage={errors.city}
          />
          <Input
            label={t('opsNodes.actions.latitude')}
            value={value.latitude}
            onChange={(latitude) => set({ latitude })}
            inputMode="decimal"
            mono
            isRequired
            errorMessage={errors.latitude}
          />
          <Input
            label={t('opsNodes.actions.longitude')}
            value={value.longitude}
            onChange={(longitude) => set({ longitude })}
            inputMode="decimal"
            mono
            isRequired
            errorMessage={errors.longitude}
          />
        </div>
      ) : null}
    </>
  );
}
