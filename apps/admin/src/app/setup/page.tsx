import { redirect } from 'next/navigation';

import { ErrorState } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getConfig, getSession } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { setupGate, setupSteps } from '@/lib/setup';

import { SetupView } from './SetupView';

export const generateMetadata = titled('setup.title');

/**
 * First sign-in of an account: the new password and, for roles that require one, the second
 * factor. Outside the console, whose pages the session may not open yet.
 */
export default async function SetupPage() {
  const config = getConfig();
  const [session, { t }] = await Promise.all([getSession(), getI18n()]);

  const gate = setupGate(session);
  if (gate) redirect(gate);
  if (!session.ok) {
    return (
      <main id="content" className="np-page">
        <ErrorState title={t('errors.sessionTitle')} problem={session.problem} />
      </main>
    );
  }

  const info = session.envelope.data;
  const steps = setupSteps(info);
  return (
    <SetupView
      brandName={config.brandName}
      email={info.user.email}
      passwordRequired={steps.password}
      factorRequired={steps.factor}
    />
  );
}
