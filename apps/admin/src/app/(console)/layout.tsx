import type { ReactNode } from 'react';
import { cookies } from 'next/headers';
import { redirect } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import { ErrorState } from '@netpulse/ui';

import { SIDEBAR_COOKIE } from '@/components/shell/constants';
import { Shell } from '@/components/shell/Shell';
import { SessionProvider } from '@/components/shell/session';
import { getI18n } from '@/i18n/server';
import { getApi, getConfig, getSession } from '@/lib/api';

/**
 * Route protection of the console. Every page below needs a session with a verified second
 * factor: without a session the operator goes to the sign-in, with a pending second factor to
 * its step. The permissions of the session decide which entries the sidebar shows; each page
 * checks its own permission as well (src/components/records/guard.tsx).
 */
export default async function ConsoleLayout({ children }: { children: ReactNode }) {
  const config = getConfig();
  const [session, { t }, cookieStore, api] = await Promise.all([
    getSession(),
    getI18n(),
    cookies(),
    getApi(),
  ]);

  if (!session.ok) {
    const { status, code } = session.problem;
    if (code === 'mfa_required') redirect('/login?step=mfa');
    if (status === 401 || code === 'unauthenticated') redirect('/login');
    return (
      <main id="content" className="np-page">
        <ErrorState title={t('errors.sessionTitle')} problem={session.problem} />
      </main>
    );
  }

  const info = session.envelope.data;
  if (info.user.mfa_enabled && !info.mfa_verified) redirect('/login?step=mfa');

  // The indicator links to System Health and has to agree with it. Without that permission the
  // public status of the platform is all the operator may see.
  const platform = info.permissions.includes('system.read')
    ? await settle(api.admin.health()).then((r) => (r.ok ? r.envelope.data.state : null))
    : await settle(api.public.status()).then((r) => (r.ok ? r.envelope.data.platform.state : null));

  return (
    <SessionProvider session={info}>
      <Shell
        brandName={config.brandName}
        publicUrl={config.publicUrl}
        platform={platform}
        initialCollapsed={cookieStore.get(SIDEBAR_COOKIE)?.value === 'collapsed'}
      >
        {children}
      </Shell>
    </SessionProvider>
  );
}
