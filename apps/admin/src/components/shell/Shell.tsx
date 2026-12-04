'use client';

import {
  ExternalLink,
  LockKeyhole,
  LogOut,
  Menu as MenuIcon,
  Search,
  UserRound,
} from 'lucide-react';
import { usePathname, useRouter } from 'next/navigation';
import { useCallback, useMemo, useState, type ReactNode } from 'react';

import type { ObservedState, SearchResult } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { writeLocaleCookie, type Locale } from '@netpulse/i18n';
import {
  CommandPalette,
  Drawer,
  IconButton,
  Kbd,
  LocaleSwitch,
  Logo,
  Menu,
  RouterLink,
  Sidebar,
  StatusMark,
  TopBar,
  useCommandPaletteShortcut,
  type CommandSection,
  type SidebarGroup,
} from '@netpulse/ui';

import { EmergencyStopControl } from '@/components/ops/EmergencyStop';
import { useT } from '@/i18n/client';
import { canSee, ROUTE_GROUPS, ROUTES } from '@/routes';

import { SIDEBAR_COOKIE } from './constants';
import { RouteIcon } from './icons';
import { useSession } from './session';
import styles from './Shell.module.css';

export interface ShellProps {
  brandName: string;
  publicUrl: string;
  /** State of the platform itself, null when the API did not say. */
  platform: ObservedState | null;
  initialCollapsed: boolean;
  children: ReactNode;
}

/**
 * Frame of the console: sidebar with the routes the role may see, top bar with search,
 * platform state, language and account. Below 900 px the sidebar moves into a drawer.
 */
export function Shell({ brandName, publicUrl, platform, initialCollapsed, children }: ShellProps) {
  const t = useT();
  const session = useSession();
  const pathname = usePathname();
  const router = useRouter();
  const api = useApiClient();
  const [collapsed, setCollapsed] = useState(initialCollapsed);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);

  useCommandPaletteShortcut(() => setSearchOpen(true));

  const visible = useMemo(
    () => ROUTES.filter((route) => canSee(route, session.permissions)),
    [session.permissions],
  );

  const groups = useMemo<SidebarGroup[]>(
    () =>
      ROUTE_GROUPS.map((group) => ({
        id: group,
        ...(group === 'overview' ? {} : { title: t(`nav.groups.${group}`) }),
        items: visible
          .filter((route) => route.group === group)
          .map((route) => ({
            id: route.id,
            label: t(`routes.${route.id}.title`),
            href: route.href,
            icon: <RouteIcon name={route.icon} />,
          })),
      })).filter((group) => group.items.length > 0),
    [t, visible],
  );

  const pages = useMemo<CommandSection[]>(
    () => [
      {
        id: 'pages',
        title: t('shell.pages'),
        items: visible.map((route) => ({
          id: route.id,
          label: t(`routes.${route.id}.title`),
          detail: route.href,
          href: route.href,
          icon: <RouteIcon name={route.icon} />,
          keywords: [t(`nav.groups.${route.group}`)],
        })),
      },
    ],
    [t, visible],
  );

  const search = useCallback(
    async (query: string, signal: AbortSignal): Promise<CommandSection[]> => {
      // The server answers queries of 2 to 100 characters. Pages are matched locally all the same.
      const text = query.trim();
      if ([...text].length < 2) return [];
      const found = await api.admin.search(text.slice(0, 100), undefined, { signal });
      const items = found.data.results.map((result: SearchResult) => {
        const kind = isSearchKind(result.kind) ? t(`shell.kind.${result.kind}`) : result.kind;
        return {
          id: `${result.kind}:${result.id}`,
          label: result.title,
          detail: result.subtitle === '' ? kind : `${kind} · ${result.subtitle}`,
          href: result.href,
        };
      });
      return [{ id: 'results', title: t('shell.results'), items }];
    },
    [api, t],
  );

  const changeCollapsed = (next: boolean) => {
    setCollapsed(next);
    document.cookie = `${SIDEBAR_COOKIE}=${next ? 'collapsed' : 'open'}; Path=/; SameSite=Lax; Max-Age=31536000`;
  };

  const changeLocale = (locale: Locale) => {
    writeLocaleCookie(locale);
    router.refresh();
  };

  const signOut = async () => {
    try {
      await api.admin.auth.logout();
    } finally {
      router.push('/login');
      router.refresh();
    }
  };

  const navigate = useCallback((href: string) => router.push(href), [router]);

  const header = (isCollapsed: boolean) => (
    <Logo name={brandName} href="/" markOnly={isCollapsed} suffix={t('shell.suffix')} size="sm" />
  );

  return (
    <div className={styles.frame} data-collapsed={collapsed || undefined}>
      <a className="np-skip-link" href="#content">
        {t('ui.nav.skipToContent')}
      </a>
      <div className={styles.side}>
        <Sidebar
          groups={groups}
          currentPath={pathname}
          header={header}
          collapsed={collapsed}
          onCollapsedChange={changeCollapsed}
        />
      </div>
      <div className={styles.main}>
        <TopBar
          className={styles.top}
          start={
            <IconButton
              className={styles.menuButton}
              label={t('ui.nav.openMenu')}
              aria-expanded={drawerOpen}
              onPress={() => setDrawerOpen(true)}
            >
              <MenuIcon />
            </IconButton>
          }
          center={
            // The visible text is the accessible name. The shortcut is announced through
            // aria-keyshortcuts, not read as part of the name.
            <button
              type="button"
              className={styles.search}
              aria-keyshortcuts="Control+K Meta+K"
              onClick={() => setSearchOpen(true)}
            >
              <Search aria-hidden="true" className={styles.searchIcon} />
              <span className={styles.searchText}>{t('shell.searchHint')}</span>
              <span aria-hidden="true" className={styles.kbd}>
                <Kbd keys={['Ctrl', 'K']} />
              </span>
            </button>
          }
          end={
            <>
              <EmergencyStopControl />
              <PlatformState state={platform} />
              <LocaleSwitch onChange={changeLocale} />
              <Menu
                aria-label={t('shell.account')}
                placement="bottom end"
                trigger={
                  <IconButton label={t('shell.account')}>
                    <UserRound />
                  </IconButton>
                }
                items={[
                  {
                    type: 'section',
                    id: 'who',
                    title: session.user.display_name,
                    items: [
                      {
                        id: 'role',
                        label: session.user.email,
                        description: t('shell.role', {
                          role: t(`state.role.${session.user.role}`),
                        }),
                        disabled: true,
                      },
                    ],
                  },
                  { type: 'separator', id: 'sep' },
                  {
                    id: 'security',
                    label: t('routes.security.title'),
                    icon: <LockKeyhole />,
                    href: '/security',
                  },
                  {
                    id: 'public',
                    label: t('shell.publicSite'),
                    icon: <ExternalLink />,
                    href: publicUrl,
                  },
                  {
                    id: 'signout',
                    label: t('shell.signOut'),
                    icon: <LogOut />,
                    onAction: () => void signOut(),
                  },
                ]}
              />
            </>
          }
        />
        <main id="content" className={styles.content}>
          {children}
        </main>
      </div>

      <Drawer
        isOpen={drawerOpen}
        onOpenChange={setDrawerOpen}
        title={t('ui.nav.menu')}
        side="left"
        size="sm"
        className={styles.drawer}
      >
        <Sidebar
          className={styles.drawerSidebar}
          groups={groups}
          currentPath={pathname}
          onNavigate={() => setDrawerOpen(false)}
        />
      </Drawer>

      <CommandPalette
        isOpen={searchOpen}
        onOpenChange={setSearchOpen}
        sections={pages}
        search={search}
        onNavigate={navigate}
        placeholder={t('shell.searchHint')}
      />
    </div>
  );
}

const SEARCH_KINDS = ['node', 'target', 'incident', 'asn', 'user'] as const;

/** Kinds of GET /search with a label. A kind of a newer server is shown as it comes. */
function isSearchKind(kind: string): kind is (typeof SEARCH_KINDS)[number] {
  return (SEARCH_KINDS as readonly string[]).includes(kind);
}

function PlatformState({ state }: { state: ObservedState | null }) {
  const t = useT();
  if (state === null) {
    return (
      <span className={styles.platform} title={t('shell.platformUnknown')}>
        <StatusMark state="unknown" size="sm" />
        <span className={styles.platformText}>{t('shell.platform')}</span>
        <span className="np-visually-hidden">{t('shell.platformUnknown')}</span>
      </span>
    );
  }
  const word = t(`state.observed.${state}`);
  return (
    <RouterLink
      href="/health"
      className={styles.platform}
      title={t('shell.platformState', { state: word })}
    >
      <StatusMark state={state} size="sm" />
      <span className={styles.platformText}>{t('shell.platform')}</span>
      <span className={styles.platformWord}>{word}</span>
    </RouterLink>
  );
}
