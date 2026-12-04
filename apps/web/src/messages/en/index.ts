import { account, auth } from './account';
import { apiDocs, community, coverage } from './community';
import { join } from './join';
import { overview } from './overview';
import { cloud, dns, explore, incidents, networks, routing, status } from './pages';
import { errors, footer, meta, nav, privacy, sources } from './site';

/**
 * Messages of the public website. One export per namespace. A new page adds its namespace
 * here and in ../de/index.ts.
 */
export const en = {
  nav,
  footer,
  meta,
  errors,
  privacy,
  sources,
  overview,
  incidents,
  status,
  networks,
  dns,
  cloud,
  routing,
  explore,
  join,
  apiDocs,
  auth,
  account,
  community,
  coverage,
};
