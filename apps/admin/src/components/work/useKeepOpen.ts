'use client';

import { useRef } from 'react';

/**
 * FormDialog closes when its action resolves. A cancelled confirmation resolves too, so a dialog
 * that asks before it acts swallows that one close to keep what the operator typed:
 *
 *   const { keepOpen, changeOpen } = useKeepOpen(onOpenChange);
 *   if (!(await confirm({...}))) { keepOpen(); return; }
 *   <FormDialog onOpenChange={changeOpen} ...>
 */
export function useKeepOpen(onOpenChange: (open: boolean) => void) {
  const keep = useRef(false);
  return {
    keepOpen: () => {
      keep.current = true;
    },
    changeOpen: (open: boolean) => {
      if (!open && keep.current) {
        keep.current = false;
        return;
      }
      onOpenChange(open);
    },
  };
}
