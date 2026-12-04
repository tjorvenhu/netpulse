import { settle } from '@netpulse/api-client';
import { Button, ErrorState, PageHeader, Section } from '@netpulse/ui';

import { AchievementCatalog } from '@/components/community/AchievementCatalog';
import styles from '@/components/community/community.module.css';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('community.achievements.title');

/** The catalog of distinctions with the rules that apply to all of them. */
export default async function AchievementsPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.community.achievements());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('community.achievements.title')}
        description={t('community.achievements.description')}
        demo={result.envelope?.meta.demo}
        actions={
          <Button href="/community" variant="secondary">
            {t('community.title')}
          </Button>
        }
      />
      <Section title={t('community.achievements.rulesTitle')}>
        <ol className={styles.rules}>
          <li>{t('community.achievements.rule1')}</li>
          <li>{t('community.achievements.rule2')}</li>
          <li>{t('community.achievements.rule3')}</li>
          <li>{t('community.achievements.rule4')}</li>
          <li>{t('community.achievements.rule5')}</li>
        </ol>
      </Section>
      {result.ok ? (
        <AchievementCatalog definitions={result.envelope.data} />
      ) : (
        <ErrorState problem={result.problem} />
      )}
    </div>
  );
}
