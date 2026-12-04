import { account, auth } from './account';
import { apiDocs, community, coverage } from './community';
import { countries } from './countries';
import { data } from './data';
import { explore } from './explore';
import { globe } from './globe';
import { ixps } from './ixps';
import { join } from './join';
import { overview } from './overview';
import { cloud, dns, incidents, networks, routing, status } from './pages';
import { services } from './services';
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
  countries,
  services,
  ixps,
  data,
  globe,
  join,
  apiDocs,
  auth,
  account,
  community,
  coverage,
};
