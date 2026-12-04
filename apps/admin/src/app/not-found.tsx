import { Button, EmptyState } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';

export default async function NotFound() {
  const { t } = await getI18n();
  return (
    <main id="content" className="np-page">
      <EmptyState
        title={t('errors.notFoundTitle')}
        description={t('errors.notFoundText')}
        action={
          <Button href="/" variant="secondary">
            {t('errors.toOverview')}
          </Button>
        }
      />
    </main>
  );
}
