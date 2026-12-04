'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { ChevronDown } from 'lucide-react';
import { useEffect, useEffectEvent, useState, type ReactNode } from 'react';
import {
  Button as AriaButton,
  ComboBox as AriaComboBox,
  Group,
  Input as AriaInput,
  ListBox,
  Popover as AriaPopover,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import {
  FieldDescription,
  FieldErrorMessage,
  FieldLabel,
  resolveInvalid,
  type ControlSize,
} from '../Input/Field';
import inputStyles from '../Input/Input.module.css';
import { useFloatingLayerStyle } from '../Popover/layer';
import listStyles from '../Select/ListBox.module.css';
import { Option, type SelectItem } from '../Select/Option';
import styles from './Combobox.module.css';

/** Wait this long after the last keystroke before asking `loadItems`. */
export const COMBOBOX_DEBOUNCE_MS = 200;

export interface ComboboxProps<K extends string = string> {
  /** Visible label above the field. Without it, set `aria-label`. */
  label?: string;
  'aria-label'?: string;
  /**
   * The options. Filtered by the typed text. With `loadItems` this is the list shown before
   * the first search, and the place to pass the item of an initial `selectedKey`.
   */
  items?: SelectItem<K>[];
  selectedKey?: K | null;
  defaultSelectedKey?: K | null;
  onSelectionChange?: (key: K | null) => void;
  inputValue?: string;
  onInputChange?: (value: string) => void;
  /**
   * Remote search. Called 200 ms after the last keystroke with the typed text. The signal
   * aborts when the text changes again, pass it to the request.
   */
  loadItems?: (query: string, signal: AbortSignal) => Promise<SelectItem<K>[]>;
  /** Keeps typed text that matches no option. */
  allowsCustomValue?: boolean;
  /** Defaults to "Search". */
  placeholder?: string;
  size?: ControlSize;
  description?: ReactNode;
  /** Shown while the field is invalid. A field with an error message counts as invalid. */
  errorMessage?: ReactNode;
  isInvalid?: boolean;
  isDisabled?: boolean;
  isRequired?: boolean;
  name?: string;
  className?: string;
  /** Takes the width of its container. */
  fullWidth?: boolean;
}

const NO_ITEMS: never[] = [];

/** A text field that filters a list of options: local items or a remote search. */
export function Combobox<K extends string = string>({
  label,
  items,
  selectedKey,
  defaultSelectedKey,
  onSelectionChange,
  inputValue,
  onInputChange,
  loadItems,
  placeholder,
  size = 'md',
  description,
  errorMessage,
  isInvalid,
  isRequired,
  className,
  fullWidth,
  ...rest
}: ComboboxProps<K>) {
  const t = useSharedT();
  const layerStyle = useFloatingLayerStyle();
  const baseItems: SelectItem<K>[] = items ?? NO_ITEMS;
  const isRemote = loadItems !== undefined;

  const [typed, setTyped] = useState('');
  const query = inputValue ?? typed;
  // Nothing is requested before the reader shows interest in the field.
  const [activated, setActivated] = useState(false);
  const [result, setResult] = useState<{ query: string; items: SelectItem<K>[] } | null>(null);
  const [innerKey, setInnerKey] = useState<K | null>(defaultSelectedKey ?? null);
  const [pinned, setPinned] = useState<SelectItem<K> | null>(null);

  const currentKey = selectedKey !== undefined ? selectedKey : innerKey;

  const load = useEffectEvent(async (text: string, signal: AbortSignal) =>
    loadItems ? loadItems(text, signal) : [],
  );

  useEffect(() => {
    if (!isRemote || !activated) return undefined;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      load(query, controller.signal).then(
        (found) => {
          if (!controller.signal.aborted) setResult({ query, items: found });
        },
        () => {
          if (!controller.signal.aborted) setResult({ query, items: [] });
        },
      );
    }, COMBOBOX_DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [isRemote, activated, query]);

  const loading = isRemote && activated && result?.query !== query;

  // The selected option stays in the list even when the last search did not return it.
  // Otherwise the field would lose the label of its own value.
  let remoteItems = result?.items ?? baseItems;
  if (isRemote && currentKey !== null && !remoteItems.some((item) => item.id === currentKey)) {
    const selected = pinned?.id === currentKey ? pinned : baseItems.find((item) => item.id === currentKey);
    if (selected) remoteItems = [selected, ...remoteItems];
  }

  const handleSelection = (key: K | null) => {
    if (selectedKey === undefined) setInnerKey(key);
    if (isRemote) setPinned(remoteItems.find((item) => item.id === key) ?? null);
    onSelectionChange?.(key);
  };

  const handleInput = (text: string) => {
    if (isRemote) {
      setTyped(text);
      setActivated(true);
    }
    onInputChange?.(text);
  };

  return (
    <AriaComboBox<SelectItem<K>>
      {...rest}
      {...(isRemote ? { items: remoteItems } : { defaultItems: baseItems })}
      className={cx(inputStyles.field, styles.combobox, fullWidth && styles.fullWidth, className)}
      value={currentKey}
      onChange={(key) => handleSelection(key as K | null)}
      {...(inputValue !== undefined ? { inputValue } : {})}
      onInputChange={handleInput}
      onFocus={() => setActivated(true)}
      allowsEmptyCollection
      isRequired={isRequired ?? false}
      isInvalid={resolveInvalid(isInvalid, errorMessage)}
    >
      {label ? <FieldLabel isRequired={isRequired}>{label}</FieldLabel> : null}
      <Group className={cx(inputStyles.control, inputStyles[size], styles.control)}>
        <AriaInput
          className={inputStyles.input}
          placeholder={placeholder ?? t('controls.combobox.placeholder')}
        />
        <AriaButton className={styles.toggle}>
          <ChevronDown aria-hidden="true" />
        </AriaButton>
      </Group>
      {description ? <FieldDescription>{description}</FieldDescription> : null}
      <FieldErrorMessage>{errorMessage}</FieldErrorMessage>
      <AriaPopover className={listStyles.popover} style={layerStyle} offset={4}>
        {loading ? <div className={listStyles.status}>{t('controls.combobox.loading')}</div> : null}
        <ListBox
          className={listStyles.listbox}
          renderEmptyState={() =>
            loading ? null : <div className={listStyles.status}>{t('controls.combobox.empty')}</div>
          }
        >
          {(item: SelectItem<K>) => <Option item={item} />}
        </ListBox>
      </AriaPopover>
    </AriaComboBox>
  );
}
