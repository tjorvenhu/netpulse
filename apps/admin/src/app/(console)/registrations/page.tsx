import { settle } from '@netpulse/api-client';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi, getSession } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { REGISTRATION_LIMIT, TOKEN_PAGE_SIZE } from './limits';
import { RegistrationsView } from './RegistrationsView';

export const generateMetadata = titled('routes.registrations.title');

export default async function RegistrationsPage() {
  const route = findRoute('registrations');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [api, session] = await Promise.all([getApi(), getSession()]);
  const canTokens = session.ok && session.envelope.data.permissions.includes('enrollment.read');
  // Lists that fail here load again in the browser, where the section shows the error.
  const [registrations, tokens] = await Promise.all([
    settle(api.admin.registrations({ limit: REGISTRATION_LIMIT })),
    canTokens ? settle(api.admin.enrollmentTokens.list({ limit: TOKEN_PAGE_SIZE })) : Promise.resolve(null),
  ]);
  return (
    <div className="np-page np-stack">
      <RegistrationsView
        initial={registrations.ok ? registrations.envelope : undefined}
        tokens={tokens?.ok ? tokens.envelope : undefined}
      />
    </div>
  );
}
