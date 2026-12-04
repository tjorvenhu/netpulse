'use client';

import type { ReactElement, ReactNode } from 'react';
import {
  Dialog as AriaDialog,
  DialogTrigger,
  Popover as AriaPopover,
  type Placement,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import { useFloatingLayerStyle } from './layer';
import styles from './Popover.module.css';

export interface PopoverProps {
  /** The element that opens the popover: a Button or IconButton. */
  trigger: ReactElement;
  /** The content. As a function it receives `close`. */
  children: ReactNode | ((close: () => void) => ReactNode);
  placement?: Placement;
  isOpen?: boolean;
  onOpenChange?: (isOpen: boolean) => void;
  /** Names the popover for screen readers. Needed when the content has no heading. */
  'aria-label'?: string;
  /** Inner padding. Turn it off for content that brings its own (lists, tables). */
  padded?: boolean;
  className?: string;
  /** Fixed width in px. By default the content sets the width. */
  width?: number;
}

/** A small floating panel anchored to its trigger: filters, column pickers, details. */
export function Popover({
  trigger,
  children,
  placement = 'bottom start',
  isOpen,
  onOpenChange,
  padded = true,
  className,
  width,
  'aria-label': ariaLabel,
}: PopoverProps) {
  const layerStyle = useFloatingLayerStyle();
  return (
    <DialogTrigger
      {...(isOpen !== undefined ? { isOpen } : {})}
      {...(onOpenChange ? { onOpenChange } : {})}
    >
      {trigger}
      <AriaPopover
        placement={placement}
        offset={6}
        className={cx(styles.popover, className)}
        style={width !== undefined ? { ...layerStyle, width } : layerStyle}
      >
        <AriaDialog
          {...(ariaLabel !== undefined ? { 'aria-label': ariaLabel } : {})}
          className={cx(styles.dialog, padded && styles.padded)}
        >
          {({ close }) => (typeof children === 'function' ? children(close) : children)}
        </AriaDialog>
      </AriaPopover>
    </DialogTrigger>
  );
}
