import { ApiKeysView } from '@/components/account/ApiKeysView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('apiKeys.title');

export default function AccountApiKeysPage() {
  return <ApiKeysView />;
}
