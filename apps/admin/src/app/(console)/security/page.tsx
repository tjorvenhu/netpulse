import { settle } from '@netpulse/api-client';

import { SecurityView } from '@/components/accounts/SecurityView';
import { getApi, getConfig } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('routes.security.title');

/** Password, second factors and passkeys of the own account. Open to every operator. */
export default async function SecurityPage() {
  const api = await getApi();
  const [status, passkeys] = await Promise.all([
    settle(api.admin.auth.mfaStatus()),
    settle(api.admin.auth.passkeys.list()),
  ]);
  return (
    <div className="np-page np-stack">
      <SecurityView
        brandName={getConfig().brandName}
        initialStatus={status.ok ? status.envelope : undefined}
        initialPasskeys={passkeys.ok ? passkeys.envelope : undefined}
      />
    </div>
  );
}
