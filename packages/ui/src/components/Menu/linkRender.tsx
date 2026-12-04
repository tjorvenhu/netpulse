'use client';

import type { AnchorHTMLAttributes, DetailedHTMLProps, JSX, ReactElement } from 'react';

import { RouterLink } from '../Link/LinkProvider';

type LinkOrDivProps =
  | DetailedHTMLProps<AnchorHTMLAttributes<HTMLAnchorElement>, HTMLAnchorElement>
  | JSX.IntrinsicElements['div'];

/**
 * `render` function for React Aria items that may be links (menu items, tabs). An item with
 * an href renders through the link component of the app, so it navigates on the client.
 */
export function renderLinkOrDiv(domProps: LinkOrDivProps): ReactElement {
  if ('href' in domProps && typeof domProps.href === 'string') {
    return <RouterLink {...domProps} href={domProps.href} />;
  }
  return <div {...(domProps as JSX.IntrinsicElements['div'])} />;
}
