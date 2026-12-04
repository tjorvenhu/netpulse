'use client';

import { useLocale } from '@netpulse/i18n/react';
import type { ReactNode } from 'react';
import { I18nProvider as AriaI18nProvider, RouterProvider } from 'react-aria-components';

import { ConfirmProvider } from '../ConfirmDialog/ConfirmProvider';
import { LinkProvider, type LinkComponent } from '../Link/LinkProvider';
import { ToastProvider } from '../Toast/Toast';

export interface UiProviderProps {
  /** The link component of the framework, e.g. next/link. */
  link: LinkComponent;
  /** Client-side navigation of the framework, e.g. router.push. Used by menu entries with href. */
  navigate: (href: string) => void;
  children: ReactNode;
}

/**
 * Everything the design system needs once at the root of an app: the link component, client
 * navigation for menu and list entries, the toast region and the confirm dialog of
 * useConfirm(). Goes inside I18nProvider, whose locale it passes on to the built-in screen
 * reader strings of the controls.
 */
export function UiProvider({ link, navigate, children }: UiProviderProps) {
  const locale = useLocale();
  return (
    <AriaI18nProvider locale={locale}>
      <RouterProvider navigate={navigate}>
        <LinkProvider component={link}>
          <ToastProvider>
            <ConfirmProvider>{children}</ConfirmProvider>
          </ToastProvider>
        </LinkProvider>
      </RouterProvider>
    </AriaI18nProvider>
  );
}
