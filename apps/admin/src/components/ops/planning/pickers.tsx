'use client';

import { X } from 'lucide-react';
import { useCallback, useRef, useState, type ReactNode } from 'react';

import type { ApiClient } from '@netpulse/api-client';
import { useApiClient } from '@netpulse/api-client/react';
import { Combobox, IconButton, type SelectItem } from '@netpulse/ui';

import styles from './planning.module.css';

export interface Picked {
  id: string;
  name: string;
  /** Extra data a form needs about the choice, e.g. the protocols of a target. */
  protocols?: string[];
}

type Loader = (
  api: ApiClient,
  query: string,
  signal: AbortSignal,
) => Promise<(SelectItem & { picked: Picked })[]>;

/** Measuring nodes by name, for job and result forms. */
export const loadNodes: Loader = async (api, query, signal) => {
  const page = await api.admin.nodes.list(
    {
      q: query || undefined,
      status: ['online', 'degraded', 'maintenance', 'updating', 'offline'],
      limit: 20,
    },
    { signal },
  );
  return page.data.map((node) => ({
    id: node.id,
    label: node.name,
    description: [node.country, node.as_name || (node.asn === null ? null : `AS${node.asn}`)]
      .filter(Boolean)
      .join(' · '),
    picked: { id: node.id, name: node.name },
  }));
};

/** Approved and switched-on targets by name or host. */
export const loadTargets: Loader = async (api, query, signal) => {
  const page = await api.admin.targets.list(
    { q: query || undefined, status: 'approved', enabled: true, limit: 20 },
    { signal },
  );
  return page.data.map((target) => ({
    id: target.id,
    label: target.name,
    description: target.host,
    picked: { id: target.id, name: target.name, protocols: target.protocols },
  }));
};

/** Every target by name or host, for the result search. */
export const loadAnyTarget: Loader = async (api, query, signal) => {
  const page = await api.admin.targets.list({ q: query || undefined, limit: 20 }, { signal });
  return page.data.map((target) => ({
    id: target.id,
    label: target.name,
    description: target.host,
    picked: { id: target.id, name: target.name, protocols: target.protocols },
  }));
};

interface SinglePickerProps {
  label: string;
  placeholder: string;
  load: Loader;
  value: Picked | null;
  onChange: (value: Picked | null) => void;
  description?: ReactNode;
  errorMessage?: string | undefined;
  isRequired?: boolean;
  isDisabled?: boolean;
}

/** One node or target chosen from a remote search. */
export function SinglePicker({
  label,
  placeholder,
  load,
  value,
  onChange,
  description,
  errorMessage,
  isRequired,
  isDisabled,
}: SinglePickerProps) {
  const api = useApiClient();
  const found = useRef(new Map<string, Picked>());

  const loadItems = useCallback(
    async (query: string, signal: AbortSignal) => {
      const items = await load(api, query, signal);
      for (const item of items) found.current.set(item.id, item.picked);
      return items.map(({ picked: _picked, ...item }) => item);
    },
    [api, load],
  );

  return (
    <Combobox
      label={label}
      placeholder={placeholder}
      loadItems={loadItems}
      items={value ? [{ id: value.id, label: value.name }] : []}
      selectedKey={value?.id ?? null}
      onSelectionChange={(key) =>
        onChange(key === null ? null : key === value?.id ? value : (found.current.get(key) ?? null))
      }
      description={description}
      errorMessage={errorMessage}
      isRequired={isRequired ?? false}
      isDisabled={isDisabled ?? false}
      fullWidth
    />
  );
}

interface MultiPickerProps {
  label: string;
  placeholder: string;
  load: Loader;
  value: Picked[];
  onChange: (value: Picked[]) => void;
  max: number;
  emptyText: string;
  removeLabel: (name: string) => string;
  description?: ReactNode;
  errorMessage?: string | undefined;
  isRequired?: boolean;
}

/** Several nodes or targets: a search field that adds, and the chosen ones with a remove button. */
export function MultiPicker({
  label,
  placeholder,
  load,
  value,
  onChange,
  max,
  emptyText,
  removeLabel,
  description,
  errorMessage,
  isRequired,
}: MultiPickerProps) {
  const api = useApiClient();
  const found = useRef(new Map<string, Picked>());
  const [input, setInput] = useState('');
  const justPicked = useRef(false);

  const loadItems = useCallback(
    async (query: string, signal: AbortSignal) => {
      const items = await load(api, query, signal);
      for (const item of items) found.current.set(item.id, item.picked);
      const chosen = new Set(value.map((entry) => entry.id));
      return items
        .filter((item) => !chosen.has(item.id))
        .map(({ picked: _picked, ...item }) => item);
    },
    [api, load, value],
  );

  const add = (key: string | null) => {
    if (key === null) return;
    const picked = found.current.get(key);
    justPicked.current = true;
    setInput('');
    if (!picked || value.some((entry) => entry.id === key) || value.length >= max) return;
    onChange([...value, picked]);
  };

  return (
    <div className={styles.picker}>
      <Combobox
        label={label}
        placeholder={placeholder}
        loadItems={loadItems}
        selectedKey={null}
        onSelectionChange={add}
        inputValue={input}
        onInputChange={(text) => {
          // The field writes the label of a chosen option into itself. The list keeps it instead.
          if (justPicked.current) {
            justPicked.current = false;
            setInput('');
            return;
          }
          setInput(text);
        }}
        description={description}
        errorMessage={errorMessage}
        isRequired={isRequired ?? false}
        isDisabled={value.length >= max}
        fullWidth
      />
      {value.length === 0 ? (
        <span className={styles.quiet}>{emptyText}</span>
      ) : (
        <ul className={styles.chosen}>
          {value.map((entry) => (
            <li key={entry.id} className={styles.chip}>
              <span className={styles.chipText}>{entry.name}</span>
              <IconButton
                size="sm"
                label={removeLabel(entry.name)}
                onPress={() => onChange(value.filter((other) => other.id !== entry.id))}
              >
                <X />
              </IconButton>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
