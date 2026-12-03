'use client';

import {
  createContext,
  createElement,
  useContext,
  type AnchorHTMLAttributes,
  type ComponentType,
  type ReactNode,
  type Ref,
} from 'react';

export type LinkComponentProps = AnchorHTMLAttributes<HTMLAnchorElement> & {
  href: string;
  ref?: Ref<HTMLAnchorElement>;
};

/** Anything that renders an anchor from an href: "a" by default, next/link in the apps. */
export type LinkComponent = ComponentType<LinkComponentProps> | 'a';

const LinkContext = createContext<LinkComponent>('a');

export interface LinkProviderProps {
  component: LinkComponent;
  children: ReactNode;
}

/**
 * Tells the design system which component renders internal links. The apps pass next/link so
 * that every Link, link Button, Sidebar entry and Tab navigates on the client.
 */
export function LinkProvider({ component, children }: LinkProviderProps) {
  return <LinkContext.Provider value={component}>{children}</LinkContext.Provider>;
}

export function useLinkComponent(): LinkComponent {
  return useContext(LinkContext);
}

/**
 * Renders an anchor through the configured link component. External hrefs always render a
 * plain anchor with rel="noreferrer". Building block for everything in the design system
 * that navigates.
 */
export function RouterLink({ href, children, ...rest }: LinkComponentProps) {
  const component = useContext(LinkContext);
  if (isExternalHref(href)) {
    return (
      <a href={href} rel="noreferrer" {...rest}>
        {children}
      </a>
    );
  }
  return createElement(component, { href, ...rest }, children);
}

/** True for links that leave the app: absolute URLs, mailto and the like. */
export function isExternalHref(href: string): boolean {
  return /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i.test(href);
}
