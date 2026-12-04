import type { Shape } from '../../translator';
import type { contrib as en } from '../en/contrib';

export const contrib: Shape<typeof en> = {
  achievement: {
    founding_contributor: {
      name: 'Gründungsmitglied',
      description: 'Gehört zu den ersten Mitwirkenden des Netzes.',
    },
    early_adopter: {
      name: 'Früh dabei',
      description: 'Beigetreten, als das Netz noch klein war.',
    },
    country_first: {
      name: 'Erster im Land',
      description: 'Betreibt den ersten Knoten in einem Land.',
    },
    coverage_builder: {
      name: 'Lückenschließer',
      description: 'Hat Bedarf an Abdeckung gedeckt.',
    },
    network_pioneer: {
      name: 'Netzpionier',
      description: 'Betreibt den einzigen Knoten in einem Netz.',
    },
    rare_network: {
      name: 'Seltenes Netz',
      description: 'Misst aus einem Mobilfunknetz.',
    },
    ipv6_pioneer: {
      name: 'IPv6-Pionier',
      description: 'Knoten mit funktionierendem IPv6.',
    },
    anchor_host: {
      name: 'Anker-Betreiber',
      description: 'Betreibt einen Anker in einem Rechenzentrum.',
    },
    reliability: {
      name: 'Zuverlässig',
      description: 'Knoten, die online bleiben.',
    },
    data_quality: {
      name: 'Saubere Daten',
      description: 'Ergebnisse, die die Plausibilitätsprüfungen bestehen.',
    },
    longevity: {
      name: 'Dauerläufer',
      description: 'Wirkt seit langer Zeit mit.',
    },
    milestone_measurements: {
      name: 'Messmeilenstein',
      description: 'Messungen aller eigenen Knoten zusammen.',
    },
  },
  feed: {
    milestone_nodes: 'Das Netz hat {count, number} Knoten erreicht.',
    milestone_countries: 'Das Netz hat jetzt Knoten in {count, number} Ländern.',
    milestone_networks: 'Das Netz misst jetzt aus {count, number} Netzen.',
    country_first: 'Erster Knoten in {country}.',
    need_closed_country: 'Ein Bedarf in {country} ist gedeckt.',
    need_closed_network: 'Ein Bedarf in AS{asn} {name} ist gedeckt.',
    achievement_awarded: '{name} wurde vergeben.',
    achievement_awarded_to: '{handle} hat {name} erhalten.',
  },
  progressUnit: {
    days: 'Tage',
    nodes: 'Knoten',
    countries: 'Länder',
    networks: 'Netze',
    percent: '%',
    measurements: 'Messungen',
  },
};
