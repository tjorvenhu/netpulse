export const nav = {
  overview: 'Übersicht',
  incidents: 'Störungen',
  networks: 'Netze',
  dns: 'DNS',
  cloud: 'Cloud',
  routing: 'Routing',
  explore: 'Erkunden',
  community: 'Community',
  search: 'Suche',
  api: 'API',
  account: 'Konto',
  join: 'Netz beitreten',
};

export const footer = {
  label: 'Fußzeile',
  status: 'Status der Plattform',
  docs: 'Dokumentation',
  privacy: 'Datenschutz',
  sources: 'Datenquellen',
  coverage: 'Abdeckung',
  repository: 'Quellcode',
  attributions: 'Diese Seite nutzt Daten von',
  noAttributions: 'Die Liste der externen Datenquellen konnte nicht geladen werden.',
  license: 'Lizenz: {license}',
};

export const meta = {
  titleTemplate: '{page} · {brand}',
  description:
    'Live-Messungen des öffentlichen Internets von unabhängigen Knoten: Verfügbarkeit, DNS, Routing und Störungen, jeweils mit der Abdeckung, auf der die Zahl beruht.',
};

export const errors = {
  notFoundTitle: 'Seite nicht gefunden',
  notFoundText: 'Unter dieser Adresse gibt es keine Seite.',
  toOverview: 'Zur Übersicht',
  errorTitle: 'Diese Seite wurde nicht geladen',
  errorText: 'Beim Aufbau der Seite ist ein Fehler aufgetreten. Die Messungen sind davon nicht betroffen.',
  digest: 'Referenz {digest}',
};

export const privacy = {
  title: 'Datenschutz',
  description: 'Was diese Seite über Knoten veröffentlicht und was sie in Ihrem Browser speichert.',
  nodesTitle: 'Was über Knoten öffentlich ist',
  nodes1: 'Einzelne Community-Knoten werden nie gezeigt. Sie erscheinen als Rasterzellen von mindestens einem Grad.',
  nodes2: 'IP-Adressen, Hostnamen, genaue Koordinaten und Betreiber von Community-Knoten stehen in keiner öffentlichen Antwort.',
  nodes3: 'Anker der Plattform in öffentlichen Rechenzentren werden auf Stadtebene gezeigt.',
  nodes4: 'Ein Profil ist privat, bis sein Inhaber es veröffentlicht. Jede öffentliche Angabe hat einen eigenen Schalter.',
  cookiesTitle: 'Cookies',
  cookieLocale: 'Speichert die gewählte Sprache für ein Jahr.',
  cookieSession: 'Wird nach der Anmeldung gesetzt. Endet mit der Sitzung.',
  cookieName: 'Name',
  cookiePurpose: 'Zweck',
  sessionCookieName: 'Sitzungs-Cookie',
  noTracking: 'Diese Seite lädt keine Skripte, Schriften oder Tracker von Dritten.',
};

export const sources = {
  title: 'Datenquellen',
  description: 'Externe Daten, die diese Seite nutzt, mit Lizenz und Herkunft.',
  name: 'Quelle',
  license: 'Lizenz',
  link: 'Herkunft',
  emptyTitle: 'Keine externen Quellen',
  emptyText: 'Die API nennt keine externen Datenquellen.',
  own: 'Alle Messungen auf dieser Seite stammen von Knoten dieses Netzes, sofern neben dem Wert keine Quelle steht.',
};
