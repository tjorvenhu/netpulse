import { settle } from '@netpulse/api-client';
import { Banner, ErrorState, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi, getConfig, getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { AccountSignIn } from './AccountSignIn';
import { ContributorDashboardView } from './ContributorDashboardView';
import { SignOutButton } from './SignOutButton';

export const generateMetadata = titled('account.title');

/**
 * Entry of the contributor area. Without a session: the sign-in. With one: the dashboard of
 * GET /api/v1/me/contributor.
 */
export default async function AccountPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const config = getConfig();
  const [session, siteMeta] = await Promise.all([settle(api.public.me.session()), getSiteMeta()]);

  if (!session.ok) {
    const needsSignIn = session.problem.code === 'unauthenticated' || session.problem.code === 'mfa_required';
    return (
      <div className="np-page np-stack">
        <PageHeader title={t('account.title')} description={t('account.description')} />
        {siteMeta && !siteMeta.features.accounts ? (
          <Banner tone="info">{t('account.signIn.disabled')}</Banner>
        ) : needsSignIn ? (
          <AccountSignIn
            initialStep={session.problem.code === 'mfa_required' ? 'mfa' : 'credentials'}
            demo={config.demo}
          />
        ) : (
          <ErrorState problem={session.problem} />
        )}
      </div>
    );
  }

  const [dashboard, definitions] = await Promise.all([
    settle(api.public.contributor.dashboard()),
    settle(api.public.community.achievements()),
  ]);

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('account.title')}
        description={t('account.signedInAs', { name: session.envelope.data.user.display_name })}
        demo={dashboard.envelope?.meta.demo}
        actions={<SignOutButton />}
      />
      {dashboard.ok ? (
        <ContributorDashboardView
          dashboard={dashboard.envelope.data}
          definitions={definitions.envelope?.data}
          demo={dashboard.envelope.meta.demo}
        />
      ) : (
        <ErrorState problem={dashboard.problem} />
      )}
    </div>
  );
}
