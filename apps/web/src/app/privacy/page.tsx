import { LOCALE_COOKIE } from '@netpulse/i18n';
import { PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('privacy.title');

/**
 * What the public site publishes about nodes (the rules of the API contract) and what it
 * stores in the browser. The legal notice of an operator belongs to the documentation site.
 */
export default async function PrivacyPage() {
  const { t } = await getI18n();
  return (
    <div className="np-page np-stack">
      <PageHeader title={t('privacy.title')} description={t('privacy.description')} />
      <div className="site-columns">
        <Section title={t('privacy.nodesTitle')}>
          <div className="site-prose">
            <ul>
              <li>{t('privacy.nodes1')}</li>
              <li>{t('privacy.nodes2')}</li>
              <li>{t('privacy.nodes3')}</li>
              <li>{t('privacy.nodes4')}</li>
            </ul>
          </div>
        </Section>
        <Section title={t('privacy.cookiesTitle')}>
          <table className="site-table">
            <thead>
              <tr>
                <th scope="col">{t('privacy.cookieName')}</th>
                <th scope="col">{t('privacy.cookiePurpose')}</th>
              </tr>
            </thead>
            <tbody>
              <tr>
                <td className="np-mono">{LOCALE_COOKIE}</td>
                <td>{t('privacy.cookieLocale')}</td>
              </tr>
              <tr>
                <td>{t('privacy.sessionCookieName')}</td>
                <td>{t('privacy.cookieSession')}</td>
              </tr>
            </tbody>
          </table>
          <p className="site-prose">{t('privacy.noTracking')}</p>
        </Section>
      </div>
    </div>
  );
}
