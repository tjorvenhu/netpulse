import { settle } from '@netpulse/api-client';
import { Button, ErrorState, PageHeader } from '@netpulse/ui';

import styles from '@/components/community/community.module.css';
import { CommunityView } from '@/components/community/CommunityView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('community.title');

export default async function CommunityPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const [overview, definitions] = await Promise.all([
    settle(api.public.community.overview()),
    settle(api.public.community.achievements()),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('community.title')}
        description={t('community.description')}
        demo={overview.envelope?.meta.demo}
        actions={
          <>
            <Button href="/community/leaderboard" variant="secondary">
              {t('community.toLeaderboard')}
            </Button>
            <Button href="/community/achievements" variant="secondary">
              {t('community.toAchievements')}
            </Button>
            <Button href="/coverage" variant="secondary">
              {t('footer.coverage')}
            </Button>
            <Button href="/join" variant="primary">
              {t('community.toJoin')}
            </Button>
          </>
        }
      />
      <p className={styles.basis}>{t('community.voluntary')}</p>
      {overview.ok ? (
        <CommunityView
          overview={overview.envelope.data}
          definitions={definitions.envelope?.data}
          demo={overview.envelope.meta.demo}
        />
      ) : (
        <ErrorState problem={overview.problem} />
      )}
    </div>
  );
}
