'use client';

import { Check } from 'lucide-react';
import type { ReactNode } from 'react';
import { ListBoxItem } from 'react-aria-components';

import styles from './ListBox.module.css';

export interface SelectItem<K extends string = string> {
  id: K;
  label: string;
  /** A second, dimmer line under the label. */
  description?: string;
  icon?: ReactNode;
  disabled?: boolean;
}

/** One row in the list of a Select or Combobox. */
export function Option<K extends string>({ item }: { item: SelectItem<K> }) {
  return (
    <ListBoxItem
      id={item.id}
      value={item}
      textValue={item.label}
      isDisabled={item.disabled ?? false}
      className={styles.item}
    >
      {({ isSelected }) => (
        <>
          {item.icon ? (
            <span className={styles.itemIcon} aria-hidden="true">
              {item.icon}
            </span>
          ) : null}
          <span className={styles.itemText}>
            <span className={styles.itemLabel}>{item.label}</span>
            {item.description ? (
              <span className={styles.itemDescription}>{item.description}</span>
            ) : null}
          </span>
          {isSelected ? <Check className={styles.check} aria-hidden="true" /> : null}
        </>
      )}
    </ListBoxItem>
  );
}
