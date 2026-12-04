import { settle } from '@netpulse/api-client';
import { Banner, ErrorState, PageHeader } from '@netpulse/ui';

import { ClaimPanel } from '@/components/account/ClaimPanel';
import { SignInPanel } from '@/components/account/SignInPanel';
import { getI18n } from '@/i18n/server';
import { getApi, getConfig, getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.claim.pageTitle');

/**
 * Target of the claim link the agent prints (/claim?code=...). Asks for the sign-in first and
 * keeps the code in the address meanwhile.
 */
export default async function ClaimPage({
  searchParams,
}: {
  searchParams: Promise<{ code?: string | string[] }>;
}) {
  const { code: rawCode } = await searchParams;
  const code = typeof rawCode === 'string' ? rawCode.slice(0, 64) : undefined;
  const { t } = await getI18n();
  const api = await getApi();
  const [session, siteMeta] = await Promise.all([settle(api.public.me.session()), getSiteMeta()]);

  let body;
  if (siteMeta && !siteMeta.features.accounts) {
    body = <Banner tone="info">{t('auth.signIn.disabled')}</Banner>;
  } else if (session.ok) {
    body = <ClaimPanel code={code} />;
  } else if (
    session.problem.code === 'unauthenticated' ||
    session.problem.code === 'mfa_required'
  ) {
    body = (
      <SignInPanel
        initialStep={session.problem.code === 'mfa_required' ? 'mfa' : 'credentials'}
        demo={getConfig().demo}
        registration={siteMeta?.features.public_registration ?? false}
      />
    );
  } else {
    body = <ErrorState problem={session.problem} />;
  }

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('account.claim.pageTitle')}
        description={t('account.claim.pageDescription')}
      />
      {body}
    </div>
  );
}
