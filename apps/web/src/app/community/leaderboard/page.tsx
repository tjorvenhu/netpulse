import { settle } from '@netpulse/api-client';
import { Link, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { LeaderboardView } from './LeaderboardView';

export const generateMetadata = titled('community.leaderboard.title');

export default async function LeaderboardPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const [board, definitions] = await Promise.all([
    settle(api.public.community.leaderboard({ board: 'overall', period: 'all', limit: 100 })),
    settle(api.public.community.achievements()),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('community.leaderboard.title')}
        description={t('community.leaderboard.description')}
        demo={board.envelope?.meta.demo}
        actions={
          <Link href="/community" variant="quiet">
            {t('community.profile.back')}
          </Link>
        }
      />
      <LeaderboardView
        initial={board.envelope}
        initialProblem={board.problem}
        definitions={definitions.envelope?.data}
      />
    </div>
  );
}
