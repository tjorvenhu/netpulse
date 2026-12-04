'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { ArrowDown, ArrowUp, CornerDownLeft, Search } from 'lucide-react';
import { useEffect, useEffectEvent, useMemo, useState, type ReactNode } from 'react';
import {
  Autocomplete,
  Dialog as AriaDialog,
  Header,
  Input as AriaInput,
  Menu as AriaMenu,
  MenuItem as AriaMenuItem,
  MenuSection,
  Modal,
  ModalOverlay,
  TextField,
  useFilter,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import { Kbd } from '../Kbd/Kbd';
import { DialogLayer } from '../Popover/layer';
import styles from './CommandPalette.module.css';

/** Wait this long after the last keystroke before asking `search`. */
export const COMMAND_PALETTE_DEBOUNCE_MS = 200;

export interface CommandItem {
  id: string;
  label: string;
  /** Dimmer text on the right: a type, a path, an ASN. */
  detail?: string;
  icon?: ReactNode;
  /** Where the item leads. Goes through `onNavigate`. */
  href?: string;
  onSelect?: () => void;
  /** Extra words the item is found by. They are not shown. */
  keywords?: string[];
}

export interface CommandSection {
  id: string;
  title: string;
  items: CommandItem[];
}

export interface CommandPaletteProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  /** Local sections: pages, actions. Filtered by the typed text. */
  sections: CommandSection[];
  /**
   * Remote search, e.g. over nodes, networks and incidents. Called 200 ms after the last
   * keystroke. Its sections follow the local ones and are shown as returned. The signal
   * aborts when the text changes again.
   */
  search?: (query: string, signal: AbortSignal) => Promise<CommandSection[]>;
  /** Navigates to the href of a chosen item. The apps pass `router.push`. */
  onNavigate?: (href: string) => void;
  /** Defaults to "Search or jump to". */
  placeholder?: string;
}

interface KeyedSection {
  key: string;
  title: string;
  items: { key: string; item: CommandItem }[];
}

function keyed(sections: CommandSection[], origin: 'local' | 'remote'): KeyedSection[] {
  return sections
    .filter((section) => section.items.length > 0)
    .map((section) => {
      const key = `${origin}:${section.id}`;
      return {
        key,
        title: section.title,
        items: section.items.map((item) => ({ key: `${key}/${item.id}`, item })),
      };
    });
}

function PaletteBody({
  sections,
  search,
  onNavigate,
  placeholder,
  onClose,
}: Omit<CommandPaletteProps, 'isOpen' | 'onOpenChange'> & { onClose: () => void }) {
  const t = useSharedT();
  const { contains } = useFilter({ sensitivity: 'base' });
  const [query, setQuery] = useState('');
  const [remote, setRemote] = useState<{ query: string; sections: CommandSection[] } | null>(null);

  const text = query.trim();
  const hasSearch = search !== undefined;

  const runSearch = useEffectEvent(async (value: string, signal: AbortSignal) =>
    search ? search(value, signal) : [],
  );

  useEffect(() => {
    if (!hasSearch || text === '') return undefined;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      runSearch(text, controller.signal).then(
        (found) => {
          if (!controller.signal.aborted) setRemote({ query: text, sections: found });
        },
        () => {
          if (!controller.signal.aborted) setRemote({ query: text, sections: [] });
        },
      );
    }, COMMAND_PALETTE_DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [hasSearch, text]);

  const loading = hasSearch && text !== '' && remote?.query !== text;

  const visible = useMemo(() => {
    const local =
      text === ''
        ? sections
        : sections.map((section) => ({
            ...section,
            items: section.items.filter(
              (item) =>
                contains(item.label, text) ||
                (item.detail !== undefined && contains(item.detail, text)) ||
                (item.keywords?.some((keyword) => contains(keyword, text)) ?? false),
            ),
          }));
    // Results of the previous text stay in place until the new ones arrive.
    const found = text !== '' && remote ? remote.sections : [];
    return [...keyed(local, 'local'), ...keyed(found, 'remote')];
  }, [sections, remote, text, contains]);

  const choose = (key: string) => {
    for (const section of visible) {
      const match = section.items.find((entry) => entry.key === key);
      if (!match) continue;
      onClose();
      match.item.onSelect?.();
      const { href } = match.item;
      if (href !== undefined) {
        if (onNavigate) onNavigate(href);
        else window.location.assign(href);
      }
      return;
    }
  };

  const title = t('controls.commandPalette.title');

  return (
    <>
      <Autocomplete inputValue={query} onInputChange={setQuery}>
        <TextField aria-label={title} autoFocus className={styles.search}>
          <Search className={styles.searchIcon} aria-hidden="true" />
          <AriaInput
            className={styles.input}
            placeholder={placeholder ?? t('controls.commandPalette.placeholder')}
          />
          {loading ? (
            <span className={styles.loading} role="status">
              {t('controls.commandPalette.loading')}
            </span>
          ) : null}
        </TextField>
        <AriaMenu
          aria-label={title}
          className={styles.list}
          onAction={(key) => choose(String(key))}
          renderEmptyState={() =>
            loading ? null : <div className={styles.empty}>{t('controls.commandPalette.empty')}</div>
          }
        >
          {visible.map((section) => (
            <MenuSection key={section.key} id={section.key} className={styles.section}>
              <Header className={cx('np-label', styles.sectionTitle)}>{section.title}</Header>
              {section.items.map(({ key, item }) => (
                <AriaMenuItem key={key} id={key} textValue={item.label} className={styles.item}>
                  {item.icon ? (
                    <span className={styles.itemIcon} aria-hidden="true">
                      {item.icon}
                    </span>
                  ) : null}
                  <span className={styles.itemLabel}>{item.label}</span>
                  {item.detail ? <span className={styles.itemDetail}>{item.detail}</span> : null}
                </AriaMenuItem>
              ))}
            </MenuSection>
          ))}
        </AriaMenu>
      </Autocomplete>
      <footer className={styles.footer} aria-hidden="true">
        <span className={styles.hint}>
          <Kbd>
            <ArrowUp />
          </Kbd>
          <Kbd>
            <ArrowDown />
          </Kbd>
          {t('controls.commandPalette.hintNavigate')}
        </span>
        <span className={styles.hint}>
          <Kbd>
            <CornerDownLeft />
          </Kbd>
          {t('controls.commandPalette.hintOpen')}
        </span>
        <span className={styles.hint}>
          <Kbd>Esc</Kbd>
          {t('controls.commandPalette.hintClose')}
        </span>
      </footer>
    </>
  );
}

/**
 * The global search: type to filter pages and actions, and to search the platform. Arrow keys
 * move, Enter opens, Escape closes. Open it with `useCommandPaletteShortcut`.
 */
export function CommandPalette({ isOpen, onOpenChange, ...rest }: CommandPaletteProps) {
  const t = useSharedT();
  return (
    <ModalOverlay
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      isDismissable
      className={styles.overlay}
    >
      <Modal className={styles.modal}>
        <AriaDialog aria-label={t('controls.commandPalette.title')} className={styles.dialog}>
          <DialogLayer>
            <PaletteBody {...rest} onClose={() => onOpenChange(false)} />
          </DialogLayer>
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  );
}

/** Binds Ctrl+K and Cmd+K to `onOpen` for as long as the calling component is mounted. */
export function useCommandPaletteShortcut(onOpen: () => void): void {
  const open = useEffectEvent(onOpen);
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      const modifier = event.ctrlKey || event.metaKey;
      if (modifier && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        open();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);
}
