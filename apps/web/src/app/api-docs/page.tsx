import { CodeBlock, Link, PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getConfig, getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('apiDocs.title');

/**
 * The public endpoints of docs/api/contract.md. Paths and type names are those of the contract.
 * A page team that adds a public endpoint adds a row here.
 */
const ENDPOINTS: readonly (readonly [path: string, returns: string])[] = [
  ['/api/v1/meta', 'SiteMeta'],
  ['/api/v1/status', 'PlatformStatus'],
  ['/api/v1/overview', 'Overview'],
  ['/api/v1/globe?layers=', 'GlobeData'],
  ['/api/v1/timeseries/{metric}?range=', 'TimeseriesResponse'],
  ['/api/v1/incidents', 'IncidentSummary[]'],
  ['/api/v1/incidents/{id}', 'IncidentDetail'],
  ['/api/v1/countries', 'CountrySummary[]'],
  ['/api/v1/countries/{code}', 'CountryDetail'],
  ['/api/v1/networks', 'NetworkSummary[]'],
  ['/api/v1/networks/{asn}', 'NetworkDetail'],
  ['/api/v1/dns', 'TargetStats[]'],
  ['/api/v1/cloud', 'CloudProviderStats[]'],
  ['/api/v1/services', 'TargetStats[]'],
  ['/api/v1/targets/{slug}', 'TargetDetail'],
  ['/api/v1/coverage', 'CoverageReport'],
  ['/api/v1/routing/events', 'RoutingEventSummary[]'],
  ['/api/v1/community', 'CommunityOverview'],
  ['/api/v1/community/leaderboard', 'Leaderboard'],
  ['/api/v1/community/coverage-map', 'CoverageMap'],
  ['/api/v1/community/needs', 'CoverageNeed[]'],
];

export default async function ApiDocsPage() {
  const { t } = await getI18n();
  const config = getConfig();
  const meta = await getSiteMeta();
  const apiUrl = meta?.urls.api || config.apiUrl;

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('apiDocs.title')} description={t('apiDocs.description')} />

      <div className="site-columns">
        <div className="np-stack">
          <Section title={t('apiDocs.baseUrl')}>
            <CodeBlock code={apiUrl} />
          </Section>
          <Section title={t('apiDocs.rulesTitle')}>
            <div className="site-prose">
              <ul>
                <li>{t('apiDocs.rule1')}</li>
                <li>{t('apiDocs.rule2')}</li>
                <li>{t('apiDocs.rule3')}</li>
                <li>{t('apiDocs.rule4')}</li>
                <li>{t('apiDocs.rule5')}</li>
              </ul>
            </div>
          </Section>
          <Section title={t('apiDocs.exampleTitle')}>
            <CodeBlock language="sh" code={`curl -s ${apiUrl}/api/v1/overview`} />
          </Section>
          <Section title={t('apiDocs.streamTitle')}>
            <div className="site-prose">
              <p>{t('apiDocs.streamText')}</p>
            </div>
            <CodeBlock language="sh" code={`curl -N ${apiUrl}/api/v1/stream`} />
          </Section>
        </div>

        <Section
          title={t('apiDocs.endpointsTitle')}
          aside={
            meta?.urls.docs ? (
              <Link href={meta.urls.docs} variant="quiet">
                {t('apiDocs.docsLink')}
              </Link>
            ) : undefined
          }
        >
          <div
            className="site-table-scroll"
            // Scrollable regions must be reachable by keyboard.
            // eslint-disable-next-line jsx-a11y/no-noninteractive-tabindex
            tabIndex={0}
            role="region"
            aria-label={t('table.scrollBox', { name: t('apiDocs.endpointsTitle') })}
          >
            <table className="site-table">
              <thead>
                <tr>
                  <th scope="col">{t('apiDocs.method')}</th>
                  <th scope="col">{t('apiDocs.path')}</th>
                  <th scope="col">{t('apiDocs.returns')}</th>
                </tr>
              </thead>
              <tbody>
                {ENDPOINTS.map(([path, returns]) => (
                  <tr key={path}>
                    <td className="np-mono">GET</td>
                    <td className="np-mono">{path}</td>
                    <td className="np-mono">{returns}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Section>
      </div>
    </div>
  );
}
