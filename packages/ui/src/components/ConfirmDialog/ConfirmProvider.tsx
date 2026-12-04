'use client';

import {
  createContext,
  useCallback,
  useContext,
  useRef,
  useState,
  type ReactNode,
} from 'react';

import { ConfirmDialog, type ConfirmTone } from './ConfirmDialog';

export interface ConfirmOptions {
  /** The question, naming the object: "Delete target cloudflare-dns?" */
  title: string;
  description?: ReactNode;
  /** The verb of the action ("Delete"), not "OK". */
  confirmLabel: string;
  cancelLabel?: string;
  tone?: ConfirmTone;
}

/** Opens the confirmation dialog. Resolves to true on confirm and to false on cancel. */
export type ConfirmFunction = (options: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFunction | null>(null);

/**
 * Hosts the dialog behind `useConfirm()`. Set once near the root of an app, inside the
 * I18nProvider.
 */
export function ConfirmProvider({ children }: { children: ReactNode }) {
  const [options, setOptions] = useState<ConfirmOptions | null>(null);
  const [isOpen, setOpen] = useState(false);
  const resolver = useRef<((confirmed: boolean) => void) | null>(null);

  const settle = useCallback((confirmed: boolean) => {
    resolver.current?.(confirmed);
    resolver.current = null;
    setOpen(false);
  }, []);

  const confirm = useCallback<ConfirmFunction>((next) => {
    // A second question while one is open cancels the first.
    resolver.current?.(false);
    return new Promise<boolean>((resolve) => {
      resolver.current = resolve;
      setOptions(next);
      setOpen(true);
    });
  }, []);

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      {options ? (
        <ConfirmDialog
          {...options}
          isOpen={isOpen}
          onOpenChange={(open) => {
            if (!open) settle(false);
          }}
          onConfirm={() => settle(true)}
        />
      ) : null}
    </ConfirmContext.Provider>
  );
}

/**
 * The imperative form of ConfirmDialog, for handlers that only need a yes or no:
 *
 *   const confirm = useConfirm();
 *   if (await confirm({ title: 'Delete this key?', confirmLabel: 'Delete', tone: 'danger' })) { ... }
 */
export function useConfirm(): ConfirmFunction {
  const confirm = useContext(ConfirmContext);
  if (!confirm) throw new Error('useConfirm() needs a <ConfirmProvider> above it.');
  return confirm;
}
