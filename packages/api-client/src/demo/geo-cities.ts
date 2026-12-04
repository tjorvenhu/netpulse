import type { GeoCity } from '../types';

/**
 * Gazetteer of the demo: the places of the demo world (geo.ts) with their real GeoNames entries
 * (id, name, first-level region, coordinates, population; www.geonames.org, CC BY 4.0), taken
 * from backend/internal/geo/cities.tsv.gz. The server searches some 70000 places, the demo these.
 *
 * Row: id:country:name:region:latitude:longitude:population.
 */
const ROWS: readonly string[] = [
  '2925533:DE:Frankfurt am Main:Hesse:50.1155:8.6842:650000',
  '2950159:DE:Berlin:State of Berlin:52.5244:13.4105:3426354',
  '2867714:DE:Munich:Bavaria:48.1374:11.5755:1505005',
  '2911298:DE:Hamburg:Hamburg:53.5507:9.993:1973896',
  '2934246:DE:Düsseldorf:North Rhine-Westphalia:51.2232:6.7793:618685',
  '2861650:DE:Nuremberg:Bavaria:49.4542:11.0775:515543',
  '2759794:NL:Amsterdam:North Holland:52.374:4.8897:741636',
  '2747891:NL:Rotterdam:South Holland:51.9225:4.4792:868135',
  '2756253:NL:Eindhoven:North Brabant:51.4408:5.4778:235691',
  '2643743:GB:London:England:51.5085:-0.1257:8961989',
  '2643123:GB:Manchester:England:53.481:-2.2374:568996',
  '2650225:GB:Edinburgh:Scotland:55.9521:-3.1965:514990',
  '2988507:FR:Paris:Île-de-France:48.8534:2.3488:2138551',
  "2995469:FR:Marseille:Provence-Alpes-Côte d'Azur:43.297:5.3811:877215",
  '2996944:FR:Lyon:Auvergne-Rhône-Alpes:45.7491:4.8479:520774',
  '2982681:FR:Roubaix:Hauts-de-France:50.6942:3.1746:99507',
  '3173435:IT:Milan:Lombardy:45.4643:9.1895:1371498',
  '3169070:IT:Rome:Lazio:41.8919:12.5113:2318895',
  '3117735:ES:Madrid:Madrid:40.4165:-3.7026:3255944',
  '3128760:ES:Barcelona:Catalonia:41.3888:2.159:1686208',
  '2673730:SE:Stockholm:Stockholm:59.3294:18.0687:1515017',
  '2711537:SE:Gothenburg:Västra Götaland:57.7072:11.9668:608462',
  '2657896:CH:Zürich:Zurich:47.3667:8.55:415367',
  '2660646:CH:Geneva:Geneva:46.2022:6.1457:201741',
  '756135:PL:Warsaw:Mazovia:52.2298:21.0118:1702139',
  '3094802:PL:Kraków:Lesser Poland:50.0614:19.9366:816614',
  '524901:RU:Moscow:Moscow:55.752:37.6178:10381222',
  '498817:RU:Saint Petersburg:St. Petersburg:59.9386:30.3141:5351935',
  '2761369:AT:Vienna:Vienna:48.2085:16.3721:1691468',
  '2800866:BE:Brussels:Brussels Capital:50.8505:4.3488:1019022',
  '658225:FI:Helsinki:Uusimaa:60.1695:24.9355:658864',
  '3143244:NO:Oslo:Oslo:59.9127:10.7461:1082575',
  '2618425:DK:Copenhagen:Capital Region:55.6759:12.5655:1153615',
  '3067696:CZ:Prague:Prague:50.088:14.4208:1165581',
  '703448:UA:Kyiv:Kyiv City:50.4547:30.5238:2952301',
  '2964574:IE:Dublin:Leinster:53.3331:-6.2489:1024027',
  '2267057:PT:Lisbon:Lisbon:38.7251:-9.1498:517802',
  '683506:RO:Bucharest:Bucharest:44.4323:26.1063:1877155',
  '3054643:HU:Budapest:Budapest:47.4984:19.0405:1741041',
  '264371:GR:Athens:Attica:37.9838:23.7278:664046',
  '727011:BG:Sofia:Sofia-Capital:42.6975:23.3242:1152556',
  '3060972:SK:Bratislava:Bratislava Region:48.1482:17.1067:423737',
  '792680:RS:Belgrade:Central Serbia:44.804:20.4651:1273651',
  '3186886:HR:Zagreb:Zagreb:45.8144:15.978:663592',
  '593116:LT:Vilnius:Vilnius:54.6892:25.2798:542366',
  '588409:EE:Tallinn:Harjumaa:59.437:24.7535:394024',
  '3196359:SI:Ljubljana:Ljubljana:46.0511:14.5051:272220',
  '2960316:LU:Luxembourg:Luxembourg:49.6098:6.1327:76684',
  '456172:LV:Riga:Riga:56.946:24.1059:742572',
  '3413829:IS:Reykjavík:Capital Region:64.1355:-21.8954:118918',
  '146268:CY:Nicosia:Nicosia:35.1728:33.354:200452',
  '785842:MK:Skopje:Grad Skopje:41.9965:21.4314:474889',
  '3183875:AL:Tirana:Tirana:41.3274:19.8187:418495',
  '3191281:BA:Sarajevo:Federation of B&H:43.8486:18.3564:696731',
  '618426:MD:Chisinau:Chișinău Municipality:47.009:28.8594:635994',
  '625144:BY:Minsk:Minsk City:53.9002:27.5665:1742124',
  '2562305:MT:Valletta:Valletta:35.8997:14.5148:6794',
  '5128581:US:New York City:New York:40.7143:-74.006:8804190',
  '4744870:US:Ashburn:Virginia:39.0437:-77.4875:43511',
  '4887398:US:Chicago:Illinois:41.85:-87.65:2664452',
  '4684888:US:Dallas:Texas:32.7831:-96.8067:1326087',
  '5368361:US:Los Angeles:California:34.0522:-118.2437:3820914',
  '5391959:US:San Francisco:California:37.7749:-122.4194:827526',
  '5809844:US:Seattle:Washington:47.6062:-122.3321:780995',
  '4164138:US:Miami:Florida:25.7743:-80.1937:487014',
  '4180439:US:Atlanta:Georgia:33.749:-84.388:510823',
  '5419384:US:Denver:Colorado:39.7392:-104.9847:729019',
  '6167865:CA:Toronto:Ontario:43.6533:-79.3839:2794356',
  '6077243:CA:Montréal:Quebec:45.5088:-73.5878:1762949',
  '6173331:CA:Vancouver:British Columbia:49.2497:-123.1193:662248',
  '3530597:MX:Mexico City:Mexico City:19.4285:-99.1277:12294193',
  '3621849:CR:San José:San José:9.9339:-84.0849:335007',
  '3703443:PA:Panama City:Panamá:8.9936:-79.5197:408168',
  '3598132:GT:Guatemala City:Guatemala:14.6407:-90.5133:994938',
  '3492908:DO:Santo Domingo:Nacional:18.4719:-69.8923:2201941',
  '3553478:CU:Havana:Havana:23.133:-82.383:2163824',
  '3718426:HT:Port-au-Prince:Ouest:18.5435:-72.3388:1234742',
  '3617763:NI:Managua:Managua Department:12.1328:-86.2504:973087',
  '3600949:HN:Tegucigalpa:Francisco Morazán Department:14.0818:-87.2068:850848',
  '3583361:SV:San Salvador:San Salvador Department:13.6894:-89.1872:525990',
  '3448439:BR:São Paulo:São Paulo:-23.5475:-46.6361:12400232',
  '3451190:BR:Rio de Janeiro:Rio de Janeiro:-22.9064:-43.1822:6747815',
  '3399415:BR:Fortaleza:Ceará:-3.7172:-38.5431:2400000',
  '3452925:BR:Porto Alegre:Rio Grande do Sul:-30.0328:-51.2302:1488252',
  '3435910:AR:Buenos Aires:Buenos Aires F.D.:-34.6132:-58.3772:2891082',
  '3871336:CL:Santiago:Santiago Metropolitan:-33.4569:-70.6483:4837295',
  '3688689:CO:Bogotá:Bogota D.C.:4.6097:-74.0818:7674366',
  '3936456:PE:Lima:Lima Province:-12.0432:-77.0282:7737002',
  '3652462:EC:Quito:Pichincha:-0.2299:-78.525:2781641',
  '3441575:UY:Montevideo:Montevideo Department:-34.9033:-56.1882:1270737',
  '3646738:VE:Caracas:Distrito Federal:10.488:-66.8792:3000000',
  '3911925:BO:La Paz:La Paz Department:-16.5:-68.15:2004652',
  '3439389:PY:Asunción:Asuncion:-25.2865:-57.647:1482200',
  '1275339:IN:Mumbai:Maharashtra:19.0728:72.8826:12691836',
  '1273294:IN:Delhi:Delhi:28.652:77.2315:11034555',
  '1277333:IN:Bengaluru:Karnataka:12.9719:77.5937:8495492',
  '1264527:IN:Chennai:Tamil Nadu:13.0878:80.2785:4681087',
  '1269843:IN:Hyderabad:Telangana:17.384:78.4564:6993262',
  '1850147:JP:Tokyo:Tokyo:35.6895:139.6917:9733276',
  '1853909:JP:Osaka:Osaka:34.6938:135.5011:2753862',
  '1863967:JP:Fukuoka:Fukuoka:33.6:130.4167:1612392',
  '1880252:SG:Singapore::1.2897:103.8501:5638700',
  '1835848:KR:Seoul:Seoul:37.566:126.9784:10349312',
  '1819729:HK:Hong Kong::22.2783:114.1747:7396076',
  '1642911:ID:Jakarta:Jakarta:-6.2146:106.8451:8540121',
  '1668341:TW:Taipei:Taiwan:25.0531:121.5264:7871900',
  '745044:TR:Istanbul:Istanbul:41.0138:28.9497:15701602',
  '323786:TR:Ankara:Ankara:39.9199:32.8543:3517182',
  '1796236:CN:Shanghai:Shanghai:31.2222:121.4581:24874500',
  '1816670:CN:Beijing:Beijing:39.9075:116.3972:18960744',
  '1609350:TH:Bangkok:Bangkok:13.754:100.5014:5104476',
  '1735161:MY:Kuala Lumpur:Kuala Lumpur:3.1412:101.6865:1453975',
  '1566083:VN:Ho Chi Minh City:Ho Chi Minh City (HCMC):10.823:106.6297:14002598',
  '1581130:VN:Hanoi:Hanoi:21.0245:105.8412:8053663',
  '293397:IL:Tel Aviv:Tel Aviv:32.0809:34.7806:432892',
  '1701668:PH:Manila:National Capital Region:14.6042:120.9822:1600000',
  '292223:AE:Dubai:Dubai:25.0773:55.3093:3790000',
  '108410:SA:Riyadh:Riyadh Region:24.6877:46.7219:4205961',
  '1174872:PK:Karachi:Sindh:24.8608:67.0104:11624219',
  '1185241:BD:Dhaka:Dhaka Division:23.7104:90.4074:10356500',
  '1526384:KZ:Almaty:Almaty:43.2525:76.9115:1977011',
  '611717:GE:Tbilisi:Tbilisi:41.6914:44.8341:1331485',
  '616052:AM:Yerevan:Yerevan:40.1777:44.5126:1144700',
  '587084:AZ:Baku:Baki:40.3777:49.892:2351300',
  '1248991:LK:Colombo:Western Province:6.9355:79.8487:648034',
  '290030:QA:Doha:Baladiyat ad Dawhah:25.2855:51.531:344939',
  '285787:KW:Kuwait City:Al Asimah:29.367:47.9743:60064',
  '1283240:NP:Kathmandu:Bagmati Province:27.7017:85.3206:1442271',
  '250441:JO:Amman:Amman:31.9552:35.945:1275857',
  '2028462:MN:Ulan Bator:Ulaanbaatar:47.9077:106.8832:844818',
  '1512569:UZ:Tashkent:Tashkent:41.2647:69.2163:1978028',
  '1821306:KH:Phnom Penh:Phnom Penh:11.5625:104.916:1573544',
  '290340:BH:Manama:Manama:26.2279:50.5857:147074',
  '287286:OM:Muscat:Muscat:23.5841:58.4078:797000',
  '71137:YE:Sanaa:Amanat Alasimah:15.3545:44.2065:1937451',
  '1138958:AF:Kabul:Kabul:34.5281:69.1723:4434550',
  '162183:TM:Ashgabat:Ashgabat:37.95:58.3833:1030063',
  '1221874:TJ:Dushanbe:Dushanbe:38.5358:68.7791:679400',
  '1528675:KG:Bishkek:Bishkek:42.87:74.59:900000',
  '1651944:LA:Vientiane:Vientiane Prefecture:17.9667:102.6:840940',
  '1298824:MM:Yangon:Yangon:16.8053:96.1561:4477638',
  '98182:IQ:Baghdad:Baghdad:33.3406:44.4009:7216000',
  '170654:SY:Damascus:Damascus Governorate:33.5102:36.2913:1569394',
  '1252416:BT:Thimphu:Thimphu District:27.4661:89.6419:98676',
  '1820906:BN:Bandar Seri Begawan:Brunei-Muara District:4.8904:114.9401:64409',
  '993800:ZA:Johannesburg:Gauteng:-26.2023:28.0436:9418183',
  '3369157:ZA:Cape Town:Western Cape:-33.9258:18.4232:4772846',
  '2332459:NG:Lagos:Lagos:6.4541:3.3947:15388000',
  '360630:EG:Cairo:Cairo:30.0626:31.2497:9606916',
  '184745:KE:Nairobi:Nairobi County:-1.2833:36.8167:4397073',
  '2553604:MA:Casablanca:Casablanca-Settat:33.5883:-7.6114:3665954',
  '2464470:TN:Tunis:Tunis Governorate:36.819:10.1658:693210',
  '2306104:GH:Accra:Greater Accra:5.556:-0.1969:1963264',
  '2507480:DZ:Algiers:Algiers:36.7323:3.0875:2364230',
  '160263:TZ:Dar es Salaam:Dar es Salaam Region:-6.8235:39.2695:5383728',
  '232422:UG:Kampala:Central Region:0.3163:32.5822:1680600',
  '2253354:SN:Dakar:Dakar:14.6937:-17.4441:2646503',
  '344979:ET:Addis Ababa:Addis Ababa:9.025:38.7469:3860000',
  '934154:MU:Port Louis:Port Louis:-20.1619:57.4989:155226',
  '202061:RW:Kigali:Kigali:-1.95:30.0589:1132686',
  '2293538:CI:Abidjan:Abidjan Autonomous District:5.3544:-4.0017:6321017',
  '2440485:NE:Niamey:Niamey:13.5137:2.1098:1323691',
  '2460596:ML:Bamako:Bamako:12.6092:-7.9752:4227569',
  '379252:SD:Khartoum:Khartoum:15.5518:32.5324:1974647',
  '53654:SO:Mogadishu:Banaadir:2.0371:45.3438:2587183',
  '2232593:CM:Douala:Littoral:4.0483:9.7043:1338082',
  '2240449:AO:Luanda:Luanda:-8.8368:13.2343:2776168',
  '1040652:MZ:Maputo:Maputo City:-25.9655:32.5832:1254837',
  '909137:ZM:Lusaka:Lusaka Province:-15.4067:28.2871:2212301',
  '890299:ZW:Harare:Harare:-17.8277:31.0534:1542813',
  '1070940:MG:Antananarivo:Analamanga:-18.9137:47.5361:1349501',
  '2210247:LY:Tripoli:Tripoli:32.8874:13.1873:1302947',
  '2314302:CD:Kinshasa:Kinshasa:-4.3276:15.3136:16000000',
  '933773:BW:Gaborone:Gaborone:-24.6545:25.9086:246325',
  '3352136:NA:Windhoek:Khomas Region:-22.5594:17.0832:386219',
  '2147714:AU:Sydney:New South Wales:-33.8679:151.2073:5638830',
  '2158177:AU:Melbourne:Victoria:-37.814:144.9633:5435590',
  '2174003:AU:Brisbane:Queensland:-27.4679:153.0281:2780063',
  '2063523:AU:Perth:Western Australia:-31.9522:115.8614:2384371',
  '2193733:NZ:Auckland:Auckland:-36.8485:174.7635:1547200',
  '2198148:FJ:Suva:Central:-18.1368:178.4253:77366',
  '2088122:PG:Port Moresby:National Capital:-9.4772:147.1509:283733',
];

export const DEMO_CITIES: readonly GeoCity[] = ROWS.map((row) => {
  const [id = '0', country = '', name = '', admin1 = '', lat = '0', lon = '0', pop = ''] =
    row.split(':');
  return {
    id: Number(id),
    name,
    admin1,
    country,
    latitude: Number(lat),
    longitude: Number(lon),
    population: pop === '' ? null : Number(pop),
  };
});

const BY_ID = new Map(DEMO_CITIES.map((city) => [city.id, city]));

export function demoCityById(id: number): GeoCity | undefined {
  return BY_ID.get(id);
}

/** Lower case without accents, like geo.Fold on the server. */
export function foldName(text: string): string {
  return text
    .normalize('NFD')
    .replace(/\p{Mn}/gu, '')
    .replace(/ß/g, 'ss')
    .toLowerCase()
    .trim()
    .replace(/\s+/g, ' ');
}

/** The ranking of the server: exact name, then prefix, then substring, larger places first. */
export function searchDemoCities(country: string, query: string, limit: number): GeoCity[] {
  const q = foldName(query);
  const code = country.toUpperCase();
  const hits: { city: GeoCity; rank: number }[] = [];
  for (const city of DEMO_CITIES) {
    if (code !== '' && city.country !== code) continue;
    const name = foldName(city.name);
    const rank =
      q === '' ? 2 : name === q ? 0 : name.startsWith(q) ? 1 : name.includes(q) ? 2 : -1;
    if (rank >= 0) hits.push({ city, rank });
  }
  hits.sort(
    (a, b) =>
      a.rank - b.rank ||
      (b.city.population ?? 0) - (a.city.population ?? 0) ||
      a.city.name.localeCompare(b.city.name),
  );
  return hits.slice(0, limit).map((hit) => hit.city);
}
