import { settle, type IncidentStatus } from '@netpulse/api-client';
import {
  CoverageLine,
  DefinitionList,
  ErrorState,
  Freshness,
  Link,
  PageHeader,
  Section,
  SeverityTag,
  StatusMark,
  Tag,
} from '@netpulse/ui';

import { IncidentRows } from '@/components/data/IncidentRows';
import { RefreshEvery } from '@/components/data/RefreshEvery';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { observedBasis } from '@/lib/observed';

import styles from './status.module.css';

export const generateMetadata = titled('status.title');

const OPEN_STATUSES: IncidentStatus[] = ['suspected', 'investigating', 'confirmed', 'monitoring'];
const REFRESH_MS = 60_000;

/** State of the platform itself, kept apart from the state of the observed Internet. */
export default async function StatusPage() {
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const [result, open] = await Promise.all([
    settle(api.public.status()),
    settle(api.public.incidents.list({ status: OPEN_STATUSES, limit: 10, sort: '-started_at' })),
  ]);
  const freshness = result.envelope?.meta.freshness;

  return (
    <div className="np-page np-stack">
      <RefreshEvery ms={REFRESH_MS} />
      <PageHeader
        title={t('status.title')}
        description={t('status.description')}
        demo={result.envelope?.meta.demo}
        meta={result.envelope ? <Freshness freshness={result.envelope.meta.freshness} /> : undefined}
      />

      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : (
        <div className={styles.columns}>
          <Section title={t('status.platform')}>
            <p className={styles.state}>
              <StatusMark state={result.envelope.data.platform.state} size="lg" />
              <span className={styles.word}>{t(`state.observed.${result.envelope.data.platform.state}`)}</span>
            </p>
            <p className={styles.text}>{t(`status.platformText.${result.envelope.data.platform.state}`)}</p>
            <DefinitionList
              variant="rows"
              items={[
                {
                  term: t('status.message'),
                  value: result.envelope.data.platform.message ?? t('status.noMessage'),
                },
                { term: t('status.api'), value: t('status.apiReachable') },
                {
                  term: t('status.generated'),
                  value: <span className="np-mono">{fmt.stamp(result.envelope.meta.generated_at)}</span>,
                },
              ]}
            />
          </Section>

          <Section
            title={t('status.observed')}
            aside={
              <Link href="/incidents" variant="quiet">
                {t('status.toIncidents')}
              </Link>
            }
          >
            <p className={styles.state}>
              <StatusMark state={result.envelope.data.observed.state} size="lg" />
              <span className={styles.word}>{t(`state.observed.${result.envelope.data.observed.state}`)}</span>
            </p>
            <DefinitionList
              variant="rows"
              items={[
                { term: t('status.basis'), value: observedBasis(t, result.envelope.data.observed) },
                {
                  term: t('status.openIncidents'),
                  value: fmt.integer(result.envelope.data.observed.active_incidents),
                },
                ...(result.envelope.data.observed.highest_severity
                  ? [
                      {
                        term: t('overview.state.highest'),
                        value: <SeverityTag severity={result.envelope.data.observed.highest_severity} />,
                      },
                    ]
                  : []),
              ]}
            />
          </Section>

          <Section title={t('status.data')} description={t('status.dataNote')}>
            <DefinitionList
              variant="rows"
              items={[
                {
                  term: t('status.freshness'),
                  value: freshness ? <Tag>{t(`state.freshness.${freshness.state}`)}</Tag> : t('ui.noData'),
                },
                {
                  term: t('status.newest'),
                  value: freshness?.newest_data_at ? (
                    <span className="np-mono">{fmt.stamp(freshness.newest_data_at)}</span>
                  ) : (
                    t('ui.noData')
                  ),
                },
                {
                  term: t('status.lag'),
                  value: freshness?.lag_sec != null ? fmt.duration(freshness.lag_sec) : t('ui.noData'),
                },
              ]}
            />
            <CoverageLine coverage={result.envelope.meta.coverage} />
            <p className={styles.note}>{t('status.refreshNote')}</p>
          </Section>

          <Section
            title={t('status.openIncidents')}
            count={open.envelope?.data.length}
            aside={
              <Link href="/incidents" variant="quiet">
                {t('status.toIncidents')}
              </Link>
            }
          >
            {open.ok ? (
              <IncidentRows incidents={open.envelope.data} emptyTitle={t('status.noOpenIncidents')} />
            ) : (
              <ErrorState problem={open.problem} compact />
            )}
          </Section>
        </div>
      )}
    </div>
  );
}
