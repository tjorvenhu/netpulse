import { PageHeader } from '@netpulse/ui';

import { CancelDeletionForm } from '@/components/account/AuthForms';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.cancelDeletion.title');

/** Target of the link in the mail that confirms a deletion request (/account/cancel-deletion?token=...). */
export default async function CancelDeletionPage({
  searchParams,
}: {
  searchParams: Promise<{ token?: string | string[] }>;
}) {
  const { token } = await searchParams;
  const { t } = await getI18n();
  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('auth.cancelDeletion.title')}
        description={t('auth.cancelDeletion.description')}
      />
      <CancelDeletionForm token={typeof token === 'string' && token !== '' ? token : null} />
    </div>
  );
}
