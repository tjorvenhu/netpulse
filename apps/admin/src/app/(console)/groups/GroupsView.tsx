'use client';

import { useState } from 'react';

import type { Envelope, NodeGroup, NodePolicy } from '@netpulse/api-client';
import { PageHeader, Tabs } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import { GroupsTab } from './GroupsTab';
import { PoliciesTab } from './PoliciesTab';

type TabId = 'groups' | 'policies';

export interface GroupsViewProps {
  groups: Envelope<NodeGroup[]> | undefined;
  policies: Envelope<NodePolicy[]> | undefined;
  tab: TabId;
  groupId: string | null;
  policyId: string | null;
}

export function GroupsView({ groups, policies, tab: initialTab, groupId, policyId }: GroupsViewProps) {
  const t = useT();
  const [tab, setTab] = useState<TabId>(initialTab);

  const change = (next: TabId) => {
    setTab(next);
    const url = next === 'policies' ? `${window.location.pathname}?tab=policies` : window.location.pathname;
    window.history.replaceState(window.history.state, '', url);
  };

  return (
    <>
      <PageHeader
        title={t('routes.groups.title')}
        description={t('routes.groups.description')}
        demo={groups?.meta.demo ?? policies?.meta.demo}
      />
      <Tabs<TabId>
        aria-label={t('opsNodes.groups.tabsLabel')}
        items={[
          { id: 'groups', label: t('opsNodes.groups.tabGroups'), count: groups?.page?.total ?? undefined },
          { id: 'policies', label: t('opsNodes.groups.tabPolicies'), count: policies?.page?.total ?? undefined },
        ]}
        selectedKey={tab}
        onSelectionChange={change}
      >
        {(selected) =>
          selected === 'groups' ? (
            <GroupsTab initial={groups} openId={groupId} />
          ) : (
            <PoliciesTab initial={policies} openId={policyId} />
          )
        }
      </Tabs>
    </>
  );
}
