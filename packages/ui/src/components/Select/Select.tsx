'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { ChevronDown } from 'lucide-react';
import type { ReactNode } from 'react';
import {
  Button as AriaButton,
  ListBox,
  Popover as AriaPopover,
  Select as AriaSelect,
  SelectValue,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import {
  FieldDescription,
  FieldErrorMessage,
  FieldLabel,
  resolveInvalid,
  type ControlSize,
} from '../Input/Field';
import { useFloatingLayerStyle } from '../Popover/layer';
import listStyles from './ListBox.module.css';
import { Option, type SelectItem } from './Option';
import styles from './Select.module.css';

export type { SelectItem } from './Option';

export interface SelectProps<K extends string = string> {
  /** Visible label above the field. Without it, set `aria-label`. */
  label?: string;
  'aria-label'?: string;
  items: SelectItem<K>[];
  selectedKey?: K | null;
  defaultSelectedKey?: K | null;
  onSelectionChange?: (key: K) => void;
  /** Defaults to "Select". */
  placeholder?: string;
  size?: ControlSize;
  isDisabled?: boolean;
  isRequired?: boolean;
  isInvalid?: boolean;
  /** Shown while the field is invalid. A field with an error message counts as invalid. */
  errorMessage?: ReactNode;
  description?: ReactNode;
  /** Form field name. The value is submitted through a hidden native field. */
  name?: string;
  className?: string;
  /** Takes the width of its container. By default the field is as wide as its content. */
  fullWidth?: boolean;
}

/** Picks one of a fixed list of options. For long or remote lists use Combobox. */
export function Select<K extends string = string>({
  label,
  items,
  selectedKey,
  defaultSelectedKey,
  onSelectionChange,
  placeholder,
  size = 'md',
  isRequired,
  isInvalid,
  errorMessage,
  description,
  className,
  fullWidth,
  ...rest
}: SelectProps<K>) {
  const t = useSharedT();
  const layerStyle = useFloatingLayerStyle();

  return (
    <AriaSelect<SelectItem<K>>
      {...rest}
      className={cx(styles.select, fullWidth && styles.fullWidth, className)}
      value={selectedKey}
      defaultValue={defaultSelectedKey}
      onChange={(key) => {
        if (key !== null) onSelectionChange?.(key as K);
      }}
      placeholder={placeholder ?? t('controls.select.placeholder')}
      isRequired={isRequired ?? false}
      isInvalid={resolveInvalid(isInvalid, errorMessage)}
    >
      {label ? <FieldLabel isRequired={isRequired}>{label}</FieldLabel> : null}
      <AriaButton className={cx(styles.trigger, styles[size])}>
        <SelectValue<SelectItem<K>> className={styles.value}>
          {({ selectedItem, isPlaceholder, defaultChildren }) =>
            isPlaceholder || !selectedItem ? (
              <span className={styles.valueLabel}>{defaultChildren}</span>
            ) : (
              <>
                {selectedItem.icon ? (
                  <span className={styles.valueIcon} aria-hidden="true">
                    {selectedItem.icon}
                  </span>
                ) : null}
                <span className={styles.valueLabel}>{selectedItem.label}</span>
              </>
            )
          }
        </SelectValue>
        <ChevronDown className={styles.chevron} aria-hidden="true" />
      </AriaButton>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <FieldErrorMessage>{errorMessage}</FieldErrorMessage>
      <AriaPopover className={listStyles.popover} style={layerStyle} offset={4}>
        <ListBox items={items} className={listStyles.listbox}>
          {(item) => <Option item={item} />}
        </ListBox>
      </AriaPopover>
    </AriaSelect>
  );
}
