'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { X } from 'lucide-react';
import { useId, type ReactElement, type ReactNode } from 'react';
import {
  Dialog as AriaDialog,
  DialogTrigger,
  Heading,
  Modal,
  ModalOverlay,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import { IconButton } from '../IconButton/IconButton';
import { DialogLayer } from '../Popover/layer';
import styles from './Dialog.module.css';

/** Content of a dialog: nodes, or a function that receives `close`. */
export type DialogContent = ReactNode | ((close: () => void) => ReactNode);

export interface DialogProps {
  isOpen?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (isOpen: boolean) => void;
  /** The element that opens the dialog: a Button or IconButton. Focus returns to it on close. */
  trigger?: ReactElement;
  title: string;
  /** One or two sentences under the title. */
  description?: ReactNode;
  children?: DialogContent;
  /** The actions, right aligned: secondary first, the main action last. */
  footer?: DialogContent;
  /** Width: 400, 560 or 800 px. */
  size?: 'sm' | 'md' | 'lg';
  /** A click outside closes the dialog. Turn it off when the content would be lost. */
  isDismissable?: boolean;
  /** Escape does not close the dialog, e.g. while a request is running. */
  isKeyboardDismissDisabled?: boolean;
  /** `alertdialog` for interruptions that need an answer (see ConfirmDialog). */
  role?: 'dialog' | 'alertdialog';
  /** Leaves out the close button, for dialogs whose footer already offers "Cancel". */
  hideCloseButton?: boolean;
  className?: string;
}

export function renderDialogContent(content: DialogContent, close: () => void): ReactNode {
  return typeof content === 'function' ? content(close) : content;
}

/**
 * A modal dialog. Focus moves into it, stays inside and returns to where it was. Escape and
 * the close button close it.
 */
export function Dialog({
  isOpen,
  defaultOpen,
  onOpenChange,
  trigger,
  title,
  description,
  children,
  footer,
  size = 'md',
  isDismissable = true,
  isKeyboardDismissDisabled = false,
  role = 'dialog',
  hideCloseButton,
  className,
}: DialogProps) {
  const t = useSharedT();
  const descriptionId = useId();
  const state = {
    ...(isOpen !== undefined ? { isOpen } : {}),
    ...(defaultOpen !== undefined ? { defaultOpen } : {}),
    ...(onOpenChange ? { onOpenChange } : {}),
  };

  const overlay = (
    <ModalOverlay
      {...(trigger ? {} : state)}
      className={styles.overlay}
      isDismissable={isDismissable}
      isKeyboardDismissDisabled={isKeyboardDismissDisabled}
    >
      <Modal className={cx(styles.modal, styles[size], className)}>
        <AriaDialog
          role={role}
          className={styles.dialog}
          {...(description ? { 'aria-describedby': descriptionId } : {})}
        >
          {({ close }) => (
            <DialogLayer>
              <header className={styles.header}>
                <div className={styles.heading}>
                  <Heading slot="title" className={styles.title}>
                    {title}
                  </Heading>
                  {description ? (
                    <p id={descriptionId} className={styles.description}>
                      {description}
                    </p>
                  ) : null}
                </div>
                {hideCloseButton ? null : (
                  <IconButton
                    label={t('controls.dialog.close')}
                    size="sm"
                    className={styles.close}
                    onPress={close}
                  >
                    <X />
                  </IconButton>
                )}
              </header>
              {children ? (
                <div className={styles.body}>{renderDialogContent(children, close)}</div>
              ) : null}
              {footer ? (
                <footer className={styles.footer}>{renderDialogContent(footer, close)}</footer>
              ) : null}
            </DialogLayer>
          )}
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  );

  return trigger ? (
    <DialogTrigger {...state}>
      {trigger}
      {overlay}
    </DialogTrigger>
  ) : (
    overlay
  );
}
