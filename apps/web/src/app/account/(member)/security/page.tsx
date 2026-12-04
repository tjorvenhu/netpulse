import { SecurityView } from '@/components/account/SecurityView';
import { getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.security.title');

export default async function AccountSecurityPage() {
  const meta = await getSiteMeta();
  return <SecurityView brand={meta?.brand.name ?? 'NetPulse'} />;
}
