'use client';

import { createContext, useContext, type CSSProperties, type ReactNode } from 'react';

type Layer = 'page' | 'dialog';

const LayerContext = createContext<Layer>('page');

/**
 * Set by Dialog, Drawer and CommandPalette around their content. A select, menu or popover
 * opened from inside a dialog has to float above that dialog, not at the level of the page.
 */
export function DialogLayer({ children }: { children: ReactNode }) {
  return <LayerContext.Provider value="dialog">{children}</LayerContext.Provider>;
}

/**
 * The stacking level of a floating surface (popover, menu, listbox). React Aria sets a fixed
 * inline z-index on popovers. This replaces it with the tokens.
 */
export function useFloatingLayerStyle(): CSSProperties {
  const layer = useContext(LayerContext);
  return {
    zIndex: layer === 'dialog' ? 'calc(var(--np-z-dialog) + 1)' : 'var(--np-z-dropdown)',
  };
}
