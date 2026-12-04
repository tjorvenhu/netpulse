'use client';

import NextLink from 'next/link';
import { useMemo, type ReactNode } from 'react';

import type { GlobeData } from '@netpulse/api-client';
import { defaultHrefFor, GlobeView, type GlobeEntity } from '@netpulse/globe';
import { localizeTitles } from '@netpulse/i18n';
import { useLocale } from '@netpulse/i18n/react';

import { useT } from '@/i18n/client';
import { dictionaries } from '@/i18n/dictionaries';

function GlobeLink({ href, className, children }: { href: string; className?: string | undefined; children?: ReactNode }) {
  return (
    <NextLink href={href} className={className}>
      {children}
    </NextLink>
  );
}

/**
 * Points carry paths of the public website. Here only incidents link, to the incident page of
 * the operations center, which takes the public ID as well.
 */
function hrefFor(entity: GlobeEntity): string | null {
  return entity.type === 'incident' ? defaultHrefFor(entity) : null;
}

/** The public globe (GET /api/v1/globe) in the overview. Assets come from /globe (`pnpm globe-assets`). */
export function OverviewGlobe({ data, dataTime, demo }: { data: GlobeData | undefined; dataTime: string | null | undefined; demo: boolean | undefined }) {
  const locale = useLocale();
  const t = useT();
  const localized = useMemo(
    () => (data ? { ...data, incidents: localizeTitles(t, data.incidents) } : data),
    [data, t],
  );
  return (
    <GlobeView
      data={localized}
      dataTime={dataTime}
      demo={demo}
      labels={dictionaries[locale].globe}
      locale={locale}
      linkComponent={GlobeLink}
      hrefFor={hrefFor}
      storageKey="admin.overview.globe"
    />
  );
}
