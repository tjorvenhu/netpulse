import { NodeDetailView } from '@/components/account/NodeDetailView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.nodes.title');

export default async function AccountNodePage({ params }: { params: Promise<{ id: string }> }) {
  const { id } = await params;
  return <NodeDetailView id={id} />;
}
