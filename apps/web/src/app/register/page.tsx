import { redirect } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import { Banner, Link, PageHeader } from '@netpulse/ui';

import { RegisterForm } from '@/components/account/AuthForms';
import { getI18n } from '@/i18n/server';
import { getApi, getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.register.title');

/** Registration, only when the installation accepts new accounts. Otherwise it says so. */
export default async function RegisterPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const [session, siteMeta] = await Promise.all([settle(api.public.me.session()), getSiteMeta()]);
  if (session.ok) redirect('/account');

  const accounts = siteMeta?.features.accounts ?? false;
  const open = accounts && (siteMeta?.features.public_registration ?? false);
  return (
    <div className="np-page np-stack">
      <PageHeader
        title={open ? t('auth.register.title') : t('auth.register.closedTitle')}
        description={open ? t('auth.register.description') : undefined}
      />
      {!accounts ? (
        <Banner tone="info">{t('auth.signIn.disabled')}</Banner>
      ) : open ? (
        <RegisterForm />
      ) : (
        <Banner tone="info" title={t('auth.register.closedTitle')}>
          {t('auth.register.closedText')} <Link href="/login">{t('auth.register.toSignIn')}</Link>
        </Banner>
      )}
    </div>
  );
}
