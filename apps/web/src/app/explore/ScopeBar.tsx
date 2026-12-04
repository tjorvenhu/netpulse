'use client';

import { X } from 'lucide-react';
import { useMemo } from 'react';

import type { MeasurementType } from '@netpulse/api-client';
import { useApiClient, useQuery } from '@netpulse/api-client/react';
import { useFormatters } from '@netpulse/i18n/react';
import { Combobox, IconButton, SegmentedControl, Select, Tag, type SelectItem } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './explore.module.css';

export const MEASUREMENT_TYPES: MeasurementType[] = ['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp', 'quic'];

/** What every Explore query is narrowed to. null means "all". */
export interface Scope {
  country: string | null;
  asn: number | null;
  target: string | null;
  ipVersion: 4 | 6 | null;
  type: MeasurementType | null;
}

export const EMPTY_SCOPE: Scope = { country: null, asn: null, target: null, ipVersion: null, type: null };

/** The scope as query parameters of /timeseries and /measurements. */
export function scopeParams(scope: Scope) {
  return {
    country: scope.country ?? undefined,
    asn: scope.asn ?? undefined,
    target: scope.target ?? undefined,
    ip_version: scope.ipVersion ?? undefined,
    type: scope.type ?? undefined,
  };
}

type IpKey = 'all' | '4' | '6';

export function ScopeBar({ scope, onChange }: { scope: Scope; onChange: (scope: Scope) => void }) {
  const t = useT();
  const fmt = useFormatters();
  const api = useApiClient();
  const countries = useQuery('public/countries?limit=200', (client, signal) =>
    client.public.countries.list({ limit: 200 }, { signal }),
  );

  const countryItems = useMemo<SelectItem[]>(
    () =>
      (countries.data ?? [])
        .map((country) => ({ id: country.code, label: fmt.countryName(country.code), description: country.code }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    [countries.data, fmt],
  );

  const asnItems = useMemo<SelectItem[]>(
    () => (scope.asn === null ? [] : [{ id: String(scope.asn), label: `AS${scope.asn}` }]),
    [scope.asn],
  );

  const typeItems = useMemo<SelectItem<string>[]>(
    () => [{ id: 'all', label: t('explore.scope.allTypes') }, ...MEASUREMENT_TYPES.map((id) => ({ id, label: id }))],
    [t],
  );

  return (
    <div className={styles.scope} role="group" aria-label={t('explore.scope.label')}>
      <Combobox
        label={t('explore.scope.country')}
        placeholder={t('explore.scope.allCountries')}
        items={countryItems}
        selectedKey={scope.country}
        onSelectionChange={(key) => onChange({ ...scope, country: key })}
        size="sm"
      />
      <Combobox
        label={t('explore.scope.network')}
        placeholder={t('explore.scope.allNetworks')}
        items={asnItems}
        selectedKey={scope.asn === null ? null : String(scope.asn)}
        onSelectionChange={(key) => onChange({ ...scope, asn: key === null ? null : Number(key) })}
        loadItems={async (query, signal) => {
          const found = await api.public.networks.list({ q: query, limit: 20 }, { signal });
          return found.data.map((network) => ({
            id: String(network.asn),
            label: `AS${network.asn} ${network.name}`,
            description: network.country ? fmt.countryName(network.country) : undefined,
          }));
        }}
        size="sm"
      />
      <div className={styles.field}>
        <span className={styles.fieldLabel} aria-hidden="true">
          {t('explore.scope.ipVersion')}
        </span>
        <SegmentedControl<IpKey>
          aria-label={t('explore.scope.ipVersion')}
          size="sm"
          value={scope.ipVersion === null ? 'all' : (String(scope.ipVersion) as IpKey)}
          onChange={(key) => onChange({ ...scope, ipVersion: key === 'all' ? null : key === '4' ? 4 : 6 })}
          options={[
            { id: 'all', label: t('explore.scope.both') },
            { id: '4', label: 'IPv4' },
            { id: '6', label: 'IPv6' },
          ]}
        />
      </div>
      <Select
        label={t('explore.scope.type')}
        items={typeItems}
        selectedKey={scope.type ?? 'all'}
        onSelectionChange={(key) => onChange({ ...scope, type: key === 'all' ? null : (key as MeasurementType) })}
        size="sm"
      />
      {scope.target !== null ? (
        <span className={styles.targetTag}>
          <Tag mono>{scope.target}</Tag>
          <IconButton size="sm" label={t('explore.scope.clearTarget')} onPress={() => onChange({ ...scope, target: null })}>
            <X aria-hidden="true" />
          </IconButton>
        </span>
      ) : null}
    </div>
  );
}
