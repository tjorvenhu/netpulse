'use client';

import type {
  AchievementDefinition,
  CommunityEvent,
  CommunityOverview,
  CoverageNeed,
} from '@netpulse/api-client';
import { useFormatters } from '@netpulse/i18n/react';
import {
  DemoTag,
  Distinction,
  EmptyState,
  Link,
  NeedLevel,
  Section,
  Stat,
  TimeAgo,
  useAchievementName,
} from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { NeedPlace } from './NeedPlace';

export interface CommunityViewProps {
  overview: CommunityOverview;
  /** The catalog of distinctions. undefined when it could not be loaded. */
  definitions: AchievementDefinition[] | undefined;
  demo: boolean | undefined;
}

/** Totals of the community, the most needed places and what happened recently. */
export function CommunityView({ overview, definitions, demo }: CommunityViewProps) {
  const t = useT();
  const achievementName = useAchievementName();
  const { totals } = overview;
  const tag = demo ? <DemoTag /> : undefined;

  return (
    <>
      <Section title={t('community.totals.title')} aside={tag}>
        <div className={styles.totals}>
          <Stat label={t('community.totals.contributors')} value={totals.contributors} />
          <Stat label={t('community.totals.nodes')} value={totals.community_nodes_online} />
          <Stat label={t('community.totals.countries')} value={totals.countries} />
          <Stat label={t('community.totals.networks')} value={totals.asns} />
          <Stat label={t('community.totals.measurements')} value={totals.measurements_30d} unit="compact" />
          <Stat label={t('community.totals.share')} value={totals.community_share_of_nodes} unit="ratio" />
          <Stat label={t('community.totals.profiles')} value={totals.public_profiles} />
        </div>
      </Section>

      <div className={styles.columns}>
        <Section
          title={t('community.needs.title')}
          count={t('community.needs.open', { count: overview.open_needs })}
          aside={
            <>
              {tag}
              <Link href="/coverage" variant="quiet">
                {t('community.needs.all')}
              </Link>
            </>
          }
        >
          <NeedList needs={overview.top_needs} />
        </Section>

        <div className="np-stack">
          <Section title={t('community.feed.title')} aside={tag}>
            {overview.feed.length === 0 ? (
              <EmptyState
                compact
                title={t('community.feed.emptyTitle')}
                description={t('community.feed.emptyText')}
              />
            ) : (
              <ul className={styles.feed}>
                {overview.feed.map((event) => (
                  <li key={event.id}>
                    <FeedSentence event={event} definitions={definitions} />
                    <TimeAgo at={event.at} className={styles.feedTime} />
                  </li>
                ))}
              </ul>
            )}
          </Section>

          <Section title={t('community.recent.title')} aside={tag}>
            {overview.recent_achievements.length === 0 ? (
              <p className={styles.quiet}>{t('community.recent.emptyText')}</p>
            ) : (
              <ul className={styles.recent}>
                {overview.recent_achievements.map((entry) => {
                  const definition = definitions?.find((item) => item.key === entry.award.key);
                  return (
                    <li key={`${entry.handle}-${entry.award.key}-${entry.award.grade}`}>
                      <Distinction
                        size="sm"
                        name={achievementName(entry.award.key, definition?.name)}
                        category={definition?.category ?? 'milestone'}
                        grade={entry.award.grade}
                        limited={definition?.limited ?? false}
                        awardedAt={entry.award.awarded_at}
                      />
                      <Link href={`/community/contributors/${entry.handle}`} variant="quiet">
                        {entry.display_name}
                      </Link>
                      <TimeAgo at={entry.award.awarded_at} className={styles.feedTime} />
                    </li>
                  );
                })}
              </ul>
            )}
          </Section>
        </div>
      </div>
    </>
  );
}

export function NeedList({ needs }: { needs: CoverageNeed[] }) {
  const t = useT();
  const fmt = useFormatters();
  if (needs.length === 0) {
    return (
      <EmptyState compact title={t('community.needs.emptyTitle')} description={t('community.needs.emptyText')} />
    );
  }
  return (
    <ul className={styles.needs}>
      {needs.map((need) => (
        <li key={need.id}>
          <NeedLevel level={need.level} />
          <div className={styles.needMain}>
            <NeedPlace need={need} />
            <span className={styles.needReason}>{t(`state.needReason.${need.reason_code}`)}</span>
          </div>
          <div className={styles.needNumbers}>
            <span>
              {t('community.needs.nodes', {
                current: fmt.integer(need.nodes_current),
                wanted: fmt.integer(need.nodes_wanted),
              })}
            </span>
            <span className={styles.quiet}>{t('community.needs.pledges', { count: need.pledges })}</span>
          </div>
        </li>
      ))}
    </ul>
  );
}

function FeedSentence({
  event,
  definitions,
}: {
  event: CommunityEvent;
  definitions: AchievementDefinition[] | undefined;
}) {
  const t = useT();
  const fmt = useFormatters();
  const achievementName = useAchievementName();

  const params: Record<string, string | number> = { ...event.params };
  if (typeof params.country === 'string') params.country = fmt.countryName(params.country);
  let key = event.message_key;
  if (event.kind === 'achievement' && typeof event.params.key === 'string') {
    const definition = definitions?.find((item) => item.key === event.params.key);
    params.name = achievementName(event.params.key, definition?.name);
    if (event.handle) {
      params.handle = event.handle;
      key = `${event.message_key}_to`;
    }
  }
  const text = t.dynamic(`contrib.feed.${key}`, params, t(`community.feed.kind.${event.kind}`));

  return (
    <span>
      {text}
      {event.handle && event.kind !== 'achievement' ? (
        <>
          {' '}
          <Link href={`/community/contributors/${event.handle}`} variant="quiet">
            {t('community.feed.by', { handle: event.handle })}
          </Link>
        </>
      ) : null}
    </span>
  );
}
