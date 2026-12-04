import type { Metadata, Viewport } from 'next';
import type { ReactNode } from 'react';
import { headers } from 'next/headers';

import '@netpulse/ui/styles.css';
import './site.css';

import { DemoBanner } from '@netpulse/ui';

import { SiteFooter } from '@/components/site/SiteFooter';
import { SiteNav } from '@/components/site/SiteNav';
import { getI18n } from '@/i18n/server';
import { getConfig, getSiteMeta } from '@/lib/api';

import { Providers } from './providers';

export async function generateMetadata(): Promise<Metadata> {
  const config = getConfig();
  const { t } = await getI18n();
  return {
    metadataBase: new URL(config.publicUrl),
    title: {
      default: config.brandName,
      template: t('meta.titleTemplate', { page: '%s', brand: config.brandName }),
    },
    description: t('meta.description'),
    applicationName: config.brandName,
    robots: config.demo ? { index: false, follow: false } : undefined,
  };
}

export const viewport: Viewport = {
  colorScheme: 'dark',
  width: 'device-width',
  initialScale: 1,
};

export default async function RootLayout({ children }: { children: ReactNode }) {
  const config = getConfig();
  const [{ locale, t }, siteMeta, requestHeaders] = await Promise.all([
    getI18n(),
    getSiteMeta(),
    headers(),
  ]);

  return (
    <html lang={locale}>
      <head>
        {/* React Aria reads the nonce from here for the <style> element it inserts. */}
        <meta property="csp-nonce" nonce={requestHeaders.get('x-nonce') ?? undefined} />
      </head>
      <body>
        <Providers locale={locale}>
          <a className="np-skip-link" href="#content">
            {t('ui.nav.skipToContent')}
          </a>
          {config.demo ? <DemoBanner /> : null}
          <SiteNav brandName={config.brandName} />
          <main id="content" className="site-main">
            {children}
          </main>
          <SiteFooter
            brandName={config.brandName}
            docsUrl={siteMeta?.urls.docs ?? null}
            repositoryUrl={siteMeta?.urls.repository ?? null}
            attributions={siteMeta?.attributions ?? null}
          />
        </Providers>
      </body>
    </html>
  );
}
