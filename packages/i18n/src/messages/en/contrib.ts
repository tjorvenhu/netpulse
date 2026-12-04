/**
 * Contributor system: names of the distinctions and sentences of the community feed.
 *
 * `achievement` holds exactly the keys of the catalog in backend/internal/community/achievements.go
 * (checked by contrib.test.ts). The English names are the names of the API. A key the API sends
 * that is missing here falls back to the English text of the API.
 *
 * `feed` is chosen from the kind of an event and its params, not from its message_key.
 */
export const contrib = {
  achievement: {
    founding_contributor: {
      name: 'Founding Contributor',
      description: 'Operated a validated node while the network was being founded. Carries the member number.',
    },
    early_adopter: {
      name: 'Early Adopter',
      description: 'Joined with a validated node in the early phase of the network.',
    },
    network_pioneer: {
      name: 'Network Pioneer',
      description: 'Operated the first validated node in a country or in a network.',
    },
    ipv6_pioneer: {
      name: 'IPv6 Pioneer',
      description: 'Brought working IPv6 measurements to a country where they were missing or rare.',
    },
    gap_closer: {
      name: 'Gap Closer',
      description: 'A node of the account closed an open coverage need.',
    },
    long_term_operator: {
      name: 'Long-term Operator',
      description: 'Kept one node contributing without a break.',
    },
    high_availability: {
      name: 'High Availability',
      description: 'Kept a counted node online almost without interruption for 90 days.',
    },
    trusted_source: {
      name: 'Trusted Source',
      description: 'Held the trust level trusted with one node for a long time.',
    },
    multi_network_operator: {
      name: 'Multi-network Operator',
      description: 'Operates counted nodes in several networks.',
    },
    multi_region_operator: {
      name: 'Multi-region Operator',
      description: 'Operates counted nodes in several countries.',
    },
    access_network_contributor: {
      name: 'Access Network Contributor',
      description: 'Operates a node on a residential or mobile access network. These vantage points are scarce.',
    },
    anchor_host: {
      name: 'Anchor Host',
      description: 'Operates an anchor: a node that other nodes measure against.',
    },
  },
  feed: {
    network_milestone: 'The network reached {nodes, number} validated community nodes.',
    country_first: 'First validated node in {country}.',
    need_closed: 'Coverage need closed: {reason}.',
    need_closed_in: 'Coverage need closed in {country}: {reason}.',
    achievement: '{name} was awarded.',
    achievement_to: '{handle} received {name}.',
  },
  progressUnit: {
    days: 'days',
    nodes: 'nodes',
    countries: 'countries',
    networks: 'networks',
    percent: '%',
  },
};
