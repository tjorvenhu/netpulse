'use client';

import { useState } from 'react';

import { Tabs } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { GroupsTab } from './GroupsTab';
import { MatrixTab } from './MatrixTab';
import { ScopeBar, type Scope } from './ScopeBar';
import { SeriesTab } from './SeriesTab';

export type ExploreTab = 'series' | 'groups' | 'matrix';

export interface ExploreViewProps {
  initialScope: Scope;
  initialTab: ExploreTab;
}

/**
 * Free queries over the public endpoints: one metric over time, aggregates grouped by
 * dimensions, and the latency between regions. The scope (country, network, IP version, type)
 * applies to the first two.
 */
export function ExploreView({ initialScope, initialTab }: ExploreViewProps) {
  const t = useT();
  const [scope, setScope] = useState<Scope>(initialScope);
  const [tab, setTab] = useState<ExploreTab>(initialTab);

  return (
    <div className="np-stack">
      {tab === 'matrix' ? null : <ScopeBar scope={scope} onChange={setScope} />}
      <Tabs<ExploreTab>
        aria-label={t('explore.tabsLabel')}
        selectedKey={tab}
        onSelectionChange={setTab}
        items={[
          { id: 'series', label: t('explore.tabs.series') },
          { id: 'groups', label: t('explore.tabs.groups') },
          { id: 'matrix', label: t('explore.tabs.matrix') },
        ]}
      >
        {(key) =>
          key === 'series' ? <SeriesTab scope={scope} /> : key === 'groups' ? <GroupsTab scope={scope} /> : <MatrixTab />
        }
      </Tabs>
    </div>
  );
}
