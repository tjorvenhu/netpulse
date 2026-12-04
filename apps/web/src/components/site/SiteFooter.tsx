import type { SourceRef } from '@netpulse/api-client';
import { Link, Logo } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';

import styles from './SiteFooter.module.css';

export interface SiteFooterProps {
  brandName: string;
  docsUrl: string | null;
  repositoryUrl: string | null;
  /** SiteMeta.attributions. null when the API did not answer. */
  attributions: SourceRef[] | null;
}

export async function SiteFooter({ brandName, docsUrl, repositoryUrl, attributions }: SiteFooterProps) {
  const { t } = await getI18n();
  return (
    <footer className={styles.footer} aria-label={t('footer.label')}>
      <div className={styles.inner}>
        <div className={styles.top}>
          <Logo name={brandName} size="sm" />
          <nav className={styles.links} aria-label={t('footer.label')}>
            <Link href="/status" variant="quiet">
              {t('footer.status')}
            </Link>
            <Link href="/coverage" variant="quiet">
              {t('footer.coverage')}
            </Link>
            {docsUrl ? (
              <Link href={docsUrl} variant="quiet">
                {t('footer.docs')}
              </Link>
            ) : null}
            <Link href="/privacy" variant="quiet">
              {t('footer.privacy')}
            </Link>
            <Link href="/data-sources" variant="quiet">
              {t('footer.sources')}
            </Link>
            <Link href="/about/measurements" variant="quiet">
              {t('footer.measurements')}
            </Link>
            <Link href="/about/measurements/report" variant="quiet">
              {t('footer.report')}
            </Link>
            {repositoryUrl ? (
              <Link href={repositoryUrl} variant="quiet">
                {t('footer.repository')}
              </Link>
            ) : null}
          </nav>
        </div>
        <nav className={`${styles.links} ${styles.dataLinks}`} aria-label={t('footer.dataLabel')}>
          <Link href="/countries" variant="quiet">
            {t('nav.countries')}
          </Link>
          <Link href="/services" variant="quiet">
            {t('footer.services')}
          </Link>
          <Link href="/ixps" variant="quiet">
            {t('footer.ixps')}
          </Link>
          <Link href="/explore?view=matrix" variant="quiet">
            {t('footer.matrix')}
          </Link>
        </nav>
        <div className={styles.attributions}>
          {attributions === null ? (
            <p>{t('footer.noAttributions')}</p>
          ) : attributions.length > 0 ? (
            <>
              <p className={styles.attributionsLabel}>{t('footer.attributions')}</p>
              <ul className={styles.attributionList}>
                {attributions.map((source) => (
                  <li key={source.id}>
                    <Link href={source.url} variant="quiet">
                      {source.name}
                    </Link>
                    <span className={styles.license}>{source.license}</span>
                  </li>
                ))}
              </ul>
            </>
          ) : null}
          <p className={styles.imagery}>
            {t('footer.imagery')}{' '}
            <Link href="/data-sources#imagery" variant="quiet">
              {t('footer.imageryMore')}
            </Link>
          </p>
        </div>
      </div>
    </footer>
  );
}
