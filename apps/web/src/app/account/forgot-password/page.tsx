import { PageHeader } from '@netpulse/ui';

import { ForgotPasswordForm } from '@/components/account/AuthForms';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.forgot.title');

export default async function ForgotPasswordPage() {
  const { t } = await getI18n();
  return (
    <div className="np-page np-stack">
      <PageHeader title={t('auth.forgot.title')} description={t('auth.forgot.description')} />
      <ForgotPasswordForm />
    </div>
  );
}
