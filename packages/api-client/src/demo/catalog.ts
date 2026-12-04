/**
 * Named things of the demo world. Names, AS numbers and host names of well known networks,
 * public resolvers, root servers and cloud regions are public facts. Everything measured about
 * them in the demo is synthetic. Invented entries use .example names, AS numbers from the
 * private range (64512 and up) and addresses from the documentation ranges.
 */

import type { MeasurementType, NetworkType, TargetCategory } from '../types';

export type NetworkRow = [asn: number, name: string, org: string, country: string, type: NetworkType];

export const REAL_NETWORKS: readonly NetworkRow[] = [
  [3320, 'Deutsche Telekom', 'Deutsche Telekom AG', 'DE', 'RES'],
  [3209, 'Vodafone Germany', 'Vodafone GmbH', 'DE', 'RES'],
  [6805, 'Telefonica Germany', 'Telefonica Germany GmbH & Co. OHG', 'DE', 'MOB'],
  [8881, '1&1 Versatel', '1&1 Versatel Deutschland GmbH', 'DE', 'RES'],
  [24940, 'Hetzner', 'Hetzner Online GmbH', 'DE', 'DC'],
  [8560, 'IONOS', 'IONOS SE', 'DE', 'DC'],
  [680, 'DFN', 'Verein zur Foerderung eines Deutschen Forschungsnetzes e.V.', 'DE', 'EDU'],
  [7922, 'Comcast', 'Comcast Cable Communications, LLC', 'US', 'RES'],
  [701, 'Verizon', 'Verizon Business', 'US', 'RES'],
  [7018, 'AT&T', 'AT&T Enterprises, LLC', 'US', 'RES'],
  [20115, 'Charter', 'Charter Communications LLC', 'US', 'RES'],
  [21928, 'T-Mobile USA', 'T-Mobile USA, Inc.', 'US', 'MOB'],
  [16509, 'Amazon', 'Amazon.com, Inc.', 'US', 'DC'],
  [15169, 'Google', 'Google LLC', 'US', 'DC'],
  [8075, 'Microsoft', 'Microsoft Corporation', 'US', 'DC'],
  [14061, 'DigitalOcean', 'DigitalOcean, LLC', 'US', 'DC'],
  [63949, 'Akamai Connected Cloud', 'Akamai Technologies, Inc.', 'US', 'DC'],
  [20473, 'Vultr', 'The Constant Company, LLC', 'US', 'DC'],
  [13335, 'Cloudflare', 'Cloudflare, Inc.', 'US', 'DC'],
  [1136, 'KPN', 'KPN B.V.', 'NL', 'RES'],
  [33915, 'Ziggo', 'Vodafone Libertel B.V.', 'NL', 'RES'],
  [60781, 'LeaseWeb', 'LeaseWeb Netherlands B.V.', 'NL', 'DC'],
  [1103, 'SURF', 'SURF B.V.', 'NL', 'EDU'],
  [3215, 'Orange', 'Orange S.A.', 'FR', 'RES'],
  [12322, 'Free', 'Free SAS', 'FR', 'RES'],
  [15557, 'SFR', 'Societe Francaise du Radiotelephone SA', 'FR', 'RES'],
  [5410, 'Bouygues Telecom', 'Bouygues Telecom SA', 'FR', 'MOB'],
  [16276, 'OVHcloud', 'OVH SAS', 'FR', 'DC'],
  [12876, 'Scaleway', 'Scaleway S.A.S.', 'FR', 'DC'],
  [2856, 'BT', 'British Telecommunications PLC', 'GB', 'RES'],
  [5089, 'Virgin Media', 'Virgin Media Limited', 'GB', 'RES'],
  [5607, 'Sky Broadband', 'Sky UK Limited', 'GB', 'RES'],
  [13285, 'TalkTalk', 'TalkTalk Communications Limited', 'GB', 'RES'],
  [786, 'Jisc', 'Jisc Services Limited', 'GB', 'EDU'],
  [4713, 'NTT OCN', 'NTT Communications Corporation', 'JP', 'RES'],
  [17676, 'SoftBank', 'SoftBank Corp.', 'JP', 'MOB'],
  [2516, 'KDDI', 'KDDI Corporation', 'JP', 'RES'],
  [2497, 'IIJ', 'Internet Initiative Japan Inc.', 'JP', 'ENT'],
  [28573, 'Claro Brasil', 'Claro NXT Telecomunicacoes Ltda', 'BR', 'RES'],
  [27699, 'Vivo', 'Telefonica Brasil S.A', 'BR', 'RES'],
  [7738, 'Oi', 'Telemar Norte Leste S.A.', 'BR', 'RES'],
  [55836, 'Reliance Jio', 'Reliance Jio Infocomm Limited', 'IN', 'MOB'],
  [24560, 'Bharti Airtel', 'Bharti Airtel Ltd.', 'IN', 'RES'],
  [9829, 'BSNL', 'Bharat Sanchar Nigam Limited', 'IN', 'RES'],
  [3303, 'Swisscom', 'Swisscom (Schweiz) AG', 'CH', 'RES'],
  [3269, 'Telecom Italia', 'Telecom Italia S.p.A.', 'IT', 'RES'],
  [30722, 'Vodafone Italia', 'Vodafone Italia S.p.A.', 'IT', 'MOB'],
  [3352, 'Telefonica Spain', 'Telefonica de Espana S.A.U.', 'ES', 'RES'],
  [12479, 'Orange Spain', 'Orange Espagne SA', 'ES', 'MOB'],
  [3301, 'Telia Sweden', 'Telia Company AB', 'SE', 'RES'],
  [2119, 'Telenor Norway', 'Telenor Norge AS', 'NO', 'RES'],
  [3292, 'TDC', 'TDC Holding A/S', 'DK', 'RES'],
  [719, 'Elisa', 'Elisa Oyj', 'FI', 'RES'],
  [5617, 'Orange Polska', 'Orange Polska Spolka Akcyjna', 'PL', 'RES'],
  [8447, 'A1 Telekom Austria', 'A1 Telekom Austria AG', 'AT', 'RES'],
  [5432, 'Proximus', 'Proximus NV', 'BE', 'RES'],
  [1221, 'Telstra', 'Telstra Limited', 'AU', 'RES'],
  [7474, 'Optus', 'SingTel Optus Pty Ltd', 'AU', 'MOB'],
  [4134, 'China Telecom', 'China Telecom', 'CN', 'RES'],
  [4837, 'China Unicom', 'China Unicom', 'CN', 'RES'],
  [4766, 'Korea Telecom', 'Korea Telecom', 'KR', 'RES'],
  [9318, 'SK Broadband', 'SK Broadband Co Ltd', 'KR', 'RES'],
  [3462, 'HiNet', 'Chunghwa Telecom Co., Ltd.', 'TW', 'RES'],
  [7473, 'Singtel', 'Singapore Telecommunications Ltd', 'SG', 'RES'],
  [4788, 'TM Net', 'TM Technology Services Sdn. Bhd.', 'MY', 'RES'],
  [7713, 'Telkom Indonesia', 'PT Telekomunikasi Indonesia', 'ID', 'RES'],
  [45899, 'VNPT', 'VNPT Corp', 'VN', 'RES'],
  [9299, 'PLDT', 'Philippine Long Distance Telephone Company', 'PH', 'RES'],
  [812, 'Rogers', 'Rogers Communications Canada Inc.', 'CA', 'RES'],
  [577, 'Bell Canada', 'Bell Canada', 'CA', 'RES'],
  [852, 'TELUS', 'TELUS Communications Inc.', 'CA', 'RES'],
  [8151, 'Telmex', 'Uninet S.A. de C.V.', 'MX', 'RES'],
  [7303, 'Telecom Argentina', 'Telecom Argentina S.A.', 'AR', 'RES'],
  [27651, 'Entel Chile', 'ENTEL CHILE S.A.', 'CL', 'RES'],
  [3816, 'Movistar Colombia', 'COLOMBIA TELECOMUNICACIONES S.A. ESP BIC', 'CO', 'RES'],
  [37457, 'Telkom South Africa', 'Telkom SA Ltd.', 'ZA', 'RES'],
  [16637, 'MTN South Africa', 'MTN SA', 'ZA', 'MOB'],
  [33771, 'Safaricom', 'Safaricom Limited', 'KE', 'MOB'],
  [29465, 'MTN Nigeria', 'MTN NIGERIA Communication limited', 'NG', 'MOB'],
  [12389, 'Rostelecom', 'PJSC Rostelecom', 'RU', 'RES'],
  [8359, 'MTS', 'MTS PJSC', 'RU', 'MOB'],
  [9121, 'Turk Telekom', 'Turk Telekomunikasyon Anonim Sirketi', 'TR', 'RES'],
  [15895, 'Kyivstar', 'Kyivstar PJSC', 'UA', 'MOB'],
  [8708, 'Digi Romania', 'DIGI ROMANIA S.A.', 'RO', 'RES'],
  [5483, 'Magyar Telekom', 'Magyar Telekom Plc.', 'HU', 'RES'],
  [5610, 'O2 Czech Republic', 'O2 Czech Republic, a.s.', 'CZ', 'RES'],
  [6799, 'OTE', 'Ote SA (Hellenic Telecommunications Organisation)', 'GR', 'RES'],
  [3243, 'MEO', 'MEO Servicos de Comunicacoes e Multimedia S.A.', 'PT', 'RES'],
  [5466, 'Eir', 'Eircom Limited', 'IE', 'RES'],
  [5384, 'Etisalat', 'Emirates Telecommunications Group Company PJSC', 'AE', 'RES'],
  [4771, 'Spark', 'Spark New Zealand Trading Ltd.', 'NZ', 'RES'],
  [7470, 'True Internet', 'TRUE INTERNET Co.,Ltd.', 'TH', 'RES'],
];

/** Large networks without a node. They appear as coverage needs, not as observed networks. */
export const MISSING_NETWORKS: readonly NetworkRow[] = [
  [9808, 'China Mobile', 'China Mobile Communications Group Co., Ltd.', 'CN', 'MOB'],
  [8452, 'Telecom Egypt', 'Telecom Egypt', 'EG', 'RES'],
  [17557, 'PTCL', 'Pakistan Telecommunication Company Limited', 'PK', 'RES'],
  [25019, 'STC', 'Saudi Telecom Company JSC', 'SA', 'RES'],
  [36873, 'Airtel Nigeria', 'Airtel Networks Limited', 'NG', 'MOB'],
  [17494, 'BTCL', 'Bangladesh Telecommunications Company Limited', 'BD', 'RES'],
];

export const NETWORK_ROOTS: readonly string[] = [
  'Alvora', 'Brenta', 'Calder', 'Dorvik', 'Elmara', 'Fennix', 'Galdor', 'Harlow', 'Istria',
  'Junova', 'Kestrel', 'Lumio', 'Marlon', 'Nerva', 'Orbix', 'Pallas', 'Quorra', 'Rivena',
  'Solvik', 'Tessel', 'Ulmar', 'Wexel', 'Xanto', 'Ylva', 'Zephra', 'Arcto', 'Belmar', 'Corvan',
  'Eskil', 'Farol', 'Glenmar', 'Hesper', 'Ilmen', 'Jarvik', 'Korbin', 'Lexara', 'Norden',
  'Ostra', 'Perun', 'Quillon', 'Rostan', 'Sarno', 'Tavira', 'Umbra', 'Veldan', 'Wyrem', 'Zolder',
];

export const NETWORK_SUFFIXES: Record<NetworkType, readonly string[]> = {
  RES: ['Telecom', 'Broadband', 'Fiber', 'Net', 'Kabel', 'Online'],
  MOB: ['Mobile', 'Wireless', 'Cellular'],
  DC: ['Hosting', 'Cloud', 'Datacenter', 'Servers'],
  ENT: ['Networks', 'Systems', 'Business Net'],
  EDU: ['Research Network', 'University Network'],
  UNK: ['Net'],
};

export const HANDLE_FIRST: readonly string[] = [
  'north', 'amber', 'delta', 'quiet', 'lumen', 'pixel', 'cobalt', 'ridge', 'ember', 'frost',
  'harbor', 'ivory', 'jade', 'kilo', 'linden', 'maple', 'nimbus', 'onyx', 'pine', 'quartz',
  'raven', 'slate', 'tidal', 'umber', 'vesper', 'willow', 'zenith', 'alder', 'basalt', 'cedar',
];

export const HANDLE_SECOND: readonly string[] = [
  'relay', 'peer', 'hop', 'link', 'packet', 'beacon', 'mesh', 'route', 'probe', 'switch',
  'uplink', 'fiber', 'signal', 'trace', 'lattice', 'socket', 'carrier', 'gateway', 'anchor',
  'vector',
];

export const TAGS: readonly string[] = [
  'fiber', 'dsl', 'cable', 'lte', '5g', 'colo', 'homelab', 'raspberry-pi', 'vm', 'bare-metal',
  'dual-stack', 'cgnat', 'starlink', 'university', 'office', 'low-power',
];

export const TAGS_BY_TYPE: Record<NetworkType, readonly string[]> = {
  DC: ['colo', 'vm', 'bare-metal', 'dual-stack', 'low-power'],
  RES: ['fiber', 'dsl', 'cable', 'homelab', 'raspberry-pi', 'dual-stack', 'cgnat', 'starlink', 'low-power'],
  MOB: ['lte', '5g', 'cgnat', 'raspberry-pi', 'low-power'],
  ENT: ['office', 'fiber', 'vm', 'bare-metal', 'dual-stack'],
  EDU: ['university', 'fiber', 'vm', 'homelab', 'dual-stack'],
  UNK: TAGS,
};

export const AGENT_VERSIONS: readonly { version: string; weight: number }[] = [
  { version: '1.4.2', weight: 62 },
  { version: '1.4.1', weight: 21 },
  { version: '1.3.7', weight: 12 },
  { version: '1.2.9', weight: 5 },
];

export interface TargetSeed {
  slug: string;
  name: string;
  category: TargetCategory;
  host: string;
  provider: string | null;
  asn: number | null;
  country: string | null;
  city: string;
  lat: number | null;
  lon: number | null;
  anycast: boolean;
  protocols: MeasurementType[];
  ipVersion: 0 | 4 | 6;
  description: string;
}

function seed(
  category: TargetCategory,
  slug: string,
  name: string,
  host: string,
  provider: string | null,
  extra: Partial<TargetSeed> = {},
): TargetSeed {
  return {
    slug,
    name,
    category,
    host,
    provider,
    asn: null,
    country: null,
    city: '',
    lat: null,
    lon: null,
    anycast: false,
    protocols: ['ping'],
    ipVersion: 0,
    description: '',
    ...extra,
  };
}

const DNS_PROTOCOLS: MeasurementType[] = ['dns', 'ping', 'traceroute'];

type ResolverRow = [slug: string, name: string, host: string, provider: string, asn: number | null, ipVersion: 0 | 4 | 6];

const RESOLVERS: ResolverRow[] = [
  ['cloudflare-dns', 'Cloudflare DNS', '1.1.1.1', 'Cloudflare', 13335, 4],
  ['cloudflare-dns-secondary', 'Cloudflare DNS (secondary)', '1.0.0.1', 'Cloudflare', 13335, 4],
  ['cloudflare-dns-v6', 'Cloudflare DNS (IPv6)', '2606:4700:4700::1111', 'Cloudflare', 13335, 6],
  ['google-public-dns', 'Google Public DNS', '8.8.8.8', 'Google', 15169, 4],
  ['google-public-dns-secondary', 'Google Public DNS (secondary)', '8.8.4.4', 'Google', 15169, 4],
  ['google-public-dns-v6', 'Google Public DNS (IPv6)', '2001:4860:4860::8888', 'Google', 15169, 6],
  ['quad9', 'Quad9', '9.9.9.9', 'Quad9', 19281, 4],
  ['quad9-secondary', 'Quad9 (secondary)', '149.112.112.112', 'Quad9', 19281, 4],
  ['quad9-v6', 'Quad9 (IPv6)', '2620:fe::fe', 'Quad9', 19281, 6],
  ['opendns', 'OpenDNS', 'resolver1.opendns.com', 'Cisco', 36692, 0],
  ['adguard-dns', 'AdGuard DNS', 'dns.adguard-dns.com', 'AdGuard', null, 0],
  ['cleanbrowsing', 'CleanBrowsing', 'security-filter-dns.cleanbrowsing.org', 'CleanBrowsing', null, 0],
  ['meridian-dns', 'Meridian DNS', 'dns.meridian.example', 'Meridian DNS', 64496, 0],
  ['northlight-resolver', 'Northlight Resolver', 'resolver.northlight.example', 'Northlight', 64497, 0],
];

/** The invented resolver that the open DNS incident is about. */
export const DEGRADED_RESOLVER_SLUG = 'meridian-dns';

const ROOT_OPERATORS: [letter: string, operator: string][] = [
  ['a', 'Verisign'],
  ['b', 'USC Information Sciences Institute'],
  ['c', 'Cogent Communications'],
  ['d', 'University of Maryland'],
  ['e', 'NASA Ames Research Center'],
  ['f', 'Internet Systems Consortium'],
  ['g', 'Defense Information Systems Agency'],
  ['h', 'U.S. Army Research Lab'],
  ['i', 'Netnod'],
  ['j', 'Verisign'],
  ['k', 'RIPE NCC'],
  ['l', 'ICANN'],
  ['m', 'WIDE Project'],
];

const TLDS: [tld: string, host: string, operator: string][] = [
  ['com', 'a.gtld-servers.net', 'Verisign'],
  ['net', 'b.gtld-servers.net', 'Verisign'],
  ['org', 'a0.org.afilias-nst.info', 'Public Interest Registry'],
  ['de', 'a.nic.de', 'DENIC'],
  ['nl', 'ns1.dns.nl', 'SIDN'],
  ['uk', 'nsa.nic.uk', 'Nominet'],
  ['fr', 'd.nic.fr', 'AFNIC'],
  ['jp', 'a.dns.jp', 'JPRS'],
  ['br', 'a.dns.br', 'NIC.br'],
  ['eu', 'x.dns.eu', 'EURid'],
];

type CloudRow = [region: string, label: string, country: string, lat: number, lon: number];

export interface CloudProviderSeed {
  key: string;
  name: string;
  asn: number;
  host: (region: string) => string;
  regions: CloudRow[];
}

export const CLOUD_PROVIDERS: readonly CloudProviderSeed[] = [
  {
    key: 'aws',
    name: 'Amazon Web Services',
    asn: 16509,
    host: (region) => `ec2.${region}.amazonaws.com`,
    regions: [
      ['us-east-1', 'N. Virginia', 'US', 38.95, -77.45],
      ['us-east-2', 'Ohio', 'US', 40.0, -83.0],
      ['us-west-2', 'Oregon', 'US', 45.84, -119.7],
      ['ca-central-1', 'Canada Central', 'CA', 45.5, -73.57],
      ['eu-west-1', 'Ireland', 'IE', 53.35, -6.26],
      ['eu-west-2', 'London', 'GB', 51.51, -0.13],
      ['eu-central-1', 'Frankfurt', 'DE', 50.11, 8.68],
      ['ap-southeast-1', 'Singapore', 'SG', 1.35, 103.82],
      ['ap-southeast-2', 'Sydney', 'AU', -33.87, 151.21],
      ['ap-northeast-1', 'Tokyo', 'JP', 35.68, 139.69],
      ['ap-south-1', 'Mumbai', 'IN', 19.08, 72.88],
      ['sa-east-1', 'Sao Paulo', 'BR', -23.55, -46.63],
    ],
  },
  {
    key: 'gcp',
    name: 'Google Cloud',
    asn: 15169,
    host: (region) => `${region}-docker.pkg.dev`,
    regions: [
      ['us-central1', 'Iowa', 'US', 41.26, -95.86],
      ['us-east1', 'South Carolina', 'US', 33.2, -80.0],
      ['europe-west1', 'Belgium', 'BE', 50.45, 3.82],
      ['europe-west3', 'Frankfurt', 'DE', 50.11, 8.68],
      ['europe-west4', 'Netherlands', 'NL', 53.44, 6.83],
      ['asia-east1', 'Taiwan', 'TW', 24.05, 120.52],
      ['asia-northeast1', 'Tokyo', 'JP', 35.68, 139.69],
      ['asia-southeast1', 'Singapore', 'SG', 1.35, 103.82],
      ['southamerica-east1', 'Sao Paulo', 'BR', -23.55, -46.63],
      ['australia-southeast1', 'Sydney', 'AU', -33.87, 151.21],
    ],
  },
  {
    key: 'azure',
    name: 'Microsoft Azure',
    asn: 8075,
    host: (region) => `${region}.management.azure.com`,
    regions: [
      ['eastus', 'East US', 'US', 37.37, -79.82],
      ['westus2', 'West US 2', 'US', 47.23, -119.85],
      ['westeurope', 'West Europe', 'NL', 52.37, 4.9],
      ['northeurope', 'North Europe', 'IE', 53.35, -6.26],
      ['germanywestcentral', 'Germany West Central', 'DE', 50.11, 8.68],
      ['uksouth', 'UK South', 'GB', 51.51, -0.13],
      ['southeastasia', 'Southeast Asia', 'SG', 1.35, 103.82],
      ['japaneast', 'Japan East', 'JP', 35.68, 139.69],
      ['brazilsouth', 'Brazil South', 'BR', -23.55, -46.63],
      ['centralindia', 'Central India', 'IN', 18.52, 73.86],
      ['australiaeast', 'Australia East', 'AU', -33.87, 151.21],
    ],
  },
  {
    key: 'hetzner',
    name: 'Hetzner',
    asn: 24940,
    host: (region) => `${region}-speed.hetzner.com`,
    regions: [
      ['fsn1', 'Falkenstein', 'DE', 50.48, 12.37],
      ['nbg1', 'Nuremberg', 'DE', 49.45, 11.08],
      ['hel1', 'Helsinki', 'FI', 60.17, 24.94],
      ['ash', 'Ashburn', 'US', 39.04, -77.49],
      ['hil', 'Hillsboro', 'US', 45.52, -122.99],
      ['sin', 'Singapore', 'SG', 1.35, 103.82],
    ],
  },
  {
    key: 'ovhcloud',
    name: 'OVHcloud',
    asn: 16276,
    host: (region) => `${region}.proof.ovh.net`,
    regions: [
      ['gra', 'Gravelines', 'FR', 50.99, 2.13],
      ['sbg', 'Strasbourg', 'FR', 48.57, 7.75],
      ['rbx', 'Roubaix', 'FR', 50.69, 3.17],
      ['bhs', 'Beauharnois', 'CA', 45.31, -73.87],
      ['waw', 'Warsaw', 'PL', 52.23, 21.01],
      ['sgp', 'Singapore', 'SG', 1.35, 103.82],
      ['syd', 'Sydney', 'AU', -33.87, 151.21],
    ],
  },
];

const CDNS: [slug: string, name: string, host: string, provider: string, asn: number | null][] = [
  ['cloudflare-cdn', 'Cloudflare CDN', 'www.cloudflare.com', 'Cloudflare', 13335],
  ['akamai', 'Akamai', 'www.akamai.com', 'Akamai', 20940],
  ['fastly', 'Fastly', 'www.fastly.com', 'Fastly', 54113],
  ['cloudfront', 'Amazon CloudFront', 'd1.awsstatic.com', 'Amazon', 16509],
  ['google-edge', 'Google edge network', 'www.gstatic.com', 'Google', 15169],
  ['bunny-net', 'bunny.net', 'bunny.net', 'bunny.net', null],
  ['jsdelivr', 'jsDelivr', 'cdn.jsdelivr.net', 'jsDelivr', null],
  ['gcore', 'Gcore CDN', 'gcore.com', 'Gcore', null],
];

const IXPS: [slug: string, name: string, host: string, country: string, city: string, lat: number, lon: number][] = [
  ['de-cix-frankfurt', 'DE-CIX Frankfurt', 'www.de-cix.net', 'DE', 'Frankfurt', 50.11, 8.68],
  ['ams-ix', 'AMS-IX', 'www.ams-ix.net', 'NL', 'Amsterdam', 52.37, 4.9],
  ['linx-lon1', 'LINX LON1', 'www.linx.net', 'GB', 'London', 51.51, -0.13],
  ['france-ix-paris', 'France-IX Paris', 'www.franceix.net', 'FR', 'Paris', 48.86, 2.35],
  ['ix-br-sao-paulo', 'IX.br Sao Paulo', 'ix.br', 'BR', 'Sao Paulo', -23.55, -46.63],
  ['equinix-ashburn', 'Equinix Ashburn', 'www.equinix.com', 'US', 'Ashburn', 39.04, -77.49],
  ['six-seattle', 'Seattle Internet Exchange', 'www.seattleix.net', 'US', 'Seattle', 47.61, -122.33],
  ['jpnap-tokyo', 'JPNAP Tokyo', 'www.jpnap.net', 'JP', 'Tokyo', 35.68, 139.69],
  ['netnod-stockholm', 'Netnod Stockholm', 'www.netnod.se', 'SE', 'Stockholm', 59.33, 18.07],
  ['swissix', 'SwissIX', 'www.swissix.ch', 'CH', 'Zurich', 47.38, 8.54],
  ['vix', 'Vienna Internet Exchange', 'www.vix.at', 'AT', 'Vienna', 48.21, 16.37],
  ['nix-cz', 'NIX.CZ', 'www.nix.cz', 'CZ', 'Prague', 50.08, 14.44],
  ['hkix', 'HKIX', 'www.hkix.net', 'HK', 'Hong Kong', 22.32, 114.17],
  ['napafrica-johannesburg', 'NAPAfrica Johannesburg', 'www.napafrica.net', 'ZA', 'Johannesburg', -26.2, 28.05],
];

const SERVICES: [slug: string, name: string, host: string, provider: string][] = [
  ['wikipedia', 'Wikipedia', 'www.wikipedia.org', 'Wikimedia Foundation'],
  ['github', 'GitHub', 'github.com', 'GitHub'],
  ['lets-encrypt-acme', 'Let’s Encrypt ACME', 'acme-v02.api.letsencrypt.org', 'ISRG'],
  ['npm-registry', 'npm registry', 'registry.npmjs.org', 'npm'],
  ['pypi', 'PyPI', 'pypi.org', 'Python Software Foundation'],
  ['docker-hub', 'Docker Hub', 'registry-1.docker.io', 'Docker'],
  ['crates-io', 'crates.io', 'crates.io', 'Rust Foundation'],
  ['debian-mirror', 'Debian package mirror', 'deb.debian.org', 'Debian'],
  ['ubuntu-archive', 'Ubuntu archive', 'archive.ubuntu.com', 'Canonical'],
  ['kernel-org', 'kernel.org', 'www.kernel.org', 'Linux Kernel Organization'],
  ['openstreetmap', 'OpenStreetMap', 'www.openstreetmap.org', 'OpenStreetMap Foundation'],
  ['internet-archive', 'Internet Archive', 'archive.org', 'Internet Archive'],
  ['mozilla', 'Mozilla', 'www.mozilla.org', 'Mozilla'],
  ['signal', 'Signal', 'signal.org', 'Signal Foundation'],
  ['matrix-org', 'Matrix.org', 'matrix.org', 'Matrix.org Foundation'],
  ['tor-project', 'Tor Project', 'www.torproject.org', 'The Tor Project'],
];

const NTP: [slug: string, name: string, host: string, provider: string][] = [
  ['ntp-pool', 'NTP Pool', 'pool.ntp.org', 'NTP Pool Project'],
  ['ntp-pool-europe', 'NTP Pool Europe', 'europe.pool.ntp.org', 'NTP Pool Project'],
  ['ntp-pool-north-america', 'NTP Pool North America', 'north-america.pool.ntp.org', 'NTP Pool Project'],
  ['ntp-pool-asia', 'NTP Pool Asia', 'asia.pool.ntp.org', 'NTP Pool Project'],
  ['cloudflare-time', 'Cloudflare Time', 'time.cloudflare.com', 'Cloudflare'],
  ['google-time', 'Google Public NTP', 'time.google.com', 'Google'],
  ['nist-time', 'NIST Internet Time Service', 'time.nist.gov', 'NIST'],
  ['ptb-time', 'PTB time server', 'ptbtime1.ptb.de', 'PTB'],
];

/** Every target that does not depend on the generated world (anchors and ISP targets do). */
export function staticTargetSeeds(): TargetSeed[] {
  const out: TargetSeed[] = [];
  for (const [slug, name, host, provider, asn, ipVersion] of RESOLVERS) {
    out.push(
      seed('dns_resolver', slug, name, host, provider, {
        asn,
        anycast: true,
        protocols: DNS_PROTOCOLS,
        ipVersion,
        description: `Public recursive resolver operated by ${provider}.`,
      }),
    );
  }
  for (const [letter, operator] of ROOT_OPERATORS) {
    out.push(
      seed('dns_root', `${letter}-root`, `${letter.toUpperCase()} root server`, `${letter}.root-servers.net`, operator, {
        anycast: true,
        protocols: DNS_PROTOCOLS,
        description: `DNS root server ${letter.toUpperCase()}, operated by ${operator}.`,
      }),
    );
  }
  for (const [tld, host, operator] of TLDS) {
    out.push(
      seed('dns_tld', `tld-${tld}`, `.${tld} name server`, host, operator, {
        anycast: true,
        protocols: DNS_PROTOCOLS,
        description: `Authoritative name server of the .${tld} zone, operated by ${operator}.`,
      }),
    );
  }
  for (const provider of CLOUD_PROVIDERS) {
    for (const [region, label, country, lat, lon] of provider.regions) {
      out.push(
        seed('cloud', `${provider.key}-${region}`, `${provider.name} ${region}`, provider.host(region), provider.name, {
          asn: provider.asn,
          country,
          city: label,
          lat,
          lon,
          protocols: ['http', 'tcp', 'tls', 'ping'],
          description: `Region ${region} (${label}) of ${provider.name}.`,
        }),
      );
    }
  }
  for (const [slug, name, host, provider, asn] of CDNS) {
    out.push(
      seed('cdn', slug, name, host, provider, {
        asn,
        anycast: true,
        protocols: ['http', 'tls', 'ping'],
        description: `Edge of the content delivery network ${name}.`,
      }),
    );
  }
  for (const [slug, name, host, country, city, lat, lon] of IXPS) {
    out.push(
      seed('ixp', slug, name, host, name, {
        country,
        city,
        lat,
        lon,
        protocols: ['ping', 'traceroute'],
        description: `Internet exchange point in ${city}.`,
      }),
    );
  }
  for (const [slug, name, host, provider] of SERVICES) {
    out.push(
      seed('service', slug, name, host, provider, {
        protocols: ['http', 'tls', 'dns'],
        description: `Public service operated by ${provider}.`,
      }),
    );
  }
  for (const [slug, name, host, provider] of NTP) {
    out.push(
      seed('ntp', slug, name, host, provider, {
        anycast: true,
        protocols: ['ntp'],
        description: `Public time service operated by ${provider}.`,
      }),
    );
  }
  return out;
}

export const ADMIN_PAGES: readonly { label: string; detail: string; href: string }[] = [
  { label: 'Overview', detail: 'Operations', href: '/' },
  { label: 'Nodes', detail: 'Fleet', href: '/nodes' },
  { label: 'Enrollment tokens', detail: 'Fleet', href: '/enrollment-tokens' },
  { label: 'Node groups', detail: 'Fleet', href: '/node-groups' },
  { label: 'Policies', detail: 'Fleet', href: '/policies' },
  { label: 'Coverage', detail: 'Fleet', href: '/coverage' },
  { label: 'Measurements', detail: 'Measurements', href: '/measurements' },
  { label: 'Plans', detail: 'Measurements', href: '/plans' },
  { label: 'Scheduler', detail: 'Measurements', href: '/scheduler' },
  { label: 'Jobs', detail: 'Measurements', href: '/jobs' },
  { label: 'Campaigns', detail: 'Measurements', href: '/campaigns' },
  { label: 'Targets', detail: 'Registry', href: '/targets' },
  { label: 'Targets waiting for review', detail: 'Registry', href: '/targets/pending' },
  { label: 'Providers', detail: 'Registry', href: '/providers' },
  { label: 'Discovery', detail: 'Registry', href: '/discovery' },
  { label: 'Blocklist', detail: 'Registry', href: '/blocklist' },
  { label: 'Incidents', detail: 'Intelligence', href: '/incidents' },
  { label: 'Anomalies', detail: 'Intelligence', href: '/anomalies' },
  { label: 'Routing', detail: 'Intelligence', href: '/routing' },
  { label: 'External status', detail: 'Intelligence', href: '/external-status' },
  { label: 'System health', detail: 'Operations', href: '/health' },
  { label: 'Pipeline', detail: 'Operations', href: '/pipeline' },
  { label: 'Queues', detail: 'Operations', href: '/queues' },
  { label: 'Storage', detail: 'Operations', href: '/storage' },
  { label: 'Releases', detail: 'Operations', href: '/releases' },
  { label: 'Rollouts', detail: 'Operations', href: '/rollouts' },
  { label: 'Logs', detail: 'Operations', href: '/logs' },
  { label: 'Community', detail: 'Community', href: '/community' },
  { label: 'Contributors', detail: 'Community', href: '/community/contributors' },
  { label: 'Coverage needs', detail: 'Community', href: '/community/needs' },
  { label: 'Users', detail: 'Administration', href: '/users' },
  { label: 'Roles', detail: 'Administration', href: '/roles' },
  { label: 'API keys', detail: 'Administration', href: '/api-keys' },
  { label: 'Audit log', detail: 'Administration', href: '/audit-logs' },
  { label: 'Notifications', detail: 'Administration', href: '/notifications' },
  { label: 'Settings', detail: 'Administration', href: '/settings' },
];
