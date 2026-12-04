import type { Metadata } from 'next';

import { settle } from '@netpulse/api-client';
import { ErrorState, Freshness, PageHeader } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { findRoute, type RouteId } from '@/routes';

import { Forbidden, routeAllowed } from './guard';
import { RecordDocument } from './RecordDocument';
import { RecordList } from './RecordList';
import { documentSource, listSource } from './sources';

/**
 * The generic page of a route of kind "list" or "document". A page file is three lines:
 *
 *   import { routePage } from '@/components/records/RoutePage';
 *   const page = routePage('anchors');
 *   export const generateMetadata = page.generateMetadata;
 *   export default page.Page;
 *
 * Replace it with a page of its own once the page needs more than a list or a document.
 */
export function routePage(id: RouteId) {
  const route = findRoute(id);

  async function generateMetadata(): Promise<Metadata> {
    const { t } = await getI18n();
    return { title: t(`routes.${id}.title`) };
  }

  async function Page() {
    const { t } = await getI18n();
    if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;

    const api = await getApi();
    const view = route.view;
    const title = t(`routes.${id}.title`);
    const description = t(`routes.${id}.description`);

    if (view.kind === 'list') {
      const source = listSource(view.source);
      const first = await settle(source.fetch(api, { limit: 50 }));
      return (
        <div className="np-page np-stack">
          <PageHeader title={title} description={description} demo={first.envelope?.meta.demo} />
          {first.ok ? (
            <RecordList
              title={title}
              source={view.source}
              initial={first.envelope}
              columns={view.columns}
              search={view.search ?? false}
              live={view.live ?? false}
            />
          ) : (
            <ErrorState problem={first.problem} />
          )}
        </div>
      );
    }

    if (view.kind === 'document') {
      const result = await settle(documentSource(view.source)(api));
      return (
        <div className="np-page np-stack">
          <PageHeader
            title={title}
            description={description}
            demo={result.envelope?.meta.demo}
            meta={result.envelope ? <Freshness freshness={result.envelope.meta.freshness} /> : undefined}
          />
          {result.ok ? (
            <RecordDocument data={result.envelope.data} />
          ) : (
            <ErrorState problem={result.problem} />
          )}
        </div>
      );
    }

    throw new Error(`Route "${id}" has its own page and does not use routePage()`);
  }

  return { generateMetadata, Page };
}
