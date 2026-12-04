'use client';

import { useFormatters } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';
import { Tab, TabList, TabPanel, Tabs as AriaTabs } from 'react-aria-components';

import { cx } from '../../utils/cx';
import { RouterLink } from '../Link/LinkProvider';
import { renderLinkOrDiv } from '../Menu/linkRender';
import styles from './Tabs.module.css';

export interface TabItem<K extends string = string> {
  id: K;
  label: string;
  /** A number after the label, e.g. open incidents. `0` is shown, a missing count is not. */
  count?: number;
  /** Makes the tab a link to a route. The app sets `selectedKey` from the current path. */
  href?: string;
  disabled?: boolean;
}

export interface TabsProps<K extends string = string> {
  items: TabItem<K>[];
  selectedKey?: K;
  defaultSelectedKey?: K;
  onSelectionChange?: (key: K) => void;
  /** Says what the tabs divide, e.g. "Node details". */
  'aria-label': string;
  /** Renders the panel of the selected tab. Leave it out when the tabs link to routes. */
  children?: (key: K) => ReactNode;
  className?: string;
}

/** Divides a detail view into sections of which one is visible. */
export function Tabs<K extends string = string>({
  items,
  selectedKey,
  defaultSelectedKey,
  onSelectionChange,
  children,
  className,
  'aria-label': ariaLabel,
}: TabsProps<K>) {
  const format = useFormatters();
  const label = (item: TabItem<K>) => (
    <span className={styles.label}>
      {item.label}
      {item.count !== undefined ? (
        <span className={styles.count}>{format.integer(item.count)}</span>
      ) : null}
    </span>
  );

  // Tabs that only link to routes have no panel to control. ARIA tabs would point at panels that
  // do not exist, so they are a navigation of links with the current page marked.
  if (!children && items.every((item) => item.href !== undefined)) {
    const current = selectedKey ?? defaultSelectedKey;
    return (
      <nav aria-label={ariaLabel} className={cx(styles.tabs, className)}>
        <div className={styles.bar}>
          <div className={styles.list}>
            {items.map((item) =>
              item.disabled ? (
                <span key={item.id} className={styles.tab} aria-disabled="true" data-disabled="">
                  {label(item)}
                </span>
              ) : (
                <RouterLink
                  key={item.id}
                  href={item.href ?? ''}
                  className={styles.tab}
                  aria-current={item.id === current ? 'page' : undefined}
                  data-selected={item.id === current ? '' : undefined}
                  onClick={() => onSelectionChange?.(item.id)}
                >
                  {label(item)}
                </RouterLink>
              ),
            )}
          </div>
        </div>
      </nav>
    );
  }

  return (
    <AriaTabs
      className={cx(styles.tabs, className)}
      {...(selectedKey !== undefined ? { selectedKey } : {})}
      {...(defaultSelectedKey !== undefined ? { defaultSelectedKey } : {})}
      onSelectionChange={(key) => onSelectionChange?.(key as K)}
    >
      <div className={styles.bar}>
        <TabList aria-label={ariaLabel} className={styles.list}>
          {items.map((item) => (
            <Tab
              key={item.id}
              id={item.id}
              isDisabled={item.disabled ?? false}
              className={styles.tab}
              {...(item.href !== undefined ? { href: item.href, render: renderLinkOrDiv } : {})}
            >
              {label(item)}
            </Tab>
          ))}
        </TabList>
      </div>
      {children
        ? items.map((item) => (
            <TabPanel key={item.id} id={item.id} className={styles.panel}>
              {children(item.id)}
            </TabPanel>
          ))
        : null}
    </AriaTabs>
  );
}
