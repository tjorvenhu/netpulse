'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { X } from 'lucide-react';
import type { ReactNode } from 'react';
import {
  Text,
  UNSTABLE_Toast as AriaToast,
  UNSTABLE_ToastContent as AriaToastContent,
  UNSTABLE_ToastQueue as ToastQueue,
  UNSTABLE_ToastRegion as AriaToastRegion,
  type QueuedToast,
} from 'react-aria-components';

import { cx } from '../../utils/cx';
import { ToneIcon, type MessageTone } from '../Banner/ToneIcon';
import { Button } from '../Button/Button';
import { IconButton } from '../IconButton/IconButton';
import styles from './Toast.module.css';

export type ToastTone = MessageTone;

export interface ToastOptions {
  /** What happened, in a few words: "Node revoked". */
  title: string;
  description?: ReactNode;
  tone?: ToastTone;
  /**
   * Milliseconds until the toast leaves. Default 6000. Errors (`crit`) stay until dismissed.
   * `0` keeps any toast until dismissed.
   */
  timeout?: number;
  /** One follow-up action, e.g. "Undo". Activating it also dismisses the toast. */
  action?: { label: string; onAction: () => void };
}

export interface ToastApi {
  /** Shows a toast and returns its id. */
  show: (options: ToastOptions) => string;
  ok: (title: string, description?: ReactNode) => string;
  error: (title: string, description?: ReactNode) => string;
  dismiss: (id: string) => void;
}

/** Default lifetime of a toast that is not an error. */
export const TOAST_TIMEOUT_MS = 6000;

type ToastEntry = ToastOptions & { tone: ToastTone };

// One queue per page. It lives outside React so that `toast` works from any client code,
// also outside of components (request helpers, stores).
const queue = new ToastQueue<ToastEntry>({ maxVisibleToasts: 4 });

function show(options: ToastOptions): string {
  const tone = options.tone ?? 'neutral';
  const timeout = options.timeout ?? (tone === 'crit' ? 0 : TOAST_TIMEOUT_MS);
  return queue.add({ ...options, tone }, timeout > 0 ? { timeout } : {});
}

/**
 * Feedback on an action. Replaces `alert()`. Usable anywhere on the client:
 *
 *   toast.ok('Target saved');
 *   toast.error('Could not save the target', problem.detail);
 *
 * Needs one `<ToastProvider>` in the app.
 */
export const toast: ToastApi = {
  show,
  ok: (title, description) => show({ title, description, tone: 'ok' }),
  error: (title, description) => show({ title, description, tone: 'crit' }),
  dismiss: (id) => queue.close(id),
};

/** The same object as `toast`, for code that prefers a hook. */
export function useToast(): ToastApi {
  return toast;
}

function ToastCard({ entry }: { entry: QueuedToast<ToastEntry> }) {
  const t = useSharedT();
  const { title, description, tone, action } = entry.content;
  return (
    <AriaToast toast={entry} className={cx(styles.toast, styles[tone])} data-tone={tone}>
      <ToneIcon tone={tone} className={styles.icon} />
      {/* React Aria announces every toast assertively. Only errors may interrupt. */}
      <AriaToastContent
        className={styles.content}
        {...(tone === 'crit' ? {} : { role: 'status', 'aria-live': 'polite' })}
      >
        <Text slot="title" className={styles.title}>
          {title}
        </Text>
        {description ? (
          <Text slot="description" className={styles.description}>
            {description}
          </Text>
        ) : null}
      </AriaToastContent>
      {action ? (
        <Button
          size="sm"
          variant="ghost"
          className={styles.action}
          onPress={() => {
            action.onAction();
            queue.close(entry.key);
          }}
        >
          {action.label}
        </Button>
      ) : null}
      <IconButton
        slot="close"
        label={t('controls.toast.dismiss')}
        size="sm"
        className={styles.dismiss}
      >
        <X />
      </IconButton>
    </AriaToast>
  );
}

export interface ToastProviderProps {
  children?: ReactNode;
}

/**
 * Renders the toast region at the bottom right. Set once in the root layout, inside the
 * I18nProvider. Timers pause while the pointer or the focus is in the region.
 */
export function ToastProvider({ children }: ToastProviderProps) {
  const t = useSharedT();
  return (
    <>
      {children}
      <AriaToastRegion queue={queue} aria-label={t('controls.toast.region')} className={styles.region}>
        {({ toast: entry }) => <ToastCard entry={entry} />}
      </AriaToastRegion>
    </>
  );
}
