import { settle } from '@netpulse/api-client';
import {
  DefinitionList,
  ErrorState,
  Freshness,
  Link,
  PageHeader,
  Section,
  SeverityTag,
  StatusMark,
} from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import styles from './status.module.css';

export const generateMetadata = titled('status.title');

/** State of the platform itself, kept apart from the state of the observed Internet. */
export default async function StatusPage() {
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.status());

  return (
    <div className="np-page np-stack">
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
                { term: t('status.basis'), value: result.envelope.data.observed.basis },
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
        </div>
      )}
    </div>
  );
}
