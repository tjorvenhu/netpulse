import { settle } from '@netpulse/api-client';

import { SecurityView } from '@/components/accounts/SecurityView';
import { getApi, getConfig } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('routes.security.title');

/**
 * Password, second factors, passkeys and access tokens for AI assistants of the own account.
 * Open to every operator.
 */
export default async function SecurityPage() {
  const api = await getApi();
  const [status, passkeys, tokens] = await Promise.all([
    settle(api.admin.auth.mfaStatus()),
    settle(api.admin.auth.passkeys.list()),
    settle(api.admin.operatorTokens.list()),
  ]);
  const config = getConfig();
  return (
    <div className="np-page np-stack">
      <SecurityView
        brandName={config.brandName}
        adminUrl={config.adminUrl}
        initialStatus={status.ok ? status.envelope : undefined}
        initialPasskeys={passkeys.ok ? passkeys.envelope : undefined}
        initialTokens={tokens.ok ? tokens.envelope : undefined}
      />
    </div>
  );
}
