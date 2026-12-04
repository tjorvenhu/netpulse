'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { X } from 'lucide-react';
import { useId, type ReactNode } from 'react';
import { Dialog as AriaDialog, Heading, Modal, ModalOverlay } from 'react-aria-components';

import { cx } from '../../utils/cx';
import { renderDialogContent, type DialogContent } from '../Dialog/Dialog';
import { IconButton } from '../IconButton/IconButton';
import { DialogLayer } from '../Popover/layer';
import styles from './Drawer.module.css';

export interface DrawerProps {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  title: string;
  description?: ReactNode;
  children: DialogContent;
  /** Actions at the bottom, right aligned. */
  footer?: DialogContent;
  /** Width: 360, 480 or 640 px. Full width below 640 px. */
  size?: 'sm' | 'md' | 'lg';
  side?: 'right' | 'left';
  /** A click outside closes the panel. Turn it off when the content would be lost. */
  isDismissable?: boolean;
  className?: string;
}

/**
 * A panel that slides in from the edge and keeps the page behind it in view: the details of
 * a table row, a longer form. Modal like a dialog: focus stays inside, Escape closes.
 */
export function Drawer({
  isOpen,
  onOpenChange,
  title,
  description,
  children,
  footer,
  size = 'md',
  side = 'right',
  isDismissable = true,
  className,
}: DrawerProps) {
  const t = useSharedT();
  const descriptionId = useId();
  return (
    <ModalOverlay
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      isDismissable={isDismissable}
      className={cx(styles.overlay, styles[side])}
    >
      <Modal className={cx(styles.drawer, styles[size], className)}>
        <AriaDialog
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
                <IconButton
                  label={t('controls.drawer.close')}
                  size="sm"
                  className={styles.close}
                  onPress={close}
                >
                  <X />
                </IconButton>
              </header>
              <div className={styles.body}>{renderDialogContent(children, close)}</div>
              {footer ? (
                <footer className={styles.footer}>{renderDialogContent(footer, close)}</footer>
              ) : null}
            </DialogLayer>
          )}
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  );
}
