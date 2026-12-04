import { ErrorState } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getSession } from '@/lib/api';
import { canSee, type AdminRoute } from '@/routes';

/**
 * True when the session of the request may open the route. The sidebar hides routes the role
 * cannot see; this check covers a typed or bookmarked address.
 */
export async function routeAllowed(route: AdminRoute): Promise<boolean> {
  const session = await getSession();
  return session.ok && canSee(route, session.envelope.data.permissions);
}

/** Page content for a route the role of the operator does not include. */
export async function Forbidden({ permission }: { permission: string }) {
  const { t } = await getI18n();
  return (
    <div className="np-page">
      <ErrorState
        title={t('errors.forbiddenTitle')}
        description={t('errors.forbiddenText', { permission })}
      />
    </div>
  );
}
