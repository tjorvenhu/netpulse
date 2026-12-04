import { settle } from '@netpulse/api-client';

import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';
import { findRoute } from '@/routes';

import { GroupsView } from './GroupsView';

export const generateMetadata = titled('routes.groups.title');

interface GroupsPageProps {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}

function one(value: string | string[] | undefined): string | null {
  const text = Array.isArray(value) ? value[0] : value;
  return text ? text : null;
}

export default async function GroupsPage({ searchParams }: GroupsPageProps) {
  const route = findRoute('groups');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const [api, query] = await Promise.all([getApi(), searchParams]);
  const policyId = one(query.policy);
  const tab = one(query.tab) === 'policies' || policyId ? 'policies' : 'groups';
  // Lists that fail here load again in the browser, where the table shows the error.
  const [groups, policies] = await Promise.all([settle(api.admin.groups.list({ limit: 50 })), settle(api.admin.policies.list({ limit: 50 }))]);
  return (
    <div className="np-page np-stack">
      <GroupsView
        groups={groups.ok ? groups.envelope : undefined}
        policies={policies.ok ? policies.envelope : undefined}
        tab={tab}
        groupId={one(query.group)}
        policyId={policyId}
      />
    </div>
  );
}
