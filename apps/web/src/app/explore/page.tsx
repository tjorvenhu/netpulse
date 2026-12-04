import type { MeasurementType } from '@netpulse/api-client';
import { PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

import { ExploreView, type ExploreTab } from './ExploreView';
import type { Scope } from './ScopeBar';

export const generateMetadata = titled('explore.title');

type SearchParams = Record<string, string | string[] | undefined>;

interface Props {
  searchParams: Promise<SearchParams>;
}

const TYPES = new Set(['ping', 'dns', 'http', 'tcp', 'tls', 'traceroute', 'ntp', 'quic', 'throughput']);

function first(params: SearchParams, key: string): string | null {
  const value = params[key];
  const text = Array.isArray(value) ? value[0] : value;
  return text && text.trim() !== '' ? text.trim() : null;
}

/** The scope from the address, so country, network and target pages can link into Explore. */
function readScope(params: SearchParams): Scope {
  const country = first(params, 'country');
  const asn = Number(first(params, 'asn')?.replace(/^AS/i, ''));
  const ip = first(params, 'ip_version');
  const type = first(params, 'type');
  return {
    country: country && /^[A-Za-z]{2}$/.test(country) ? country.toUpperCase() : null,
    asn: Number.isInteger(asn) && asn > 0 && asn <= 4294967295 ? asn : null,
    target: first(params, 'target'),
    ipVersion: ip === '4' ? 4 : ip === '6' ? 6 : null,
    type: type && TYPES.has(type) ? (type as MeasurementType) : null,
  };
}

function readTab(params: SearchParams): ExploreTab {
  const view = first(params, 'view');
  return view === 'groups' || view === 'matrix' ? view : 'series';
}

export default async function ExplorePage({ searchParams }: Props) {
  const { t } = await getI18n();
  const params = await searchParams;

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('explore.title')} description={t('explore.description')} />
      <ExploreView initialScope={readScope(params)} initialTab={readTab(params)} />
    </div>
  );
}
