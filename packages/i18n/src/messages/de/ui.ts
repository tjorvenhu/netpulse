import type { Shape } from '../../translator';
import type { ui as en } from '../en/ui';

export const ui: Shape<typeof en> = {
  noData: 'keine Daten',
  notAvailable: 'nicht verfügbar',
  demo: {
    tag: 'Demo',
    tagHint: 'Synthetische Demodaten. Keine Messung.',
    bannerTitle: 'Demo-Modus',
    bannerText:
      'Jede Zahl auf dieser Seite ist synthetisch. Nichts davon wurde im Internet gemessen.',
  },
  coverage: {
    nodes: '{count, plural, one {# Knoten} other {# Knoten}}',
    networks: '{count, plural, one {# Netz} other {# Netze}}',
    countries: '{count, plural, one {# Land} other {# Länder}}',
    label: 'Grundlage:',
  },
  freshness: {
    age: 'Datenalter {age}',
    newest: 'Neueste Messung: {time}',
    none: 'Keine Messung empfangen',
  },
  stat: {
    change24h: '24 h',
    changeLabel: 'Veränderung in 24 Stunden: {value}',
  },
  time: {
    now: 'jetzt',
  },
  copy: {
    label: 'In die Zwischenablage kopieren',
    done: 'Kopiert',
    failed: 'Kopieren fehlgeschlagen',
  },
  empty: {
    title: 'Keine Einträge',
    filtered: 'Kein Eintrag passt zu den Filtern.',
    clearFilters: 'Filter löschen',
  },
  error: {
    title: 'Das wurde nicht geladen',
    generic: 'Die Anfrage ist fehlgeschlagen.',
    network: 'Die API hat nicht geantwortet. Verbindung prüfen und erneut versuchen.',
    unavailable: 'Dieser Teil der Plattform ist gerade nicht verfügbar.',
    not_found: 'Diesen Eintrag gibt es nicht.',
    forbidden: 'Ihr Konto hat darauf keinen Zugriff.',
    unauthenticated: 'Ihre Sitzung ist beendet. Bitte erneut anmelden.',
    mfa_required: 'Dafür ist ein zweiter Faktor nötig.',
    rate_limited: 'Zu viele Anfragen. Kurz warten und erneut versuchen.',
    validation: 'Die Anfrage war ungültig.',
    conflict: 'Der Eintrag wurde inzwischen geändert. Neu laden und erneut versuchen.',
    code: 'Code {code}, Status {status}',
  },
  loading: {
    label: 'Lädt',
  },
  logo: {
    home: '{brand}, Startseite',
  },
  nav: {
    main: 'Hauptnavigation',
    menu: 'Menü',
    openMenu: 'Menü öffnen',
    closeMenu: 'Menü schließen',
    collapseSidebar: 'Seitenleiste einklappen',
    expandSidebar: 'Seitenleiste ausklappen',
    skipToContent: 'Zum Inhalt springen',
  },
  locale: {
    label: 'Sprache',
  },
  asn: {
    label: 'Autonomes System {asn}',
  },
  code: {
    label: 'Code',
  },
  secondFactor: {
    key: 'Schlüssel',
    copyKey: 'Schlüssel kopieren',
    link: 'Einrichtungslink',
    openApp: 'In Authenticator-App öffnen',
    codes: 'Wiederherstellungscodes',
    copyCodes: 'Wiederherstellungscodes kopieren',
    download: 'Als Textdatei herunterladen',
  },
  distinction: {
    grade: 'Stufe {grade}',
    limited: 'Limitierte Auszeichnung. Sie kann nicht mehr erworben werden.',
    awarded: 'Verliehen am {date}',
    locked: 'Noch nicht erreicht',
    empty: 'Noch keine Auszeichnungen',
    more: '{count} weitere',
  },
  signIn: {
    email: 'E-Mail',
    password: 'Passwort',
    submit: 'Anmelden',
    failed: 'E-Mail oder Passwort stimmt nicht.',
    code: 'Code aus Ihrer Authenticator-App',
    codeHint: 'Sechs Ziffern.',
    verify: 'Bestätigen',
    codeFailed: 'Der Code stimmt nicht.',
    back: 'Anderes Konto verwenden',
    passkey: 'Mit Passkey anmelden',
    usePasskey: 'Passkey verwenden',
    or: 'oder',
    passkeyOnly: 'Dieses Konto bestätigt die Anmeldung mit einem Passkey.',
  },
  score: {
    total: 'Beitragswert',
    of: 'von {max}',
    points: '{points} von {max} Punkten',
    notEligible: 'Noch nicht gewertet',
    summary: 'Bestandteile des Werts',
  },
};
