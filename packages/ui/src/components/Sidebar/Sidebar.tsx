'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { PanelLeftClose, PanelLeftOpen } from 'lucide-react';
import type { ReactNode } from 'react';

import { cx } from '../../utils/cx';
import { RouterLink } from '../Link/LinkProvider';
import styles from './Sidebar.module.css';

export interface SidebarItem {
  id: string;
  label: string;
  href: string;
  /** A lucide icon element. Shown alone when the sidebar is collapsed. */
  icon?: ReactNode;
  /** A small count or mark at the right end. */
  badge?: ReactNode;
}

export interface SidebarGroup {
  id: string;
  /** Group heading. A group without title (the first one) has no heading. */
  title?: string;
  items: SidebarItem[];
}

export interface SidebarProps {
  groups: SidebarGroup[];
  /** Pathname of the current route. The entry with the longest matching href is active. */
  currentPath: string;
  /** Top of the sidebar, usually the Logo. Receives the collapsed state. */
  header?: ReactNode | ((collapsed: boolean) => ReactNode);
  /** Bottom of the sidebar, above the collapse button. */
  footer?: ReactNode | ((collapsed: boolean) => ReactNode);
  collapsed?: boolean;
  onCollapsedChange?: (collapsed: boolean) => void;
  /** Called after a navigation entry was activated, e.g. to close a mobile overlay. */
  onNavigate?: () => void;
  'aria-label'?: string;
  className?: string;
}

/** The href of the active entry: the longest one that equals the path or is a parent of it. */
export function findActiveHref(hrefs: string[], currentPath: string): string | null {
  let best: string | null = null;
  for (const href of hrefs) {
    const matches =
      href === '/' ? currentPath === '/' : currentPath === href || currentPath.startsWith(`${href}/`);
    if (matches && (best === null || href.length > best.length)) best = href;
  }
  return best;
}

/**
 * Grouped navigation of the operations center: 232 px wide, collapsible to 56 px with icons
 * only. The active entry has a brighter surface and a 2 px accent mark at its left edge.
 */
export function Sidebar({
  groups,
  currentPath,
  header,
  footer,
  collapsed = false,
  onCollapsedChange,
  onNavigate,
  'aria-label': ariaLabel,
  className,
}: SidebarProps) {
  const t = useSharedT();
  const activeHref = findActiveHref(
    groups.flatMap((group) => group.items.map((item) => item.href)),
    currentPath,
  );

  return (
    <aside className={cx(styles.sidebar, className)} data-collapsed={collapsed || undefined}>
      {header ? (
        <div className={styles.header}>{typeof header === 'function' ? header(collapsed) : header}</div>
      ) : null}
      <nav className={styles.nav} aria-label={ariaLabel ?? t('ui.nav.main')}>
        {groups.map((group) => (
          <div className={styles.group} key={group.id}>
            {group.title ? (
              <div className={styles.groupTitle} id={`np-sidebar-${group.id}`}>
                <span>{group.title}</span>
              </div>
            ) : null}
            <ul
              className={styles.items}
              {...(group.title ? { 'aria-labelledby': `np-sidebar-${group.id}` } : {})}
            >
              {group.items.map((item) => {
                const active = item.href === activeHref;
                return (
                  <li key={item.id}>
                    <RouterLink
                      href={item.href}
                      className={styles.item}
                      aria-current={active ? 'page' : undefined}
                      title={collapsed ? item.label : undefined}
                      onClick={onNavigate}
                    >
                      {item.icon ? (
                        <span className={styles.icon} aria-hidden="true">
                          {item.icon}
                        </span>
                      ) : null}
                      <span className={styles.label}>{item.label}</span>
                      {item.badge ? <span className={styles.badge}>{item.badge}</span> : null}
                    </RouterLink>
                  </li>
                );
              })}
            </ul>
          </div>
        ))}
      </nav>
      {footer ? (
        <div className={styles.footer}>{typeof footer === 'function' ? footer(collapsed) : footer}</div>
      ) : null}
      {onCollapsedChange ? (
        <button
          type="button"
          className={styles.collapse}
          aria-expanded={!collapsed}
          onClick={() => onCollapsedChange(!collapsed)}
        >
          <span className={styles.icon} aria-hidden="true">
            {collapsed ? <PanelLeftOpen /> : <PanelLeftClose />}
          </span>
          <span className={styles.label}>
            {collapsed ? t('ui.nav.expandSidebar') : t('ui.nav.collapseSidebar')}
          </span>
        </button>
      ) : null}
    </aside>
  );
}
