import { settle } from '@netpulse/api-client';

import { DashboardView } from '@/components/account/DashboardView';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.title');

/** Overview of the signed-in contributor. The frame (layout) handles the missing session. */
export default async function AccountPage() {
  const api = await getApi();
  const definitions = await settle(api.public.community.achievements());
  return <DashboardView definitions={definitions.envelope?.data} />;
}
