'use client';

import type { CoverageNeed } from '@netpulse/api-client';
import { AsnLabel, CountryLabel } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';

/** Where a coverage need is: a country, a region, a network, an access type or IPv6 in a country. */
export function NeedPlace({ need }: { need: CoverageNeed }) {
  const t = useT();
  const country = need.country ? <CountryLabel code={need.country} /> : null;
  switch (need.scope_type) {
    case 'asn':
      return (
        <span className={styles.place}>
          <AsnLabel asn={need.asn} name={need.as_name} />
          {need.country ? <CountryLabel code={need.country} showName={false} /> : null}
        </span>
      );
    case 'region':
      return (
        <span className={styles.place}>
          <span>{need.region_name}</span>
          {need.country ? <CountryLabel code={need.country} showName={false} /> : null}
        </span>
      );
    case 'access_type':
      return (
        <span className={styles.place}>
          {country}
          {need.network_type ? (
            <span className={styles.placeDetail}>{t(`state.networkType.${need.network_type}`)}</span>
          ) : null}
        </span>
      );
    case 'ipv6':
      return (
        <span className={styles.place}>
          {country}
          <span className={styles.placeDetail}>{t('community.needs.ipv6')}</span>
        </span>
      );
    case 'country':
      return <span className={styles.place}>{country}</span>;
  }
}
