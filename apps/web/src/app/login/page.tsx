import { redirect } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import { Banner, ErrorState, PageHeader } from '@netpulse/ui';

import { safeNextPath } from '@/components/account/nextPath';
import { SignInPanel } from '@/components/account/SignInPanel';
import { getI18n } from '@/i18n/server';
import { getApi, getConfig, getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('auth.signIn.title');

/** Sign-in on its own page, with a way back to where it was needed (?next=/path). */
export default async function LoginPage({
  searchParams,
}: {
  searchParams: Promise<{ next?: string | string[] }>;
}) {
  const { next: rawNext } = await searchParams;
  const next = safeNextPath(typeof rawNext === 'string' ? rawNext : undefined);
  const { t } = await getI18n();
  const api = await getApi();
  const [session, siteMeta] = await Promise.all([settle(api.public.me.session()), getSiteMeta()]);
  if (session.ok) redirect(next);

  const code = session.problem.code;
  return (
    <div className="np-page np-stack">
      <PageHeader title={t('auth.signIn.title')} description={t('auth.signIn.text')} />
      {siteMeta && !siteMeta.features.accounts ? (
        <Banner tone="info">{t('auth.signIn.disabled')}</Banner>
      ) : code === 'unauthenticated' || code === 'mfa_required' ? (
        <SignInPanel
          initialStep={code === 'mfa_required' ? 'mfa' : 'credentials'}
          demo={getConfig().demo}
          next={next}
          registration={siteMeta?.features.public_registration ?? false}
        />
      ) : (
        <ErrorState problem={session.problem} />
      )}
    </div>
  );
}
