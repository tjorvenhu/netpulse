import { ProfileView } from '@/components/account/ProfileView';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('account.profile.title');

export default function AccountProfilePage() {
  return <ProfileView />;
}
