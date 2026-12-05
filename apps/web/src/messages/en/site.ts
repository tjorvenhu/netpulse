/** Frame of the public website: navigation, footer, error pages, legal pages. */
export const nav = {
  overview: 'Overview',
  incidents: 'Incidents',
  countries: 'Countries',
  networks: 'Networks',
  dns: 'DNS',
  cloud: 'Cloud',
  routing: 'Routing',
  explore: 'Explore',
  community: 'Community',
  search: 'Search',
  api: 'API',
  account: 'Account',
  join: 'Join network',
};

export const footer = {
  label: 'Footer',
  status: 'Platform status',
  docs: 'Documentation',
  privacy: 'Privacy',
  sources: 'Data sources',
  coverage: 'Coverage',
  repository: 'Source code',
  attributions: 'This site uses data from',
  noAttributions: 'The list of external data sources could not be loaded.',
  license: 'License: {license}',
  dataLabel: 'More data',
  services: 'Services',
  ixps: 'IXPs',
  matrix: 'Latency matrix',
  imagery:
    'Earth imagery: NASA Earth Observatory (Blue Marble: Next Generation, Reto Stöckli; Black Marble 2016, Joshua Stevens and Miguel Román). Borders: Natural Earth.',
  imageryMore: 'Details',
  measurements: 'How we measure',
  report: 'Opt-out and abuse',
};

export const meta = {
  titleTemplate: '{page} · {brand}',
  description:
    'Live measurements of the public Internet from independent nodes: availability, DNS, routing and incidents, with the coverage each number rests on.',
};

export const errors = {
  notFoundTitle: 'Page not found',
  notFoundText: 'There is no page at this address.',
  toOverview: 'Go to the overview',
  errorTitle: 'This page did not load',
  errorText: 'An error occurred while rendering this page. The measurements are not affected.',
  digest: 'Reference {digest}',
};

export const privacy = {
  title: 'Privacy',
  description: 'What this site publishes about nodes and what it stores in your browser.',
  nodesTitle: 'What is public about nodes',
  nodes1: 'Single community nodes are never shown. They are published as grid cells of at least one degree.',
  nodes2: 'IP addresses, host names, exact coordinates and owners of community nodes are not part of any public response.',
  nodes3: 'Platform anchors in public data centers are shown at city precision.',
  nodes4: 'A contributor profile is private until its owner publishes it. Each public detail has its own switch.',
  cookiesTitle: 'Cookies',
  cookieLocale: 'Stores the chosen language for one year.',
  cookieSession: 'Set after sign-in. Ends with the session.',
  cookieName: 'Name',
  cookiePurpose: 'Purpose',
  sessionCookieName: 'Session cookie',
  noTracking: 'This site loads no third-party scripts, fonts or trackers.',
};

export const sources = {
  title: 'Data sources',
  description: 'External data this site uses, with license and origin.',
  name: 'Source',
  license: 'License',
  link: 'Origin',
  emptyTitle: 'No external sources listed',
  emptyText: 'The API reports no external data sources.',
  own: 'All measurements shown on this site come from nodes of this network unless a source is named next to the value.',
  imagery: {
    title: 'Map imagery',
    note: 'Textures and borders of the globe. They are part of this site and do not change with the measurements.',
    use: 'Used for',
    credit: 'Credit',
    uses: {
      day: 'Day side of the globe',
      relief: 'Relief and water mask',
      night: 'Night lights',
      borders: 'Country borders and shapes',
      topojson: 'TopoJSON of the borders',
    },
    licenses: {
      nasa: 'NASA media usage guidelines, no copyright in the United States',
      public: 'Public domain',
      isc: 'ISC',
    },
    endorsement: 'The use of NASA imagery does not mean that NASA endorses this site.',
  },
  reference: {
    title: 'Reference data',
    note: 'Tables that ship with the server. They were shortened for NetPulse and change only with a new release.',
    uses: {
      countries: 'Country names, continents and areas for the coverage',
      places: 'Places and coordinates when the Operations Center corrects the location of a node',
      population: 'Population and share of Internet users for the coverage',
    },
    licenses: {
      ccby: 'CC BY 4.0, shortened',
    },
  },
};
