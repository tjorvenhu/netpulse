'use client';

import NextLink from 'next/link';
import { forwardRef, type ReactNode } from 'react';

import { GlobeView, type GlobeHandle, type GlobeViewProps } from '@netpulse/globe';
import { useLocale } from '@netpulse/i18n/react';

import { dictionaries } from '@/i18n/dictionaries';

function GlobeLink({ href, className, children }: { href: string; className?: string | undefined; children?: ReactNode }) {
  return (
    <NextLink href={href} className={className}>
      {children}
    </NextLink>
  );
}

export type SiteGlobeProps = Omit<GlobeViewProps, 'labels' | 'locale' | 'linkComponent'>;

/**
 * The globe of @netpulse/globe with the strings of the site dictionary, the active locale and
 * client navigation. Assets are served from /globe (copied by `pnpm globe-assets`).
 */
export const SiteGlobe = forwardRef<GlobeHandle, SiteGlobeProps>(function SiteGlobe(props, ref) {
  const locale = useLocale();
  return <GlobeView ref={ref} {...props} labels={dictionaries[locale].globe} locale={locale} linkComponent={GlobeLink} />;
});
