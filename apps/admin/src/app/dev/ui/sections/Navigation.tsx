'use client';

import {
  Activity,
  CircleUser,
  Crosshair,
  Globe,
  HeartPulse,
  LayoutDashboard,
  LogOut,
  Menu as MenuIcon,
  Network,
  Search,
  Server,
  TriangleAlert,
  Users,
} from 'lucide-react';
import { useState } from 'react';

import {
  Button,
  cx,
  DefinitionList,
  findActiveHref,
  IconButton,
  Kbd,
  LocaleSwitch,
  Logo,
  Menu,
  StatusText,
  Tabs,
  TopBar,
  Sidebar,
  Value,
  type MenuEntry,
  type SidebarGroup,
  type TabItem,
} from '@netpulse/ui';

import { useBrandName, useChangeLocale, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

type NodeTab = 'summary' | 'measurements' | 'incidents' | 'audit';

const NODE_TABS: TabItem<NodeTab>[] = [
  { id: 'summary', label: 'Summary' },
  { id: 'measurements', label: 'Measurements', count: 1284 },
  { id: 'incidents', label: 'Incidents', count: 0 },
  { id: 'audit', label: 'Audit log', disabled: true },
];

const LINK_TABS: TabItem[] = [
  { id: 'tabs', label: 'Tabs', href: '#c-tabs' },
  { id: 'sidebar', label: 'Sidebar', href: '#c-sidebar' },
  { id: 'topbar', label: 'TopBar', href: '#c-topbar' },
];

const TAB_FACTS: Record<NodeTab, { term: string; value: number | null; unit: 'ms' | 'integer' }[]> = {
  summary: [
    { term: 'Median latency', value: 18.4, unit: 'ms' },
    { term: 'Assignments', value: 42, unit: 'integer' },
  ],
  measurements: [
    { term: 'Per minute', value: 96, unit: 'integer' },
    { term: 'Failed, 1 h', value: 3, unit: 'integer' },
  ],
  incidents: [{ term: 'Open', value: 0, unit: 'integer' }],
  audit: [{ term: 'Entries', value: null, unit: 'integer' }],
};

function TabsExample() {
  const [linked, setLinked] = useState('tabs');
  return (
    <>
      <Variant label="items, children" layout="block">
        <Tabs aria-label="Node details" items={NODE_TABS} defaultSelectedKey="summary">
          {(key) => (
            <div className={styles.fieldWide}>
              <DefinitionList
                items={TAB_FACTS[key].map((fact) => ({
                  id: fact.term,
                  term: fact.term,
                  value: <Value value={fact.value} unit={fact.unit} />,
                }))}
              />
            </div>
          )}
        </Tabs>
      </Variant>
      <Variant label="href, selectedKey" layout="block">
        <Tabs
          aria-label="Examples of this section"
          items={LINK_TABS}
          selectedKey={linked}
          onSelectionChange={setLinked}
        >
          {/* Without a panel the selected tab points at an element that does not exist. */}
          {(key) => (
            <code className={cx('np-mono', styles.readout)}>
              {LINK_TABS.find((item) => item.id === key)?.href}
            </code>
          )}
        </Tabs>
      </Variant>
    </>
  );
}

const SIDEBAR_GROUPS: SidebarGroup[] = [
  {
    id: 'overview',
    items: [{ id: 'overview', label: 'Overview', href: '#sidebar-overview', icon: <LayoutDashboard /> }],
  },
  {
    id: 'infrastructure',
    title: 'Infrastructure',
    items: [
      { id: 'nodes', label: 'Nodes', href: '#sidebar-nodes', icon: <Server />, badge: '214' },
      { id: 'networks', label: 'Networks', href: '#sidebar-networks', icon: <Network /> },
      { id: 'coverage', label: 'Coverage', href: '#sidebar-coverage', icon: <Globe /> },
    ],
  },
  {
    id: 'measurements',
    title: 'Measurements',
    items: [
      { id: 'live', label: 'Live Measurements', href: '#sidebar-live', icon: <Activity /> },
      { id: 'targets', label: 'Target Registry', href: '#sidebar-targets', icon: <Crosshair /> },
    ],
  },
  {
    id: 'operations',
    title: 'Operations',
    items: [
      { id: 'incidents', label: 'Incidents', href: '#sidebar-incidents', icon: <TriangleAlert />, badge: '3' },
      { id: 'health', label: 'System Health', href: '#sidebar-health', icon: <HeartPulse /> },
      { id: 'contributors', label: 'Contributors', href: '#sidebar-contributors', icon: <Users /> },
    ],
  },
];

const ACTIVE_PATHS = ['/nodes', '/nodes/0195c7a0', '/nodes-archive', '/'];

function SidebarExample() {
  const brand = useBrandName();
  const [collapsed, setCollapsed] = useState(false);
  return (
    <>
      <Variant label="groups, collapsed" layout="block">
        <div className={cx(styles.frame, styles.frameTall)}>
          <Sidebar
            groups={SIDEBAR_GROUPS}
            currentPath="#sidebar-nodes"
            collapsed={collapsed}
            onCollapsedChange={setCollapsed}
            aria-label="Sample navigation"
            header={(isCollapsed) => <Logo name={brand} suffix="Operations" size="sm" markOnly={isCollapsed} />}
            footer={(isCollapsed) => (isCollapsed ? <span className="np-mono">1.4</span> : <span className="np-mono">1.4.2</span>)}
          />
          <div className={styles.frameFill} />
        </div>
      </Variant>
      <Variant label="findActiveHref()" layout="stack">
        {ACTIVE_PATHS.map((path) => (
          <code key={path} className={cx('np-mono', styles.readout)}>
            {path}: {String(findActiveHref(['/', '/nodes', '/networks'], path))}
          </code>
        ))}
      </Variant>
    </>
  );
}

const ACCOUNT_ITEMS: MenuEntry[] = [
  { id: 'role', label: 'Role: operator', disabled: true },
  { type: 'separator', id: 'separator' },
  { id: 'sign-out', label: 'Sign out', icon: <LogOut /> },
];

function TopBarExample() {
  const changeLocale = useChangeLocale();
  return (
    <div className={styles.frame}>
      <div className={styles.frameFill}>
        <TopBar
          start={
            <>
              <IconButton label="Open menu">
                <MenuIcon />
              </IconButton>
              <span>Nodes</span>
            </>
          }
          center={
            <Button iconStart={<Search />} iconEnd={<Kbd keys={['Ctrl', 'K']} />} fullWidth>
              Search or jump to
            </Button>
          }
          end={
            <>
              <StatusText state="operational" />
              <LocaleSwitch onChange={changeLocale} />
              <Menu
                aria-label="Account"
                placement="bottom end"
                trigger={
                  <IconButton label="Account">
                    <CircleUser />
                  </IconButton>
                }
                items={ACCOUNT_ITEMS}
              />
            </>
          }
        />
      </div>
    </div>
  );
}

function LocaleSwitchExample() {
  const changeLocale = useChangeLocale();
  return (
    <Variant label="onChange">
      <LocaleSwitch onChange={changeLocale} />
    </Variant>
  );
}

export const navigation: SectionDef = {
  id: 'navigation',
  title: 'Navigation',
  examples: [
    { name: 'Tabs', Component: TabsExample },
    { name: 'Sidebar', Component: SidebarExample },
    { name: 'TopBar', Component: TopBarExample },
    { name: 'LocaleSwitch', Component: LocaleSwitchExample },
  ],
};
