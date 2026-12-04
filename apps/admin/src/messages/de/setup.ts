/** Erste Anmeldung eines Kontos: neues Passwort und zweiter Faktor, bevor die Konsole aufgeht. */
export const setup = {
  title: 'Konto einrichten',
  text: 'Ihr Konto braucht diese Schritte, bevor Sie das Operations Center von {brand} nutzen können.',
  signedInAs: 'Angemeldet als {email}.',
  stepsLabel: 'Schritte der Einrichtung',
  step: 'Schritt {number}',
  state: {
    done: 'Erledigt',
    current: 'Jetzt',
    waiting: 'Nach Schritt {number}',
  },
  password: {
    title: 'Neues Passwort festlegen',
    text: 'Ersetzen Sie das Einmalpasswort durch ein Passwort, das nur Sie kennen.',
    done: 'Neues Passwort festgelegt.',
  },
  factor: {
    title: 'Zweiten Faktor einrichten',
    text: 'Ihre Rolle verlangt einen zweiten Faktor. Jede Anmeldung fragt danach.',
    waiting: 'Legen Sie zuerst ein neues Passwort fest.',
    method: 'Art des zweiten Faktors',
    app: 'Authenticator-App',
    passkey: 'Passkey',
    appIntro: 'Eine App auf Telefon oder Computer zeigt alle 30 Sekunden einen neuen sechsstelligen Code.',
    passkeyText:
      'Ihr Browser, Telefon oder Sicherheitsschlüssel bewahrt den Passkey auf. Sie bestätigen ihn mit dem neuen Passwort.',
    passkeyStart: 'Passkey anlegen',
    passkeyUnsupported: 'Dieser Browser kann keine Passkeys anlegen. Verwenden Sie eine Authenticator-App.',
    passkeyNoSite:
      'Dieser Server hat keine Seite für Passkeys eingerichtet. Verwenden Sie eine Authenticator-App.',
  },
  codes: {
    title: 'Wiederherstellungscodes aufbewahren',
    text: 'Ein Wiederherstellungscode ersetzt den zweiten Faktor für eine Anmeldung, etwa wenn das Telefon verloren ist. Laden Sie die Codes jetzt herunter oder kopieren Sie sie, und bewahren Sie sie dort auf, wo Sie Passwörter aufbewahren.',
    done: 'Codes gespeichert, weiter',
  },
  logout: 'Abmelden',
};
