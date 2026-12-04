import type { Metadata } from 'next';

import { settle } from '@netpulse/api-client';
import {
  AsnLabel,
  AwardList,
  Button,
  CountryLabel,
  DefinitionList,
  EmptyState,
  ErrorState,
  Link,
  PageHeader,
  ScoreBreakdown,
  Section,
  Value,
} from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';

interface Props {
  params: Promise<{ handle: string }>;
}

/** "2025-03" as "March 2025". The API never gives a day here, on purpose. */
function formatMonth(month: string, locale: string): string {
  const date = new Date(`${month}-01T00:00:00Z`);
  if (Number.isNaN(date.getTime())) return month;
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric',
    month: 'long',
    timeZone: 'UTC',
  }).format(date);
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { handle } = await params;
  return { title: decodeURIComponent(handle) };
}

/**
 * The public profile of a contributor. Shows only what the owner switched on: the API leaves
 * everything else out (null), and this page renders nothing in its place.
 */
export default async function ContributorPage({ params }: Props) {
  const { handle } = await params;
  const { t, fmt } = await getI18n();
  const api = await getApi();
  const [result, definitions] = await Promise.all([
    settle(api.public.community.contributor(decodeURIComponent(handle))),
    settle(api.public.community.achievements()),
  ]);

  if (!result.ok) {
    return (
      <div className="np-page">
        {result.problem.status === 404 ? (
          <EmptyState
            title={t('community.profile.notFoundTitle')}
            description={t('community.profile.notFoundText')}
            action={
              <Button href="/community" variant="secondary">
                {t('community.profile.back')}
              </Button>
            }
          />
        ) : (
          <ErrorState problem={result.problem} />
        )}
      </div>
    );
  }

  const profile = result.envelope.data;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={profile.display_name}
        demo={result.envelope.meta.demo}
        actions={
          <Link href="/community" variant="quiet">
            {t('community.profile.back')}
          </Link>
        }
        meta={
          <span className={styles.profileHead}>
            <span className="np-mono">@{profile.handle}</span>
            {profile.member_number !== null ? (
              <span>{t('community.profile.member', { number: profile.member_number })}</span>
            ) : null}
            {profile.contributing_since ? (
              <span>
                {t('community.profile.since', {
                  date: formatMonth(profile.contributing_since, fmt.locale),
                })}
              </span>
            ) : null}
            {profile.website ? (
              <Link href={profile.website}>{t('community.profile.website')}</Link>
            ) : null}
          </span>
        }
      />

      {profile.bio ? <p className={styles.bio}>{profile.bio}</p> : null}

      <div className={styles.columns}>
        <div className="np-stack">
          <Section title={t('community.profile.distinctions')}>
            <AwardList
              awards={profile.achievements}
              definitions={definitions.envelope?.data}
              size="lg"
            />
          </Section>

          <Section title={t('community.profile.score')}>
            {profile.components ? (
              <ScoreBreakdown components={profile.components} score={profile.score} />
            ) : (
              <p className={styles.quiet}>{t('community.profile.scoreHidden')}</p>
            )}
          </Section>
        </div>

        <div className="np-stack">
          <Section
            title={t('community.profile.figures')}
            description={t('community.profile.onlyCounts')}
          >
            <DefinitionList
              variant="rows"
              items={[
                ...(profile.rank_overall !== null
                  ? [
                      {
                        term: t('community.profile.rank'),
                        value: fmt.integer(profile.rank_overall),
                      },
                    ]
                  : []),
                { term: t('community.profile.nodes'), value: fmt.integer(profile.nodes) },
                {
                  term: t('community.profile.perspectives'),
                  value: fmt.integer(profile.perspectives),
                },
                {
                  term: t('community.profile.uptime'),
                  value: <Value value={profile.uptime_30d} unit="ratio" />,
                },
                {
                  term: t('community.profile.countries'),
                  value: fmt.integer(profile.countries_count),
                },
                {
                  term: t('community.profile.networks'),
                  value: fmt.integer(profile.networks_count),
                },
                {
                  term: t('community.profile.ipv6'),
                  value: profile.ipv6
                    ? t('community.profile.ipv6Yes')
                    : t('community.profile.ipv6No'),
                },
              ]}
            />
          </Section>

          {profile.countries && profile.countries.length > 0 ? (
            <Section title={t('community.profile.countries')}>
              <ul className={styles.chips}>
                {profile.countries.map((code) => (
                  <li key={code}>
                    <CountryLabel code={code} />
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}

          {profile.networks && profile.networks.length > 0 ? (
            <Section title={t('community.profile.networks')}>
              <ul className={styles.chips}>
                {profile.networks.map((network) => (
                  <li key={network.asn}>
                    <AsnLabel asn={network.asn} name={network.name} />
                  </li>
                ))}
              </ul>
            </Section>
          ) : null}
        </div>
      </div>
    </div>
  );
}
