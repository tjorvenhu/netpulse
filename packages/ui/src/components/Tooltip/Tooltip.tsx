'use client';

import { isValidElement, type DOMAttributes, type ReactElement, type ReactNode } from 'react';
import {
  Focusable,
  Tooltip as AriaTooltip,
  TooltipTrigger,
  type Placement,
} from 'react-aria-components';

import styles from './Tooltip.module.css';

export interface TooltipProps {
  /** Short text. A tooltip never holds information that is needed to use the page. */
  content: ReactNode;
  /**
   * The element the tooltip describes. It must take keyboard focus: a Button or IconButton,
   * or a plain DOM element that is focusable (`<button>`, `<a href>`, or one with a role and
   * `tabIndex={0}`).
   */
  children: ReactElement;
  placement?: Placement;
  /** Milliseconds of hover before it opens. Focus opens it at once. */
  delay?: number;
  isDisabled?: boolean;
}

/** Explains a control on hover and on keyboard focus. */
export function Tooltip({
  content,
  children,
  placement = 'top',
  delay = 400,
  isDisabled,
}: TooltipProps) {
  if (content === null || content === undefined || content === '') return children;

  // Design system components connect to the trigger on their own. A plain DOM element needs
  // the wrapper to receive the hover and focus handlers.
  const trigger =
    isValidElement(children) && typeof children.type === 'string' ? (
      <Focusable>{children as ReactElement<DOMAttributes<Element>, string>}</Focusable>
    ) : (
      children
    );

  return (
    <TooltipTrigger delay={delay} closeDelay={0} isDisabled={isDisabled ?? false}>
      {trigger}
      <AriaTooltip
        placement={placement}
        offset={6}
        className={styles.tooltip}
        style={{ zIndex: 'var(--np-z-tooltip)' }}
      >
        {content}
      </AriaTooltip>
    </TooltipTrigger>
  );
}
