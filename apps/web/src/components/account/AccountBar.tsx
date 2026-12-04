'use client';

import { LogOut } from 'lucide-react';
import { usePathname, useRouter } from 'next/navigation';

import { useMutation } from '@netpulse/api-client/react';
import { Button, Tabs } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './account.module.css';

const SECTIONS = [
  { id: 'overview', href: '/account' },
  { id: 'profile', href: '/account/profile' },
  { id: 'organizations', href: '/account/organizations' },
  { id: 'security', href: '/account/security' },
  { id: 'apiKeys', href: '/account/api-keys' },
  { id: 'notifications', href: '/account/notifications' },
  { id: 'data', href: '/account/data' },
] as const;

type SectionId = (typeof SECTIONS)[number]['id'];

function currentSection(pathname: string): SectionId {
  for (const section of SECTIONS) {
    if (
      section.id !== 'overview' &&
      (pathname === section.href || pathname.startsWith(`${section.href}/`))
    ) {
      return section.id;
    }
  }
  return 'overview';
}

/** Sections of the signed-in area, who is signed in, and the way out. */
export function AccountBar({ name }: { name: string }) {
  const t = useT();
  const pathname = usePathname();
  return (
    <div className={styles.bar}>
      <Tabs
        aria-label={t('account.tabs.label')}
        selectedKey={currentSection(pathname)}
        items={SECTIONS.map((section) => ({
          id: section.id,
          label: t(`account.tabs.${section.id}`),
          href: section.href,
        }))}
      />
      <div className={styles.identity}>
        <span>{t('account.signedInAs', { name })}</span>
        <SignOutButton />
      </div>
    </div>
  );
}

export function SignOutButton() {
  const t = useT();
  const router = useRouter();
  const logout = useMutation((api) => api.public.auth.logout());
  return (
    <Button
      variant="secondary"
      size="sm"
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
