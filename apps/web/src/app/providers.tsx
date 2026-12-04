'use client';

import NextLink from 'next/link';
import { useRouter } from 'next/navigation';
import { useCallback, type ReactNode } from 'react';

import { ApiProvider } from '@netpulse/api-client/react';
import type { Locale } from '@netpulse/i18n';
import { I18nProvider } from '@netpulse/i18n/react';
import { UiProvider, type LinkComponentProps } from '@netpulse/ui';

function AppLink({ href, ...rest }: LinkComponentProps) {
  return <NextLink href={href} {...rest} />;
}

export function Providers({ locale, children }: { locale: Locale; children: ReactNode }) {
  const router = useRouter();
  const navigate = useCallback((href: string) => router.push(href), [router]);
  return (
    <I18nProvider locale={locale}>
      <ApiProvider>
        <UiProvider link={AppLink} navigate={navigate}>
          {children}
        </UiProvider>
      </ApiProvider>
    </I18nProvider>
  );
}
