'use client';

import { LogOut } from 'lucide-react';
import { useRouter } from 'next/navigation';

import { useMutation } from '@netpulse/api-client/react';
import { Button } from '@netpulse/ui';

import { useT } from '@/i18n/client';

export function SignOutButton() {
  const t = useT();
  const router = useRouter();
  const logout = useMutation((api) => api.public.auth.logout());
  return (
    <Button
      variant="secondary"
      iconStart={<LogOut aria-hidden="true" />}
      loading={logout.isPending}
      onPress={() => {
        void logout.run(undefined).then(() => router.refresh());
      }}
    >
      {t('account.signOut')}
    </Button>
  );
}
