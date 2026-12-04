import { settle } from '@netpulse/api-client';
import { EmptyState, ErrorState, Link, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('sources.title');

/** External data with license and origin: SiteMeta.attributions as a table. */
export default async function DataSourcesPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.meta());

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('sources.title')}
        description={t('sources.description')}
        demo={result.envelope?.meta.demo}
      />
      <p className="site-prose">{t('sources.own')}</p>
      {!result.ok ? (
        <ErrorState problem={result.problem} />
      ) : result.envelope.data.attributions.length === 0 ? (
        <EmptyState title={t('sources.emptyTitle')} description={t('sources.emptyText')} />
      ) : (
        <table className="site-table">
          <thead>
            <tr>
              <th scope="col">{t('sources.name')}</th>
              <th scope="col">{t('sources.license')}</th>
              <th scope="col">{t('sources.link')}</th>
            </tr>
          </thead>
          <tbody>
            {result.envelope.data.attributions.map((source) => (
              <tr key={source.id}>
                <td>{source.name}</td>
                <td className="np-mono">{source.license}</td>
                <td>
                  <Link href={source.url}>{source.url}</Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </div>
  );
}
