import { OrganizationsView } from '@/components/account/OrganizationsView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('orgs.title');

export default function AccountOrganizationsPage() {
  return <OrganizationsView />;
}
