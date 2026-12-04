/**
 * Contributor system: names of the distinctions and sentences of the community feed. Keys are
 * the achievement keys and feed message keys of the API. A key the API sends that is missing
 * here falls back to the English text of the API.
 */
export const contrib = {
  achievement: {
    founding_contributor: {
      name: 'Founding Contributor',
      description: 'Among the first contributors of the network.',
    },
    early_adopter: {
      name: 'Early Adopter',
      description: 'Joined while the network was still small.',
    },
    country_first: {
      name: 'First in a Country',
      description: 'Operates the first node in a country.',
    },
    coverage_builder: {
      name: 'Coverage Builder',
      description: 'Closed coverage needs.',
    },
    network_pioneer: {
      name: 'Network Pioneer',
      description: 'Operates the only node in a network.',
    },
    rare_network: {
      name: 'Rare Network',
      description: 'Measures from a mobile network.',
    },
    ipv6_pioneer: {
      name: 'IPv6 Pioneer',
      description: 'Nodes with working IPv6.',
    },
    anchor_host: {
      name: 'Anchor Host',
      description: 'Hosts an anchor in a data center.',
    },
    reliability: {
      name: 'Reliable',
      description: 'Nodes that stay online.',
    },
    data_quality: {
      name: 'Clean Data',
      description: 'Results that pass the plausibility checks.',
    },
    longevity: {
      name: 'Long Runner',
      description: 'Contributing for a long time.',
    },
    milestone_measurements: {
      name: 'Measurement Milestone',
      description: 'Total measurements of all own nodes.',
    },
  },
  feed: {
    milestone_nodes: 'The network reached {count, number} nodes.',
    milestone_countries: 'The network now has nodes in {count, number} countries.',
    milestone_networks: 'The network now measures from {count, number} networks.',
    country_first: 'First node in {country}.',
    need_closed_country: 'A coverage need in {country} is closed.',
    need_closed_network: 'A coverage need in AS{asn} {name} is closed.',
    achievement_awarded: '{name} was awarded.',
    achievement_awarded_to: '{handle} received {name}.',
  },
  progressUnit: {
    days: 'days',
    nodes: 'nodes',
    countries: 'countries',
    networks: 'networks',
    percent: '%',
    measurements: 'measurements',
  },
};
