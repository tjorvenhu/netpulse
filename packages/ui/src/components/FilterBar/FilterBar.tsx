'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { Plus, Search, X } from 'lucide-react';
import { useEffect, useEffectEvent, useState, type ReactNode } from 'react';
import { Button as AriaButton } from 'react-aria-components';

import { cx } from '../../utils/cx';
import { Button } from '../Button/Button';
import { IconButton } from '../IconButton/IconButton';
import { Input } from '../Input/Input';
import { Menu, type MenuEntry } from '../Menu/Menu';
import styles from './FilterBar.module.css';

export interface FilterOption {
  id: string;
  label: string;
  icon?: ReactNode;
}

export interface FilterDefinition {
  id: string;
  /** Translated name of the filter, e.g. "Status". */
  label: string;
  options: FilterOption[];
  /** Default true: several values of one filter are combined with "or". */
  multiple?: boolean;
}

export interface FilterBarProps {
  filters: FilterDefinition[];
  /** Selected option ids by filter id. A filter without values is not active. */
  value: Record<string, string[]>;
  onChange: (value: Record<string, string[]>) => void;
  /** Passing `onSearchChange` shows the full-text field. */
  search?: string;
  /** Called 250 ms after the last key, and at once on Enter. */
  onSearchChange?: (query: string) => void;
  searchPlaceholder?: string;
  /** Extra controls at the end, e.g. a time range. */
  children?: ReactNode;
  className?: string;
}

const SEARCH_DEBOUNCE_MS = 250;
/** Values named in a chip before it says "+2". */
const CHIP_VALUES = 2;

interface SearchFieldProps {
  value: string;
  onChange: (query: string) => void;
  placeholder: string;
}

function SearchField({ value, onChange, placeholder }: SearchFieldProps) {
  const [draft, setDraft] = useState(value);
  const [seen, setSeen] = useState(value);
  // Queries sent to the parent that have not come back as `value` yet. A parent that keeps the
  // query in the URL answers late. Its echo must not overwrite what was typed in the meantime.
  const [sent, setSent] = useState<string[]>([]);

  if (value !== seen) {
    setSeen(value);
    const echo = sent.indexOf(value);
    if (echo === -1) {
      // Changed from outside (reset, navigation): take it over.
      setDraft(value);
      setSent([]);
    } else {
      setSent(sent.slice(echo + 1));
    }
  }

  const expected = sent[sent.length - 1] ?? value;

  const emit = (query: string) => {
    setSent((previous) => [...previous, query].slice(-20));
    onChange(query);
  };
  const emitLater = useEffectEvent(emit);

  useEffect(() => {
    if (draft === expected) return undefined;
    const timer = setTimeout(() => emitLater(draft), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [draft, expected]);

  return (
    <Input
      type="search"
      size="sm"
      className={styles.search}
      aria-label={placeholder}
      placeholder={placeholder}
      iconStart={<Search />}
      clearable
      value={draft}
      onChange={setDraft}
      onKeyDown={(event) => {
        if (event.key === 'Enter' && draft !== expected) emit(draft);
      }}
    />
  );
}

/**
 * The filters of a list: an optional search field, one chip per active filter, "Add filter"
 * and "Clear all". Everything is controlled: the parent keeps `value` (usually in the URL).
 */
export function FilterBar({
  filters,
  value,
  onChange,
  search,
  onSearchChange,
  searchPlaceholder,
  children,
  className,
}: FilterBarProps) {
  const t = useSharedT();

  const isActive = (filter: FilterDefinition) => (value[filter.id]?.length ?? 0) > 0;
  const active = filters.filter(isActive);
  const inactive = filters.filter((filter) => !isActive(filter));
  const hasQuery = onSearchChange !== undefined && (search ?? '') !== '';

  const setFilter = (id: string, keys: string[]) => {
    const next = { ...value };
    if (keys.length === 0) delete next[id];
    else next[id] = keys;
    onChange(next);
  };

  const clearAll = () => {
    if (active.length > 0) onChange({});
    if (hasQuery) onSearchChange?.('');
  };

  // "Add filter" lists the values of every inactive filter under its name. Picking one adds the
  // filter with that value: one menu, one choice, the same with mouse and keyboard.
  const addItems: MenuEntry[] = inactive.map((filter, filterIndex) => ({
    type: 'section',
    id: `filter-${filterIndex}`,
    title: filter.label,
    items: filter.options.map((option, optionIndex) => ({
      id: `${filterIndex}:${optionIndex}`,
      label: option.label,
      icon: option.icon,
    })),
  }));

  const addFilter = (key: string) => {
    const [filterIndex, optionIndex] = key.split(':').map(Number);
    const filter = inactive[filterIndex ?? -1];
    const option = filter?.options[optionIndex ?? -1];
    if (filter && option) setFilter(filter.id, [option.id]);
  };

  return (
    <div className={cx(styles.bar, className)}>
      {onSearchChange ? (
        <SearchField
          value={search ?? ''}
          onChange={onSearchChange}
          placeholder={searchPlaceholder ?? t('table.filter.search')}
        />
      ) : null}

      {active.length > 0 ? (
        <div role="group" aria-label={t('table.filter.active')} className={styles.chips}>
          {active.map((filter) => {
            const selected = value[filter.id] ?? [];
            const labels = selected.map(
              (id) => filter.options.find((option) => option.id === id)?.label ?? id,
            );
            const named = labels.slice(0, CHIP_VALUES).join(', ');
            const values =
              labels.length > CHIP_VALUES
                ? t('table.filter.more', { values: named, count: labels.length - CHIP_VALUES })
                : named;
            return (
              <div key={filter.id} className={styles.chip} data-filter={filter.id}>
                <Menu
                  aria-label={filter.label}
                  trigger={
                    <AriaButton className={styles.chipLabel}>
                      {t('table.filter.value', { label: filter.label, values })}
                    </AriaButton>
                  }
                  items={filter.options.map((option) => ({
                    id: option.id,
                    label: option.label,
                    icon: option.icon,
                  }))}
                  selectionMode={filter.multiple === false ? 'single' : 'multiple'}
                  selectedKeys={selected}
                  onSelectionChange={(keys) => setFilter(filter.id, keys)}
                />
                <IconButton
                  label={t('table.filter.remove', { label: filter.label })}
                  size="sm"
                  className={styles.chipRemove}
                  onPress={() => setFilter(filter.id, [])}
                >
                  <X />
                </IconButton>
              </div>
            );
          })}
        </div>
      ) : null}

      {inactive.length > 0 ? (
        <Menu
          aria-label={t('table.filter.add')}
          trigger={
            <Button variant="ghost" size="sm" iconStart={<Plus />}>
              {t('table.filter.add')}
            </Button>
          }
          items={addItems}
          onAction={addFilter}
        />
      ) : null}

      {active.length > 0 || hasQuery ? (
        <Button variant="ghost" size="sm" onPress={clearAll}>
          {t('table.filter.clear')}
        </Button>
      ) : null}

      {children}
    </div>
  );
}
