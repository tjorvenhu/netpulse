import type { ReactNode } from 'react';

import { settle } from '@netpulse/api-client';
import { Banner, ErrorState, PageHeader } from '@netpulse/ui';

import { AccountBar } from '@/components/account/AccountBar';
import { SignInPanel } from '@/components/account/SignInPanel';
import { getI18n } from '@/i18n/server';
import { getApi, getConfig, getSiteMeta } from '@/lib/api';

/**
 * Frame of the signed-in area. Without a session every page of the area shows the sign-in in
 * place, and renders itself after it.
 */
export default async function MemberLayout({ children }: { children: ReactNode }) {
  const { t } = await getI18n();
  const api = await getApi();
  const [session, siteMeta] = await Promise.all([settle(api.public.me.session()), getSiteMeta()]);

  if (session.ok) {
    return (
      <div className="np-page np-stack">
        <AccountBar name={session.envelope.data.user.display_name} />
        {children}
      </div>
    );
  }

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
          registration={siteMeta?.features.public_registration ?? false}
        />
      ) : (
        <ErrorState problem={session.problem} />
      )}
    </div>
  );
}
