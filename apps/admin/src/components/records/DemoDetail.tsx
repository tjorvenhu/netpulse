'use client';

import type { ReactNode } from 'react';

import type { ApiClient, Envelope } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import { Skeleton } from '@netpulse/ui';

import { CampaignDetailView } from '@/app/(console)/campaigns/[id]/CampaignDetailView';
import { PlanDetailView } from '@/app/(console)/plans/[id]/PlanDetailView';
import { ProviderDetailView } from '@/app/(console)/providers/[id]/ProviderDetailView';
import { TargetDetailView } from '@/app/(console)/targets/[id]/TargetDetailView';

export type DemoDetailKind = 'target' | 'campaign' | 'plan' | 'provider';

interface DemoDetailProps {
  kind: DemoDetailKind;
  id: string;
  /** What the server would have shown: rendered when the browser does not know the id either. */
  fallback: ReactNode;
}

/**
 * The demo keeps what an operator creates in the browser only, so the server renders a 404 for
 * it. In demo mode the detail pages hand that case to this component, which asks the demo in
 * the browser. A real installation never gets here.
 */
export function DemoDetail({ kind, id, fallback }: DemoDetailProps) {
  switch (kind) {
    case 'target':
      return (
        <Loaded
          id={`target/${id}`}
          load={(client, signal) => client.admin.targets.get(id, { signal })}
          render={(initial) => <TargetDetailView initial={initial} />}
          fallback={fallback}
        />
      );
    case 'campaign':
      return (
        <Loaded
          id={`campaign/${id}`}
          load={(client, signal) => client.admin.campaigns.get(id, { signal })}
          render={(initial) => <CampaignDetailView id={id} initial={initial} />}
          fallback={fallback}
        />
      );
    case 'plan':
      return (
        <Loaded
          id={`plan/${id}`}
          load={(client, signal) => client.admin.plans.get(id, { signal })}
          render={(initial) => <PlanDetailView id={id} initial={initial} />}
          fallback={fallback}
        />
      );
    case 'provider':
      return (
        <Loaded
          id={`provider/${id}`}
          load={(client, signal) => client.admin.providers.get(id, { signal })}
          render={(initial) => <ProviderDetailView initial={initial} />}
          fallback={fallback}
        />
      );
  }
}

function Loaded<T>({
  id,
  load,
  render,
  fallback,
}: {
  id: string;
  load: (client: ApiClient, signal: AbortSignal) => Promise<Envelope<T>>;
  render: (initial: Envelope<T>) => ReactNode;
  fallback: ReactNode;
}) {
  const query = useQuery<T>(`demo-detail/${id}`, load);
  if (query.error) return <>{fallback}</>;
  if (!query.envelope) return <Skeleton variant="block" height={320} />;
  return <>{render(query.envelope)}</>;
}
