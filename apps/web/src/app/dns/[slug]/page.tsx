import type { Metadata } from 'next';
import { notFound } from 'next/navigation';

import { settle } from '@netpulse/api-client';
import { ErrorState } from '@netpulse/ui';

import { TargetDetailView } from '@/components/data/TargetDetailView';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';

interface Props {
  params: Promise<{ slug: string }>;
}

const loadTarget = async (slug: string) => {
  const api = await getApi();
  return settle(api.public.dns.get(slug));
};

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { slug } = await params;
  const result = await loadTarget(decodeURIComponent(slug));
  return { title: result.ok ? result.envelope.data.name : decodeURIComponent(slug) };
}

/** One resolver, root or TLD server. */
export default async function DnsTargetPage({ params }: Props) {
  const { slug } = await params;
  const { t } = await getI18n();
  const result = await loadTarget(decodeURIComponent(slug));
  if (!result.ok) {
    if (result.problem.status === 404) notFound();
    return (
      <div className="np-page">
        <ErrorState problem={result.problem} />
      </div>
    );
  }
  return <TargetDetailView envelope={result.envelope} back={{ href: '/dns', label: t('dns.title') }} />;
}
