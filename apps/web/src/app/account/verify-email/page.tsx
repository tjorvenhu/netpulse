import { PageHeader } from '@netpulse/ui';

import { VerifyEmailForm } from '@/components/account/AuthForms';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.verify.title');

/** Target of the confirmation link in the registration mail (/account/verify-email?token=...). */
export default async function VerifyEmailPage({
  searchParams,
}: {
  searchParams: Promise<{ token?: string | string[] }>;
}) {
  const { token } = await searchParams;
  const { t } = await getI18n();
  return (
    <div className="np-page np-stack">
      <PageHeader title={t('auth.verify.title')} description={t('auth.verify.description')} />
      <VerifyEmailForm token={typeof token === 'string' && token !== '' ? token : null} />
    </div>
  );
}
