import { categories, devUi, errors, health, login, meta, nodes, overview, records, shell } from './app';
import { fields } from './fields';
import { nav, routes } from './routes';
import { accounts } from './accounts';
import { community } from './community';
import { intel } from './intel';
import { platform } from './platform';
import { work } from './work';

/**
 * Messages of the operations center. One export per namespace. A new page adds its namespace
 * here and in ../de/index.ts. Title and description of a route live in `routes`.
 */
export const en = {
  nav,
  routes,
  fields,
  shell,
  meta,
  login,
  errors,
  records,
  categories,
  overview,
  nodes,
  health,
  devUi,
  work,
  intel,
  platform,
  community,
  accounts,
};
