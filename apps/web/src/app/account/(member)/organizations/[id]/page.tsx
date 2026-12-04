import { OrganizationDetailView } from '@/components/account/OrganizationDetailView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('orgs.title');

export default async function AccountOrganizationPage({
  params,
}: {
  params: Promise<{ id: string }>;
}) {
  const { id } = await params;
  return <OrganizationDetailView id={id} />;
}
