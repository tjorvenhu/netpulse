'use client';

import { useState } from 'react';

import { Tabs } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { DEFAULT_GROUPS, DEFAULT_SERIES, type ExploreState, type ExploreTab, type Scope } from './exploreState';
import { GroupsTab } from './GroupsTab';
import { MatrixTab } from './MatrixTab';
import { SavedViews } from './SavedViews';
import { ScopeBar } from './ScopeBar';
import { SeriesTab } from './SeriesTab';

export type { ExploreTab } from './exploreState';

export interface ExploreViewProps {
  initialScope: Scope;
  initialTab: ExploreTab;
  /** A signed-in account can save and load views. */
  signedIn: boolean;
}

/**
 * Free queries over the public endpoints: one metric over time, aggregates grouped by
 * dimensions, and the latency between regions. The scope (country, network, IP version, type)
 * applies to the first two.
 */
export function ExploreView({ initialScope, initialTab, signedIn }: ExploreViewProps) {
  const t = useT();
  const [state, setState] = useState<ExploreState>({
    tab: initialTab,
    scope: initialScope,
    series: DEFAULT_SERIES,
    groups: DEFAULT_GROUPS,
  });
  const { tab, scope } = state;

  return (
    <div className="np-stack">
      <SavedViews signedIn={signedIn} state={state} onLoad={setState} />
      {tab === 'matrix' ? null : <ScopeBar scope={scope} onChange={(next) => setState((s) => ({ ...s, scope: next }))} />}
      <Tabs<ExploreTab>
        aria-label={t('explore.tabsLabel')}
        selectedKey={tab}
        onSelectionChange={(next) => setState((s) => ({ ...s, tab: next }))}
        items={[
          { id: 'series', label: t('explore.tabs.series') },
          { id: 'groups', label: t('explore.tabs.groups') },
          { id: 'matrix', label: t('explore.tabs.matrix') },
        ]}
      >
        {(key) =>
          key === 'series' ? (
            <SeriesTab scope={scope} settings={state.series} onSettingsChange={(series) => setState((s) => ({ ...s, series }))} />
          ) : key === 'groups' ? (
            <GroupsTab scope={scope} settings={state.groups} onSettingsChange={(groups) => setState((s) => ({ ...s, groups }))} />
          ) : (
            <MatrixTab />
          )
        }
      </Tabs>
    </div>
  );
}
