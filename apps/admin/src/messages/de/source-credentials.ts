/** Details einer externen Quelle und ihre Zugangsdaten (Seite Quellen). */
export const sourceCredentials = {
  title: 'Zugangsdaten',
  intro:
    'Ein hier gespeicherter Wert gilt vor der Umgebungsvariable. Der Server speichert ihn verschlüsselt und zeigt ihn nie wieder an.',
  none: 'Diese Quelle braucht keine Zugangsdaten.',
  notConfigured: 'Nicht eingerichtet',
  column: 'Zugangsdaten',
  openFor: 'Zugangsdaten von {name}: {state}',
  origin: {
    stored: 'Hier gesetzt',
    environment: 'Aus der Umgebung',
    unset: 'Nicht gesetzt',
  },
  state: {
    stored: 'Im Operations Center gesetzt. Gilt vor {env}.',
    environment: 'Kommt aus der Umgebungsvariable {env}.',
    unset: 'Nicht gesetzt. Die Umgebungsvariable {env} ist ebenfalls leer.',
    endsWith: 'Endet auf {hint}.',
    required: 'Ohne diesen Wert läuft die Quelle nicht.',
    optional: 'Optional.',
    unreadable:
      'Ein gespeicherter Wert ist vorhanden, lässt sich mit dem aktuellen Schlüssel aber nicht entschlüsseln. Bis er neu gespeichert ist, nutzt die Quelle die Umgebungsvariable.',
    updated: 'Geändert',
    updatedBy: 'von {name}',
  },
  applies: {
    next_run: 'Gilt ab dem nächsten Abgleich. Kein Neustart nötig.',
    next_poll: 'Gilt ab der nächsten Abfrage des Archivs. Kein Neustart nötig.',
  },
  invalid: {
    empty: 'Bitte einen Wert eingeben.',
    length: 'Der Wert muss {min} bis {max} Zeichen lang sein.',
    space: 'Der Wert darf keine Leerzeichen, Zeilenumbrüche oder Steuerzeichen enthalten.',
  },
  secretLabel: 'Neuer Wert',
  secretPlaceholder: 'Schlüssel einfügen',
  listLabel: 'Kollektoren',
  save: 'Speichern',
  saveFor: '{label} speichern',
  saved: '{label} gespeichert.',
  savedSync: '{label} gespeichert. Der Abgleich der Quelle läuft.',
  remove: 'Gespeicherten Wert entfernen',
  removeTitle: 'Gespeicherten Wert entfernen?',
  removeToEnv: 'Danach gilt wieder die Umgebungsvariable {env}.',
  removeToNone: 'Danach ist kein Wert gesetzt: {env} ist leer.',
  removeRequired: 'Die Quelle hält bei ihrem nächsten Lauf an.',
  removed: 'Gespeicherter Wert von {label} entfernt.',
  readOnly: 'Nur Administratoren können Zugangsdaten ändern.',
  help: 'Wo es den Wert gibt',
  slots: {
    cloud_regions: {
      hetzner_api_token: {
        label: 'Hetzner-Cloud-API-Token',
        help: 'Cloud Console, Projekt, Security, API-Tokens. Lesezugriff genügt.',
      },
    },
    cloudflare_radar: {
      api_token: {
        label: 'Cloudflare-API-Token',
        help: 'Eigenes Token mit der Berechtigung Account, Radar, Read anlegen.',
      },
    },
    peeringdb: {
      api_key: {
        label: 'PeeringDB-API-Schlüssel',
        help: 'Im PeeringDB-Profil unter API Keys. Mit Schlüssel gilt ein höheres Abfragelimit.',
      },
    },
    routeviews: {
      collectors: {
        label: 'RouteViews-Kollektoren',
        help: 'Verzeichnisnamen aus dem Archiv, durch Komma getrennt, zum Beispiel route-views2. „off“ schaltet das Archiv ab.',
      },
    },
  },
};
