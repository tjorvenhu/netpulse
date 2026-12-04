import type { Shape } from '../../translator';
import type { contrib as en } from '../en/contrib';

export const contrib: Shape<typeof en> = {
  achievement: {
    founding_contributor: {
      name: 'Gründungsmitglied',
      description: 'Hat in der Gründungszeit des Netzes einen validierten Knoten betrieben. Trägt die Mitgliedsnummer.',
    },
    early_adopter: {
      name: 'Früh dabei',
      description: 'Ist in der Anfangsphase des Netzes mit einem validierten Knoten beigetreten.',
    },
    network_pioneer: {
      name: 'Netzpionier',
      description: 'Hat den ersten validierten Knoten in einem Land oder in einem Netz betrieben.',
    },
    ipv6_pioneer: {
      name: 'IPv6-Pionier',
      description: 'Hat funktionierende IPv6-Messungen in ein Land gebracht, in dem sie fehlten oder selten waren.',
    },
    gap_closer: {
      name: 'Lückenschließer',
      description: 'Ein Knoten des Kontos hat einen offenen Bedarf an Abdeckung gedeckt.',
    },
    long_term_operator: {
      name: 'Langzeitbetreiber',
      description: 'Ein Knoten hat ohne Unterbrechung beigetragen.',
    },
    high_availability: {
      name: 'Hochverfügbarkeit',
      description: 'Ein gezählter Knoten war 90 Tage lang fast ohne Unterbrechung online.',
    },
    trusted_source: {
      name: 'Vertrauenswürdige Quelle',
      description: 'Ein Knoten hatte lange die Vertrauensstufe „vertrauenswürdig“.',
    },
    multi_network_operator: {
      name: 'Betreiber in mehreren Netzen',
      description: 'Betreibt gezählte Knoten in mehreren Netzen.',
    },
    multi_region_operator: {
      name: 'Betreiber in mehreren Ländern',
      description: 'Betreibt gezählte Knoten in mehreren Ländern.',
    },
    access_network_contributor: {
      name: 'Messpunkt im Zugangsnetz',
      description: 'Betreibt einen Knoten an einem Privat- oder Mobilfunkanschluss. Solche Messpunkte sind selten.',
    },
    anchor_host: {
      name: 'Anker-Betreiber',
      description: 'Betreibt einen Anker: einen Knoten, gegen den andere Knoten messen.',
    },
  },
  feed: {
    network_milestone: 'Das Netz hat {nodes, number} validierte Community-Knoten erreicht.',
    country_first: 'Erster validierter Knoten in {country}.',
    need_closed: 'Bedarf gedeckt: {reason}.',
    need_closed_in: 'Bedarf in {country} gedeckt: {reason}.',
    achievement: '{name} wurde vergeben.',
    achievement_to: '{handle} hat {name} erhalten.',
  },
  progressUnit: {
    days: 'Tage',
    nodes: 'Knoten',
    countries: 'Länder',
    networks: 'Netze',
    percent: '%',
  },
};
