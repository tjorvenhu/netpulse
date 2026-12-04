import { settle } from '@netpulse/api-client';

import { DataView } from '@/components/account/DataView';
import { getApi, getConfig } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.data.title');

export default async function AccountDataPage() {
  const api = await getApi();
  const session = await settle(api.public.me.session());
  const role = session.envelope?.data.user.role ?? 'contributor';
  return (
    <DataView
      staff={role !== 'contributor'}
      demo={session.envelope?.meta.demo ?? getConfig().demo}
    />
  );
}
