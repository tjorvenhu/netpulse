/** Sicherheit des eigenen Kontos: zweite Faktoren und Passkeys. */
export const security = {
  password: 'Passwort',
  passwordHint: 'Das Passwort Ihres Kontos.',
  factors: {
    title: 'Zweiter Faktor',
    totp: 'Authenticator-App',
    totpOn: 'Eingerichtet',
    totpOff: 'Nicht eingerichtet',
    passkeys: 'Passkeys',
    passkeysNone: 'Keine',
    passkeysCount:
      '{count, plural, one {# Passkey} other {# Passkeys}}, davon {here} auf dieser Seite nutzbar',
    recoveryCodes: 'Wiederherstellungscodes',
    recoveryLeft: '{count, plural, one {# Code übrig} other {# Codes übrig}}',
    recoveryNone: 'Keine übrig',
    required: 'Für Ihre Rolle Pflicht',
    requiredYes: 'Ja',
    requiredNo: 'Nein',
  },
  passkeys: {
    title: 'Passkeys',
    siteText:
      'Ein Passkey gilt nur für die Seite, für die er angelegt wurde, hier {site}: Passkeys einer anderen Seite stehen in der Liste, funktionieren hier aber nicht.',
    noSiteText:
      'Dieser Server hat keine Seite für Passkeys eingerichtet. Neue Passkeys lassen sich hier nicht anlegen.',
    columns: {
      name: 'Name',
      site: 'Seite',
      state: 'Zustand',
      kind: 'Art',
      transports: 'Verbindungen',
      created: 'Hinzugefügt',
      lastUsed: 'Zuletzt verwendet',
    },
    here: 'Diese Seite',
    elsewhere: 'Andere Seite',
    usable: 'Funktioniert hier',
    notUsable: 'Nicht auf dieser Seite',
    cloneWarning: 'Mögliche Kopie',
    cloneWarningText:
      'Am {time} UTC hat der Passkey einen niedrigeren Zähler als zuvor gesendet. Er wurde möglicherweise kopiert.',
    synced: 'Über Geräte synchronisiert',
    device: 'Auf einem Gerät',
    empty: 'Noch keine Passkeys',
    emptyText: 'Ein Passkey meldet Sie ohne Passwort an und zählt als zweiter Faktor.',
    add: 'Passkey hinzufügen',
    addTitle: 'Passkey hinzufügen',
    addText:
      'Bestätigen Sie mit Ihrem Passwort. Danach legt Ihr Browser oder Sicherheitsschlüssel den Passkey an.',
    addSubmit: 'Passkey anlegen',
    added: 'Passkey {name} hinzugefügt',
    name: 'Name',
    nameHint: 'Bis zu 60 Zeichen, zum Beispiel das Gerät, auf dem er liegt.',
    browserTitle: 'Der Browser hat keinen Passkey angelegt',
    browserUnsupported:
      'Dieser Browser oder dieses Gerät unterstützt Passkeys für diese Seite nicht.',
    browserFailed:
      'Der Browser hat einen Fehler gemeldet. Versuchen Sie es erneut oder verwenden Sie einen anderen Sicherheitsschlüssel.',
    unavailableTitle: 'Passkeys nicht verfügbar',
    unavailableText: 'Der Server kann gerade keine Passkeys anlegen oder prüfen.',
    demoText:
      'Die Demo kann keine Passkeys anlegen oder prüfen, dafür braucht es einen echten Server. Auf einer echten Seite fragt Ihr Browser an dieser Stelle nach dem Passkey.',
    unsupportedTitle: 'In diesem Browser nicht verfügbar',
    unsupportedText:
      'Dieser Browser kann keine Passkeys anlegen. Verwenden Sie einen aktuellen Browser, um einen hinzuzufügen.',
    rename: '{name} umbenennen',
    renameTitle: '{name} umbenennen',
    renamed: 'Passkey umbenannt',
    remove: '{name} löschen',
    removeTitle: 'Passkey {name} löschen?',
    removeText:
      'Bestätigen Sie mit Ihrem Passwort. Der Passkey funktioniert danach für dieses Konto nicht mehr.',
    removeSubmit: 'Passkey löschen',
    removed: 'Passkey {name} gelöscht',
  },
  codes: {
    title: 'Ihre Wiederherstellungscodes',
    text: 'Diese Codes werden nur einmal angezeigt. Jeder Code ersetzt den zweiten Faktor für eine Anmeldung. Bewahren Sie sie außerhalb dieses Geräts auf.',
    label: 'Wiederherstellungscodes',
    done: 'Codes sind gespeichert',
  },
};
