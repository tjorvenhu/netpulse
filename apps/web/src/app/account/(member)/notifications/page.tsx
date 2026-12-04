import { NotificationsView } from '@/components/account/NotificationsView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('notify.title');

export default function AccountNotificationsPage() {
  return <NotificationsView />;
}
