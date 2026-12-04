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
  return settle(api.public.targets.get(slug));
};

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { slug } = await params;
  const result = await loadTarget(decodeURIComponent(slug));
  return { title: result.ok ? result.envelope.data.name : decodeURIComponent(slug) };
}

/** Any public target: cloud region, service, anchor, exchange, resolver. */
export default async function TargetPage({ params }: Props) {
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
  const category = result.envelope.data.category;
  const back =
    category === 'cloud'
      ? { href: '/cloud', label: t('cloud.title') }
      : category === 'ixp'
        ? { href: '/ixps', label: t('ixps.title') }
        : category.startsWith('dns')
          ? { href: '/dns', label: t('dns.title') }
          : { href: '/services', label: t('services.title') };
  return <TargetDetailView envelope={result.envelope} back={back} />;
}
