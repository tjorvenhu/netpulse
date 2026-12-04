import { settle } from '@netpulse/api-client';
import { Banner, Button, DemoTag, ErrorState, PageHeader, Section, Stat, TimeAgo } from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { CoverageMapView } from '@/components/needmap/CoverageMapView';
import { MAP_VIEWBOX, worldOutlines } from '@/components/needmap/worldShapes';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { CoverageTables } from './CoverageTables';

export const generateMetadata = titled('coverage.title');

/** Where the network has nodes and where it needs more: summary, map, needs, countries. */
export default async function CoveragePage() {
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const [result, session] = await Promise.all([
    settle(api.public.community.coverageMap()),
    settle(api.public.me.session()),
  ]);
  const demo = result.envelope?.meta.demo;
  const tag = demo ? <DemoTag /> : undefined;

  let outlines: { code: string; d: string; name: string }[] = [];
  try {
    outlines = worldOutlines().map((outline) => ({ ...outline, name: fmt.countryName(outline.code) }));
  } catch {
    // The tables below carry the same data; the map is left out.
  }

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

          <Section title={t('coverage.map.title')} description={t('coverage.privacy')} aside={tag}>
            {outlines.length > 0 ? (
              <CoverageMapView
                outlines={outlines}
                viewBox={MAP_VIEWBOX}
                countries={result.envelope.data.countries}
                needs={result.envelope.data.needs}
              />
            ) : (
              <Banner tone="neutral">{t('coverage.map.failed')}</Banner>
            )}
          </Section>

          <CoverageTables map={result.envelope.data} demo={demo} signedIn={session.ok} />
        </>
      )}
    </div>
  );
}
