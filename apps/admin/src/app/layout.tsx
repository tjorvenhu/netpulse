import type { Metadata, Viewport } from 'next';
import type { ReactNode } from 'react';
import { headers } from 'next/headers';

import '@netpulse/ui/styles.css';
import './admin.css';

import { DemoBanner } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getConfig } from '@/lib/api';

import { Providers } from './providers';

export async function generateMetadata(): Promise<Metadata> {
  const config = getConfig();
  const { t } = await getI18n();
  return {
    metadataBase: new URL(config.adminUrl),
    title: {
      default: t('meta.defaultTitle', { brand: config.brandName }),
      template: t('meta.titleTemplate', { page: '%s', brand: config.brandName }),
    },
    applicationName: t('meta.defaultTitle', { brand: config.brandName }),
    robots: { index: false, follow: false },
  };
}

export const viewport: Viewport = {
  colorScheme: 'dark',
  width: 'device-width',
  initialScale: 1,
};

/**
 * Root of the operations center. The console frame (sidebar, top bar, session check) is the
 * layout of the (console) group; sign-in and the component reference sit outside it.
 */
export default async function RootLayout({ children }: { children: ReactNode }) {
  const config = getConfig();
  const [{ locale }, requestHeaders] = await Promise.all([getI18n(), headers()]);

  return (
    <html lang={locale}>
      <head>
        {/* React Aria reads the nonce from here for the <style> element it inserts. */}
        <meta property="csp-nonce" nonce={requestHeaders.get('x-nonce') ?? undefined} />
      </head>
      <body>
        <Providers locale={locale}>
          {config.demo ? <DemoBanner /> : null}
          {children}
        </Providers>
      </body>
    </html>
  );
}
