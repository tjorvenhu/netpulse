'use client';

import { cx, LocaleSwitch, PageHeader, Section } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import {
  BrandContext,
  ENTRY_LABEL,
  exampleId,
  useChangeLocale,
  type ExampleDef,
  type SectionDef,
} from './parts';
import styles from './reference.module.css';
import { actions } from './sections/Actions';
import { charts } from './sections/Charts';
import { community } from './sections/Community';
import { feedback } from './sections/Feedback';
import { forms } from './sections/Forms';
import { foundations } from './sections/Foundations';
import { navigation } from './sections/Navigation';
import { overlays } from './sections/Overlays';
import { signIn } from './sections/SignIn';
import { status } from './sections/Status';
import { PAGE_HEADER_ID, structure } from './sections/Structure';
import { table } from './sections/Table';
import { textValues } from './sections/TextValues';

const CONTENT_ID = 'reference-content';

const SECTIONS: SectionDef[] = [
  foundations,
  structure,
  status,
  textValues,
  actions,
  forms,
  overlays,
  navigation,
  table,
  charts,
  community,
  feedback,
  signIn,
];

function Example({ example }: { example: ExampleDef }) {
  const { Component } = example;
  if (!Component) return null;
  const id = exampleId(example.name);
  return (
    <section className={styles.example} id={id} aria-labelledby={`${id}-title`}>
      <header className={styles.exampleHead}>
        <h3 className={styles.exampleTitle} id={`${id}-title`}>
          {example.name}
        </h3>
        <code className={cx('np-mono', styles.exampleEntry)}>{ENTRY_LABEL[example.entry ?? 'ui']}</code>
      </header>
      <div className={styles.stage}>
        <Component />
      </div>
    </section>
  );
}

/**
 * The page /dev/ui. It is built from the components it documents: PageHeader for its title,
 * Section for every group, LocaleSwitch to read the strings of the components in both languages.
 */
export function Reference({ brandName }: { brandName: string }) {
  const t = useT();
  const changeLocale = useChangeLocale();

  return (
    <BrandContext.Provider value={brandName}>
      <div className="np-page">
        <a className="np-skip-link" href={`#${CONTENT_ID}`}>
          {t('ui.nav.skipToContent')}
        </a>
        <div className={styles.layout}>
          <nav className={styles.toc} aria-label={t('devUi.contents')}>
            <p className={cx('np-label', styles.tocTitle)}>{t('devUi.contents')}</p>
            <ol className={styles.tocList}>
              {SECTIONS.map((section) => (
                <li key={section.id}>
                  <a className={styles.tocLink} href={`#${section.id}`}>
                    {section.title}
                  </a>
                  <ol className={styles.tocSub}>
                    {section.examples.map((example) => (
                      <li key={example.name}>
                        <a
                          className={cx('np-mono', styles.tocSubLink)}
                          href={`#${example.target ?? exampleId(example.name)}`}
                        >
                          {example.name}
                        </a>
                      </li>
                    ))}
                  </ol>
                </li>
              ))}
            </ol>
          </nav>

          <main id={CONTENT_ID} className={cx('np-stack', styles.content)}>
            <div id={PAGE_HEADER_ID} className={styles.header}>
              <PageHeader
                title={t('routes.devUi.title')}
                description={t('routes.devUi.description')}
                meta={<span className={styles.intro}>{t('devUi.intro')}</span>}
                actions={<LocaleSwitch onChange={changeLocale} />}
                // Every value below is a fixture. The tag says so once, for the whole page.
                demo
              />
            </div>
            {SECTIONS.map((section) => (
              <Section
                key={section.id}
                id={section.id}
                title={section.title}
                count={section.examples.length}
                className={styles.section}
              >
                {section.examples.map((example) => (
                  <Example key={example.name} example={example} />
                ))}
              </Section>
            ))}
          </main>
        </div>
      </div>
    </BrandContext.Provider>
  );
}
