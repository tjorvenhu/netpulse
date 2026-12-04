import { settle } from '@netpulse/api-client';
import { Button, DemoTag, ErrorState, PageHeader, Section, Stat, TimeAgo } from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { CoverageTables } from './CoverageTables';

export const generateMetadata = titled('coverage.title');

/** Where the network has nodes and where it needs more: summary, map slot, needs, countries. */
export default async function CoveragePage() {
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.community.coverageMap());
  const demo = result.envelope?.meta.demo;
  const tag = demo ? <DemoTag /> : undefined;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('coverage.title')}
        description={t('coverage.description')}
        demo={demo}
        actions={
          <Button href="/join" variant="primary">
            {t('coverage.join')}
          </Button>
        }
        meta={
          result.envelope ? (
            <span>
              {t('coverage.computed')} <TimeAgo at={result.envelope.data.computed_at} />
            </span>
          ) : undefined
        }
      />

      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : (
        <>
          <Section title={t('coverage.summary.title')} aside={tag}>
            <div className={styles.totals}>
              <Stat
                label={t('coverage.summary.withNodes')}
                value={result.envelope.data.summary.countries_with_nodes}
                note={t('coverage.summary.ofTotal', {
                  total: fmt.integer(result.envelope.data.summary.countries_total),
                })}
              />
              <Stat
                label={t('coverage.summary.withoutNodes')}
                value={result.envelope.data.summary.countries_without_nodes}
              />
              <Stat label={t('coverage.summary.openNeeds')} value={result.envelope.data.summary.open_needs} />
              <Stat label={t('coverage.summary.critical')} value={result.envelope.data.summary.critical_needs} />
              <Stat label={t('coverage.summary.networks')} value={result.envelope.data.summary.asns_observed} />
            </div>
          </Section>

          <Section title={t('coverage.map.title')}>
            {/* Integration point for the 2D map of @netpulse/globe: it replaces the text and
                receives result.envelope.data (countries with need_level, needs with lat/lon). */}
            <div className={styles.mapSlot} data-slot="coverage-map">
              <p role="status">{t('coverage.map.unavailable')}</p>
            </div>
          </Section>

          <CoverageTables map={result.envelope.data} demo={demo} />
        </>
      )}
    </div>
  );
}
