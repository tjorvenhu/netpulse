'use client';

import { useSharedT } from '@netpulse/i18n/react';
import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { IconButton } from '../IconButton/IconButton';

export interface CopyButtonProps {
  /** The text that goes to the clipboard. */
  value: string;
  /** Accessible name. Default "Copy to clipboard". Name the thing: "Copy install command". */
  label?: string;
  size?: 'sm' | 'md';
  className?: string;
}

type CopyState = 'idle' | 'done' | 'failed';

/** Copies a value to the clipboard and confirms it with a check mark and a live announcement. */
export function CopyButton({ value, label, size = 'sm', className }: CopyButtonProps) {
  const t = useSharedT();
  const [state, setState] = useState<CopyState>('idle');
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => () => clearTimeout(timer.current), []);

  const copy = async () => {
    let next: CopyState = 'done';
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      next = 'failed';
    }
    setState(next);
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setState('idle'), 1800);
  };

  return (
    <>
      <IconButton
        label={label ?? t('ui.copy.label')}
        size={size}
        onPress={() => void copy()}
        {...(className ? { className } : {})}
      >
        {state === 'done' ? <Check /> : <Copy />}
      </IconButton>
      <span className="np-visually-hidden" role="status">
        {state === 'done' ? t('ui.copy.done') : state === 'failed' ? t('ui.copy.failed') : ''}
      </span>
    </>
  );
}
