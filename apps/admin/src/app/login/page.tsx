import { redirect } from 'next/navigation';

import { getI18n } from '@/i18n/server';
import { getConfig, getSession } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { LoginView } from './LoginView';

export const generateMetadata = titled('login.title');

/** Sign-in with password and second factor. A complete session goes on to the overview. */
export default async function LoginPage({
  searchParams,
}: {
  searchParams: Promise<{ step?: string | string[] }>;
}) {
  const config = getConfig();
  const [session, params, { t }] = await Promise.all([getSession(), searchParams, getI18n()]);

  if (session.ok && (!session.envelope.data.user.mfa_enabled || session.envelope.data.mfa_verified)) {
    redirect('/');
  }

  const pendingMfa =
    params.step === 'mfa' ||
    (!session.ok && session.problem.code === 'mfa_required') ||
    (session.ok && !session.envelope.data.mfa_verified);
  const apiDown = !session.ok && (session.problem.status === 0 || session.problem.status >= 500);

  return (
    <LoginView
      brandName={config.brandName}
      initialStep={pendingMfa ? 'mfa' : 'credentials'}
      demo={config.demo}
      notice={apiDown ? t('login.apiDown') : null}
    />
  );
}
