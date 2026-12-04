import { findRoute } from '@/routes';
import { Forbidden, routeAllowed } from '@/components/records/guard';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

import { CategoriesView } from './CategoriesView';

export const generateMetadata = titled('routes.categories.title');

export default async function CategoriesPage() {
  const route = findRoute('categories');
  if (!(await routeAllowed(route))) return <Forbidden permission={route.permission ?? ''} />;
  const { t } = await getI18n();
  return <CategoriesView title={t('routes.categories.title')} description={t('routes.categories.description')} />;
}
