'use client';

import { Menu as MenuIcon, Search, X } from 'lucide-react';
import { usePathname, useRouter } from 'next/navigation';
import { useEffect, useId, useRef, useState } from 'react';

import { writeLocaleCookie, type Locale } from '@netpulse/i18n';
import { Button, IconButton, LocaleSwitch, Logo, RouterLink } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import styles from './SiteNav.module.css';

/** The sections of the site, in the order of the navigation. Add a section here. */
export const NAV_SECTIONS = [
  { id: 'overview', href: '/' },
  { id: 'incidents', href: '/incidents' },
  { id: 'countries', href: '/countries' },
  { id: 'networks', href: '/networks' },
  { id: 'dns', href: '/dns' },
  { id: 'cloud', href: '/cloud' },
  { id: 'routing', href: '/routing' },
  { id: 'explore', href: '/explore' },
  { id: 'community', href: '/community' },
] as const;

function isCurrent(pathname: string, href: string): boolean {
  if (href === '/') return pathname === '/';
  return pathname === href || pathname.startsWith(`${href}/`);
}

export function SiteNav({ brandName }: { brandName: string }) {
  const t = useT();
  const pathname = usePathname();
  const router = useRouter();
  const panelId = useId();
  const toggleRef = useRef<HTMLButtonElement>(null);
  const [openOn, setOpenOn] = useState<string | null>(null);
  // The compact menu belongs to the page it was opened on: a navigation closes it.
  const open = openOn === pathname;

  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      // The panel hides the element that had the focus. The toggle takes it, not the page.
      const panel = document.getElementById(panelId);
      if (panel?.contains(document.activeElement)) toggleRef.current?.focus();
      setOpenOn(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, panelId]);

  const changeLocale = (locale: Locale) => {
    writeLocaleCookie(locale);
    router.refresh();
  };

  const sections = NAV_SECTIONS.map((section) => {
    const current = isCurrent(pathname, section.href);
    return (
      <RouterLink
        key={section.id}
        href={section.href}
        className={styles.link}
        aria-current={current ? 'page' : undefined}
      >
        {t(`nav.${section.id}`)}
      </RouterLink>
    );
  });

  const accountCurrent = isCurrent(pathname, '/account');
  const apiCurrent = isCurrent(pathname, '/api-docs');

  return (
    <header className={styles.nav} data-open={open || undefined}>
      <div className={styles.bar}>
        <Logo name={brandName} href="/" className={styles.logo} />
        <nav className={styles.sections} aria-label={t('ui.nav.main')}>
          {sections}
        </nav>
        <div className={styles.tools}>
          <RouterLink href="/explore" className={styles.search} aria-label={t('nav.search')}>
            <Search size={16} aria-hidden="true" />
          </RouterLink>
          <RouterLink
            href="/api-docs"
            className={styles.tool}
            aria-current={apiCurrent ? 'page' : undefined}
          >
            {t('nav.api')}
          </RouterLink>
          <RouterLink
            href="/account"
            className={styles.tool}
            aria-current={accountCurrent ? 'page' : undefined}
          >
            {t('nav.account')}
          </RouterLink>
          <LocaleSwitch onChange={changeLocale} />
        </div>
        <Button variant="outline" size="sm" href="/join" className={styles.join}>
          {t('nav.join')}
        </Button>
        <IconButton
          ref={toggleRef}
          className={styles.toggle}
          label={open ? t('ui.nav.closeMenu') : t('ui.nav.openMenu')}
          aria-expanded={open}
          aria-controls={panelId}
          onPress={() => setOpenOn(open ? null : pathname)}
        >
          {open ? <X aria-hidden="true" /> : <MenuIcon aria-hidden="true" />}
        </IconButton>
      </div>
      <div className={styles.panel} id={panelId} hidden={!open}>
        <nav className={styles.panelSections} aria-label={t('ui.nav.menu')}>
          {sections}
        </nav>
        <div className={styles.panelTools}>
          <RouterLink href="/explore" className={styles.link}>
            {t('nav.search')}
          </RouterLink>
          <RouterLink href="/api-docs" className={styles.link}>
            {t('nav.api')}
          </RouterLink>
          <RouterLink href="/account" className={styles.link}>
            {t('nav.account')}
          </RouterLink>
          <LocaleSwitch onChange={changeLocale} />
        </div>
      </div>
    </header>
  );
}
