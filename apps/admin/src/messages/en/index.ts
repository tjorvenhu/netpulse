import { categories, devUi, errors, health, login, meta, nodes, overview, records, shell } from './app';
import { fields } from './fields';
import { ops } from './ops';
import { opsNodes } from './ops-nodes';
import { opsPlanning } from './ops-planning';
import { opsTargets } from './ops-targets';
import { nav, routes } from './routes';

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
  ops,
  opsNodes,
  opsPlanning,
  opsTargets,
};
