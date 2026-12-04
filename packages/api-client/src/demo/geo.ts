/**
 * Countries of the demo world. Coordinates are those of well known cities (public facts). The
 * weight decides how many of the synthetic nodes a country gets. Weight 0: no node, the country
 * shows up as a coverage gap.
 */

export type Continent = 'EU' | 'NA' | 'SA' | 'AS' | 'AF' | 'OC';

export const CONTINENT_NAMES: Record<Continent, string> = {
  EU: 'Europe',
  NA: 'North America',
  SA: 'South America',
  AS: 'Asia',
  AF: 'Africa',
  OC: 'Oceania',
};

export const CONTINENTS: readonly Continent[] = ['EU', 'NA', 'SA', 'AS', 'AF', 'OC'];

export interface GeoLocation {
  /** Three letter location code used in node names. */
  code: string;
  city: string;
  lat: number;
  lon: number;
}

export interface GeoCountry {
  code: string;
  name: string;
  continent: Continent;
  /** Representative position: the first location. */
  lat: number;
  lon: number;
  weight: number;
  locations: GeoLocation[];
}

type Row = [code: string, name: string, continent: Continent, weight: number, locations: string];

const ROWS: Row[] = [
  // Europe
  ['DE', 'Germany', 'EU', 560, 'FRA:Frankfurt:50.11:8.68|BER:Berlin:52.52:13.40|MUC:Munich:48.14:11.58|HAM:Hamburg:53.55:9.99|DUS:Dusseldorf:51.22:6.77|NUE:Nuremberg:49.45:11.08'],
  ['NL', 'Netherlands', 'EU', 300, 'AMS:Amsterdam:52.37:4.90|RTM:Rotterdam:51.92:4.48|EIN:Eindhoven:51.44:5.47'],
  ['GB', 'United Kingdom', 'EU', 290, 'LON:London:51.51:-0.13|MAN:Manchester:53.48:-2.24|EDI:Edinburgh:55.95:-3.19'],
  ['FR', 'France', 'EU', 280, 'PAR:Paris:48.86:2.35|MRS:Marseille:43.30:5.37|LYS:Lyon:45.76:4.84|RBX:Roubaix:50.69:3.17'],
  ['IT', 'Italy', 'EU', 100, 'MIL:Milan:45.46:9.19|ROM:Rome:41.90:12.50'],
  ['ES', 'Spain', 'EU', 100, 'MAD:Madrid:40.42:-3.70|BCN:Barcelona:41.39:2.17'],
  ['SE', 'Sweden', 'EU', 90, 'STO:Stockholm:59.33:18.07|GOT:Gothenburg:57.71:11.97'],
  ['CH', 'Switzerland', 'EU', 90, 'ZRH:Zurich:47.38:8.54|GVA:Geneva:46.20:6.14'],
  ['PL', 'Poland', 'EU', 80, 'WAW:Warsaw:52.23:21.01|KRK:Krakow:50.06:19.94'],
  ['RU', 'Russia', 'EU', 60, 'MOW:Moscow:55.76:37.62|LED:Saint Petersburg:59.93:30.34'],
  ['AT', 'Austria', 'EU', 55, 'VIE:Vienna:48.21:16.37'],
  ['BE', 'Belgium', 'EU', 55, 'BRU:Brussels:50.85:4.35'],
  ['FI', 'Finland', 'EU', 50, 'HEL:Helsinki:60.17:24.94'],
  ['NO', 'Norway', 'EU', 50, 'OSL:Oslo:59.91:10.75'],
  ['DK', 'Denmark', 'EU', 50, 'CPH:Copenhagen:55.68:12.57'],
  ['CZ', 'Czechia', 'EU', 50, 'PRG:Prague:50.08:14.44'],
  ['UA', 'Ukraine', 'EU', 45, 'IEV:Kyiv:50.45:30.52'],
  ['IE', 'Ireland', 'EU', 35, 'DUB:Dublin:53.35:-6.26'],
  ['PT', 'Portugal', 'EU', 30, 'LIS:Lisbon:38.72:-9.14'],
  ['RO', 'Romania', 'EU', 30, 'BUH:Bucharest:44.43:26.10'],
  ['HU', 'Hungary', 'EU', 25, 'BUD:Budapest:47.50:19.04'],
  ['GR', 'Greece', 'EU', 22, 'ATH:Athens:37.98:23.73'],
  ['BG', 'Bulgaria', 'EU', 18, 'SOF:Sofia:42.70:23.32'],
  ['SK', 'Slovakia', 'EU', 12, 'BTS:Bratislava:48.15:17.11'],
  ['RS', 'Serbia', 'EU', 10, 'BEG:Belgrade:44.79:20.45'],
  ['HR', 'Croatia', 'EU', 10, 'ZAG:Zagreb:45.81:15.98'],
  ['LT', 'Lithuania', 'EU', 10, 'VNO:Vilnius:54.69:25.28'],
  ['EE', 'Estonia', 'EU', 10, 'TLL:Tallinn:59.44:24.75'],
  ['SI', 'Slovenia', 'EU', 9, 'LJU:Ljubljana:46.06:14.51'],
  ['LU', 'Luxembourg', 'EU', 9, 'LUX:Luxembourg:49.61:6.13'],
  ['LV', 'Latvia', 'EU', 8, 'RIX:Riga:56.95:24.11'],
  ['IS', 'Iceland', 'EU', 6, 'REK:Reykjavik:64.15:-21.94'],
  ['CY', 'Cyprus', 'EU', 4, 'NIC:Nicosia:35.19:33.38'],
  ['MK', 'North Macedonia', 'EU', 0, 'SKP:Skopje:42.00:21.43'],
  ['AL', 'Albania', 'EU', 0, 'TIA:Tirana:41.33:19.82'],
  ['BA', 'Bosnia and Herzegovina', 'EU', 0, 'SJJ:Sarajevo:43.86:18.41'],
  ['MD', 'Moldova', 'EU', 0, 'KIV:Chisinau:47.01:28.86'],
  ['BY', 'Belarus', 'EU', 0, 'MSQ:Minsk:53.90:27.57'],
  ['MT', 'Malta', 'EU', 0, 'MLA:Valletta:35.90:14.51'],

  // North America
  ['US', 'United States', 'NA', 700, 'NYC:New York:40.71:-74.01|IAD:Ashburn:39.04:-77.49|CHI:Chicago:41.88:-87.63|DFW:Dallas:32.78:-96.80|LAX:Los Angeles:34.05:-118.24|SFO:San Francisco:37.77:-122.42|SEA:Seattle:47.61:-122.33|MIA:Miami:25.76:-80.19|ATL:Atlanta:33.75:-84.39|DEN:Denver:39.74:-104.99'],
  ['CA', 'Canada', 'NA', 130, 'TOR:Toronto:43.65:-79.38|MTL:Montreal:45.50:-73.57|VAN:Vancouver:49.28:-123.12'],
  ['MX', 'Mexico', 'NA', 50, 'MEX:Mexico City:19.43:-99.13|QRO:Queretaro:20.59:-100.39'],
  ['CR', 'Costa Rica', 'NA', 4, 'SJO:San Jose:9.93:-84.08'],
  ['PA', 'Panama', 'NA', 4, 'PTY:Panama City:8.98:-79.52'],
  ['GT', 'Guatemala', 'NA', 0, 'GUA:Guatemala City:14.63:-90.51'],
  ['DO', 'Dominican Republic', 'NA', 0, 'SDQ:Santo Domingo:18.49:-69.93'],
  ['CU', 'Cuba', 'NA', 0, 'HAV:Havana:23.11:-82.37'],
  ['HT', 'Haiti', 'NA', 0, 'PAP:Port-au-Prince:18.59:-72.31'],
  ['NI', 'Nicaragua', 'NA', 0, 'MGA:Managua:12.11:-86.24'],
  ['HN', 'Honduras', 'NA', 0, 'TGU:Tegucigalpa:14.07:-87.19'],
  ['SV', 'El Salvador', 'NA', 0, 'SAL:San Salvador:13.69:-89.22'],

  // South America
  ['BR', 'Brazil', 'SA', 210, 'SAO:Sao Paulo:-23.55:-46.63|RIO:Rio de Janeiro:-22.91:-43.17|FOR:Fortaleza:-3.73:-38.53|POA:Porto Alegre:-30.03:-51.23'],
  ['AR', 'Argentina', 'SA', 40, 'BUE:Buenos Aires:-34.60:-58.38'],
  ['CL', 'Chile', 'SA', 22, 'SCL:Santiago:-33.45:-70.67'],
  ['CO', 'Colombia', 'SA', 22, 'BOG:Bogota:4.71:-74.07'],
  ['PE', 'Peru', 'SA', 9, 'LIM:Lima:-12.05:-77.04'],
  ['EC', 'Ecuador', 'SA', 5, 'UIO:Quito:-0.18:-78.47'],
  ['UY', 'Uruguay', 'SA', 5, 'MVD:Montevideo:-34.90:-56.16'],
  ['VE', 'Venezuela', 'SA', 4, 'CCS:Caracas:10.48:-66.90'],
  ['BO', 'Bolivia', 'SA', 0, 'LPB:La Paz:-16.50:-68.15'],
  ['PY', 'Paraguay', 'SA', 0, 'ASU:Asuncion:-25.26:-57.58'],

  // Asia
  ['IN', 'India', 'AS', 230, 'BOM:Mumbai:19.08:72.88|DEL:Delhi:28.61:77.21|BLR:Bengaluru:12.97:77.59|MAA:Chennai:13.08:80.27|HYD:Hyderabad:17.39:78.49'],
  ['JP', 'Japan', 'AS', 220, 'TYO:Tokyo:35.68:139.69|OSA:Osaka:34.69:135.50|FUK:Fukuoka:33.59:130.40'],
  ['SG', 'Singapore', 'AS', 70, 'SIN:Singapore:1.35:103.82'],
  ['KR', 'South Korea', 'AS', 60, 'SEL:Seoul:37.57:126.98'],
  ['HK', 'Hong Kong', 'AS', 45, 'HKG:Hong Kong:22.32:114.17'],
  ['ID', 'Indonesia', 'AS', 45, 'JKT:Jakarta:-6.21:106.85'],
  ['TW', 'Taiwan', 'AS', 40, 'TPE:Taipei:25.03:121.57'],
  ['TR', 'Turkey', 'AS', 40, 'IST:Istanbul:41.01:28.98|ANK:Ankara:39.93:32.86'],
  ['CN', 'China', 'AS', 25, 'SHA:Shanghai:31.23:121.47|BJS:Beijing:39.90:116.41'],
  ['TH', 'Thailand', 'AS', 22, 'BKK:Bangkok:13.76:100.50'],
  ['MY', 'Malaysia', 'AS', 22, 'KUL:Kuala Lumpur:3.14:101.69'],
  ['VN', 'Vietnam', 'AS', 22, 'SGN:Ho Chi Minh City:10.82:106.63|HAN:Hanoi:21.03:105.85'],
  ['IL', 'Israel', 'AS', 22, 'TLV:Tel Aviv:32.09:34.78'],
  ['PH', 'Philippines', 'AS', 20, 'MNL:Manila:14.60:120.98'],
  ['AE', 'United Arab Emirates', 'AS', 20, 'DXB:Dubai:25.20:55.27'],
  ['SA', 'Saudi Arabia', 'AS', 12, 'RUH:Riyadh:24.71:46.68'],
  ['PK', 'Pakistan', 'AS', 12, 'KHI:Karachi:24.86:67.01'],
  ['BD', 'Bangladesh', 'AS', 10, 'DAC:Dhaka:23.81:90.41'],
  ['KZ', 'Kazakhstan', 'AS', 6, 'ALA:Almaty:43.24:76.89'],
  ['GE', 'Georgia', 'AS', 4, 'TBS:Tbilisi:41.72:44.83'],
  ['AM', 'Armenia', 'AS', 3, 'EVN:Yerevan:40.18:44.51'],
  ['AZ', 'Azerbaijan', 'AS', 3, 'BAK:Baku:40.41:49.87'],
  ['LK', 'Sri Lanka', 'AS', 3, 'CMB:Colombo:6.93:79.86'],
  ['QA', 'Qatar', 'AS', 3, 'DOH:Doha:25.29:51.53'],
  ['KW', 'Kuwait', 'AS', 3, 'KWI:Kuwait City:29.38:47.99'],
  ['NP', 'Nepal', 'AS', 2, 'KTM:Kathmandu:27.72:85.32'],
  ['JO', 'Jordan', 'AS', 2, 'AMM:Amman:31.95:35.93'],
  ['MN', 'Mongolia', 'AS', 1, 'ULN:Ulaanbaatar:47.89:106.91'],
  ['UZ', 'Uzbekistan', 'AS', 0, 'TAS:Tashkent:41.30:69.24'],
  ['KH', 'Cambodia', 'AS', 0, 'PNH:Phnom Penh:11.56:104.92'],
  ['BH', 'Bahrain', 'AS', 0, 'BAH:Manama:26.23:50.59'],
  ['OM', 'Oman', 'AS', 0, 'MCT:Muscat:23.59:58.41'],
  ['YE', 'Yemen', 'AS', 0, 'SAH:Sanaa:15.37:44.19'],
  ['AF', 'Afghanistan', 'AS', 0, 'KBL:Kabul:34.56:69.21'],
  ['TM', 'Turkmenistan', 'AS', 0, 'ASB:Ashgabat:37.96:58.33'],
  ['TJ', 'Tajikistan', 'AS', 0, 'DYU:Dushanbe:38.56:68.79'],
  ['KG', 'Kyrgyzstan', 'AS', 0, 'FRU:Bishkek:42.87:74.59'],
  ['LA', 'Laos', 'AS', 0, 'VTE:Vientiane:17.98:102.63'],
  ['MM', 'Myanmar', 'AS', 0, 'RGN:Yangon:16.87:96.20'],
  ['IQ', 'Iraq', 'AS', 0, 'BGW:Baghdad:33.31:44.37'],
  ['SY', 'Syria', 'AS', 0, 'DAM:Damascus:33.51:36.28'],
  ['BT', 'Bhutan', 'AS', 0, 'PBH:Thimphu:27.47:89.64'],
  ['BN', 'Brunei', 'AS', 0, 'BWN:Bandar Seri Begawan:4.90:114.94'],

  // Africa
  ['ZA', 'South Africa', 'AF', 40, 'JNB:Johannesburg:-26.20:28.05|CPT:Cape Town:-33.92:18.42'],
  ['NG', 'Nigeria', 'AF', 14, 'LOS:Lagos:6.52:3.38'],
  ['EG', 'Egypt', 'AF', 12, 'CAI:Cairo:30.04:31.24'],
  ['KE', 'Kenya', 'AF', 12, 'NBO:Nairobi:-1.29:36.82'],
  ['MA', 'Morocco', 'AF', 6, 'CAS:Casablanca:33.57:-7.59'],
  ['TN', 'Tunisia', 'AF', 4, 'TUN:Tunis:36.81:10.18'],
  ['GH', 'Ghana', 'AF', 4, 'ACC:Accra:5.60:-0.19'],
  ['DZ', 'Algeria', 'AF', 3, 'ALG:Algiers:36.75:3.06'],
  ['TZ', 'Tanzania', 'AF', 3, 'DAR:Dar es Salaam:-6.79:39.21'],
  ['UG', 'Uganda', 'AF', 3, 'KLA:Kampala:0.35:32.58'],
  ['SN', 'Senegal', 'AF', 3, 'DKR:Dakar:14.72:-17.47'],
  ['ET', 'Ethiopia', 'AF', 2, 'ADD:Addis Ababa:9.03:38.74'],
  ['MU', 'Mauritius', 'AF', 2, 'MRU:Port Louis:-20.16:57.50'],
  ['RW', 'Rwanda', 'AF', 0, 'KGL:Kigali:-1.94:30.06'],
  ['CI', 'Ivory Coast', 'AF', 0, 'ABJ:Abidjan:5.36:-4.01'],
  ['TD', 'Chad', 'AF', 0, 'NDJ:N Djamena:12.13:15.06'],
  ['NE', 'Niger', 'AF', 0, 'NIM:Niamey:13.51:2.11'],
  ['ML', 'Mali', 'AF', 0, 'BKO:Bamako:12.64:-8.00'],
  ['SD', 'Sudan', 'AF', 0, 'KRT:Khartoum:15.50:32.56'],
  ['SO', 'Somalia', 'AF', 0, 'MGQ:Mogadishu:2.05:45.32'],
  ['CM', 'Cameroon', 'AF', 0, 'DLA:Douala:4.05:9.77'],
  ['AO', 'Angola', 'AF', 0, 'LAD:Luanda:-8.84:13.23'],
  ['MZ', 'Mozambique', 'AF', 0, 'MPM:Maputo:-25.97:32.57'],
  ['ZM', 'Zambia', 'AF', 0, 'LUN:Lusaka:-15.39:28.32'],
  ['ZW', 'Zimbabwe', 'AF', 0, 'HRE:Harare:-17.83:31.05'],
  ['MG', 'Madagascar', 'AF', 0, 'TNR:Antananarivo:-18.88:47.51'],
  ['LY', 'Libya', 'AF', 0, 'TIP:Tripoli:32.89:13.19'],
  ['CD', 'Democratic Republic of the Congo', 'AF', 0, 'FIH:Kinshasa:-4.44:15.27'],
  ['BW', 'Botswana', 'AF', 0, 'GBE:Gaborone:-24.63:25.92'],
  ['NA', 'Namibia', 'AF', 0, 'WDH:Windhoek:-22.56:17.08'],

  // Oceania
  ['AU', 'Australia', 'OC', 110, 'SYD:Sydney:-33.87:151.21|MEL:Melbourne:-37.81:144.96|BNE:Brisbane:-27.47:153.03|PER:Perth:-31.95:115.86'],
  ['NZ', 'New Zealand', 'OC', 25, 'AKL:Auckland:-36.85:174.76'],
  ['FJ', 'Fiji', 'OC', 1, 'SUV:Suva:-18.14:178.44'],
  ['PG', 'Papua New Guinea', 'OC', 0, 'POM:Port Moresby:-9.44:147.18'],
];

function parseLocations(text: string): GeoLocation[] {
  return text.split('|').map((entry) => {
    const [code = '', city = '', lat = '0', lon = '0'] = entry.split(':');
    return { code, city, lat: Number(lat), lon: Number(lon) };
  });
}

export const COUNTRIES: readonly GeoCountry[] = ROWS.map(([code, name, continent, weight, text]) => {
  const locations = parseLocations(text);
  const first = locations[0] ?? { code: 'XXX', city: '', lat: 0, lon: 0 };
  return { code, name, continent, lat: first.lat, lon: first.lon, weight, locations };
});

const BY_CODE = new Map(COUNTRIES.map((country) => [country.code, country]));

export function countryByCode(code: string): GeoCountry | undefined {
  return BY_CODE.get(code.toUpperCase());
}

export function countryName(code: string | null): string {
  if (!code) return 'Unknown';
  return BY_CODE.get(code)?.name ?? code;
}

export function rirFor(continent: Continent): string {
  switch (continent) {
    case 'EU':
      return 'RIPE NCC';
    case 'NA':
      return 'ARIN';
    case 'SA':
      return 'LACNIC';
    case 'AF':
      return 'AFRINIC';
    default:
      return 'APNIC';
  }
}

/** Great circle distance in km. */
export function distanceKm(aLat: number, aLon: number, bLat: number, bLon: number): number {
  const rad = Math.PI / 180;
  const dLat = (bLat - aLat) * rad;
  const dLon = (bLon - aLon) * rad;
  const h =
    Math.sin(dLat / 2) ** 2 + Math.cos(aLat * rad) * Math.cos(bLat * rad) * Math.sin(dLon / 2) ** 2;
  return 6371 * 2 * Math.asin(Math.min(1, Math.sqrt(h)));
}
