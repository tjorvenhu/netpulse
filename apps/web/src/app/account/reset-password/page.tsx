import { PageHeader } from '@netpulse/ui';

import { ResetPasswordForm } from '@/components/account/AuthForms';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.reset.title');

/** Target of the link in the reset mail (/account/reset-password?token=...). */
export default async function ResetPasswordPage({
  searchParams,
}: {
  searchParams: Promise<{ token?: string | string[] }>;
}) {
  const { token } = await searchParams;
  const { t } = await getI18n();
  return (
    <div className="np-page np-stack">
      <PageHeader title={t('auth.reset.title')} description={t('auth.reset.description')} />
      <ResetPasswordForm token={typeof token === 'string' && token !== '' ? token : null} />
    </div>
  );
}
