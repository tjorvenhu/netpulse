'use client';

import { Check } from 'lucide-react';
import type { ReactElement, ReactNode } from 'react';
import {
  Header,
  Menu as AriaMenu,
  MenuItem as AriaMenuItem,
  MenuSection,
  MenuTrigger,
  Popover as AriaPopover,
  Separator,
  Text,
  type Placement,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import { Kbd } from '../Kbd/Kbd';
import { useFloatingLayerStyle } from '../Popover/layer';
import { renderLinkOrDiv } from './linkRender';
import styles from './Menu.module.css';

export interface MenuItem {
  id: string;
  label: string;
  icon?: ReactNode;
  /** Shortcut hint, e.g. "Ctrl K". Display only: the app binds the key itself. */
  kbd?: string;
  /** Makes the item a link. */
  href?: string;
  /** Destructive action. Still goes through a ConfirmDialog. */
  danger?: boolean;
  disabled?: boolean;
  onAction?: () => void;
  /** A second, dimmer line under the label. */
  description?: string;
}

export type MenuEntry =
  | MenuItem
  | { type: 'separator'; id: string }
  | { type: 'section'; id: string; title: string; items: MenuItem[] };

export interface MenuProps {
  /** The element that opens the menu: a Button or IconButton. */
  trigger: ReactElement;
  items: MenuEntry[];
  /** Called with the id of the activated item, in addition to its own `onAction`. */
  onAction?: (id: string) => void;
  placement?: Placement;
  'aria-label'?: string;
  /** Turns the items into options that carry a check when selected. */
  selectionMode?: 'single' | 'multiple';
  selectedKeys?: string[];
  onSelectionChange?: (keys: string[]) => void;
  className?: string;
}

function MenuRow({ item }: { item: MenuItem }) {
  return (
    <AriaMenuItem
      id={item.id}
      textValue={item.label}
      isDisabled={item.disabled ?? false}
      className={cx(styles.item, item.danger && styles.danger)}
      {...(item.onAction ? { onAction: item.onAction } : {})}
      {...(item.href !== undefined ? { href: item.href, render: renderLinkOrDiv } : {})}
    >
      {({ isSelected }) => (
        <>
          {item.icon ? (
            <span className={styles.icon} aria-hidden="true">
              {item.icon}
            </span>
          ) : null}
          <span className={styles.text}>
            <Text slot="label" className={styles.label}>
              {item.label}
            </Text>
            {item.description ? (
              <Text slot="description" className={styles.description}>
                {item.description}
              </Text>
            ) : null}
          </span>
          {item.kbd ? <Kbd className={styles.kbd} keys={item.kbd.split(' ')} /> : null}
          {isSelected ? <Check className={styles.check} aria-hidden="true" /> : null}
        </>
      )}
    </AriaMenuItem>
  );
}

function allItemIds(entries: MenuEntry[]): string[] {
  const ids: string[] = [];
  for (const entry of entries) {
    if (!('type' in entry)) ids.push(entry.id);
    else if (entry.type === 'section') ids.push(...entry.items.map((item) => item.id));
  }
  return ids;
}

/** A list of actions or options behind a button. */
export function Menu({
  trigger,
  items,
  onAction,
  placement = 'bottom start',
  selectionMode,
  selectedKeys,
  onSelectionChange,
  className,
  'aria-label': ariaLabel,
}: MenuProps) {
  const layerStyle = useFloatingLayerStyle();
  return (
    <MenuTrigger>
      {trigger}
      <AriaPopover
        placement={placement}
        offset={4}
        className={cx(styles.popover, className)}
        style={layerStyle}
      >
        <AriaMenu
          {...(ariaLabel !== undefined ? { 'aria-label': ariaLabel } : {})}
          className={styles.menu}
          onAction={(key) => onAction?.(String(key))}
          {...(selectionMode
            ? {
                selectionMode,
                selectedKeys: selectedKeys ?? [],
                onSelectionChange: (keys) =>
                  onSelectionChange?.(keys === 'all' ? allItemIds(items) : [...keys].map(String)),
              }
            : {})}
        >
          {items.map((entry) => {
            if (!('type' in entry)) return <MenuRow key={entry.id} item={entry} />;
            if (entry.type === 'separator') {
              return <Separator key={entry.id} className={styles.separator} />;
            }
            return (
              <MenuSection key={entry.id} className={styles.section}>
                <Header className={cx('np-label', styles.sectionTitle)}>{entry.title}</Header>
                {entry.items.map((item) => (
                  <MenuRow key={item.id} item={item} />
                ))}
              </MenuSection>
            );
          })}
        </AriaMenu>
      </AriaPopover>
    </MenuTrigger>
  );
}
