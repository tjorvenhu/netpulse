export const about = {
  title: 'Über die Messungen',
  description: 'Was die Knoten von {brand} ins Internet senden, wie oft, und wie Sie es abstellen.',
  whatTitle: 'Was gemessen wird und warum',
  what1:
    'Knoten von Freiwilligen und von der Plattform senden kleine Messungen an öffentliche Infrastruktur des Internets: Nameserver, Websites, Cloud-Regionen, Austauschpunkte und Zeitserver.',
  what2:
    'Die Ergebnisse zeigen, wo das Internet funktioniert und wo nicht. Diese Seite veröffentlicht sie zusammengefasst nach Land, Netz und Dienst.',
  what3:
    'Die Knoten führen feste Messmodule aus. Befehle oder anderen Code, der ihnen geschickt wird, können sie nicht ausführen.',
  typesTitle: 'Messarten',
  typesText:
    'Der Agent kann diese Messungen und den unten beschriebenen Durchsatztest ausführen. Andere Module hat er nicht.',
  typeColumn: 'Art',
  sentColumn: 'Was gesendet wird',
  types: {
    ping: 'ICMP-Echo-Anfragen. Höchstens 20 Pakete mit höchstens 1400 Byte, mindestens 100 ms Abstand.',
    dns: 'Eine DNS-Anfrage an einen Nameserver.',
    http: 'Eine GET- oder HEAD-Anfrage. Höchstens 1 MiB der Antwort wird gelesen und danach verworfen. Keine Cookies, keine Zugangsdaten, kein Anfrageinhalt.',
    tcp: 'Eine TCP-Verbindung wird geöffnet und wieder geschlossen.',
    tls: 'Ein TLS-Handshake. Es werden keine Anwendungsdaten gesendet.',
    ntp: 'Eine Zeitabfrage an einen NTP-Server, höchstens 4 Proben.',
    quic: 'Ein QUIC-Handshake.',
    traceroute: 'Pakete mit steigender TTL in Richtung des Ziels, höchstens 3 je Hop.',
  },
  throughput: 'Durchsatztests messen, wie schnell eine Verbindung herunter- und hochlädt. Für sie gelten eigene Regeln:',
  throughputRules: {
    targets:
      'Sie laufen nur gegen Server, die die Plattform selbst betreibt. Andere Adressen nimmt der Knoten für diesen Test nicht an.',
    consent:
      'Ab Werk sind sie aus. Der Betreiber eines Knotens schaltet sie ein und legt ein Tagesbudget fest, ohne Änderung 100 MiB.',
    mobile: 'Über mobile oder getaktete Verbindungen laufen sie nie.',
    size: 'Ein Test dauert höchstens 15 Sekunden und überträgt höchstens 25 MiB. Der Betreiber kann die Menge auf 200 MiB erhöhen. Die Plattform plant höchstens einen Test alle 6 Stunden je Knoten.',
    published:
      'Diese Seite veröffentlicht den Median vieler Knoten aus mehreren Netzen, nie die Geschwindigkeit eines einzelnen Knotens.',
  },
  limitsTitle: 'Grenzen',
  limits: {
    approved:
      'Nur freigegebene Ziele. Jedes Ziel hat ein Mensch geprüft und festgehalten, warum es gemessen werden darf: ein öffentlicher Dienst, vom Betreiber dokumentiert, oder mit Erlaubnis.',
    noScan:
      'Kein Scannen. Keine Adressbereiche und keine Portbereiche. Die Ports stammen aus einer festen Liste je Messart.',
    private:
      'Private Netze werden nie gemessen. Loopback-, private, Link-Local-, Carrier-NAT- und Multicast-Adressen werden abgelehnt, auch nach DNS-Auflösung und Weiterleitungen.',
    rate: 'Eine Aufgabe läuft je Knoten höchstens alle 30 Sekunden. Ein Traceroute läuft je Knoten höchstens alle 5 Minuten.',
    target:
      'Ohne andere Einstellung erhält ein Ziel aus dem ganzen Netz höchstens 60 Anfragen pro Minute, von höchstens 50 Knoten. Für ein einzelnes Ziel kann eine prüfende Person andere Grenzen setzen.',
    jitter:
      'Aufgaben starten mit zufälligem Versatz, damit Knoten ein Ziel nicht in derselben Sekunde erreichen.',
  },
  recognizeTitle: 'Woran Sie den Verkehr erkennen',
  recognize1:
    'HTTP-Anfragen tragen diesen User-Agent. Den Link legt die Installation fest, er unterscheidet sich daher je Installation.',
  recognize2:
    'Die Anfragen kommen aus vielen Netzen, weil Knoten auf Rechnern von Mitwirkenden laufen. Die Plattform veröffentlicht keine Liste der Knotenadressen.',
  recognize3:
    'Andere Protokolle tragen keine Kennung. Verkehr, der nicht zur Liste der Messarten passt, stammt nicht von diesen Knoten.',
  optOutTitle: 'Messungen gegen Ihre Systeme abstellen',
  optOut1:
    'Senden Sie eine Anfrage mit dem Formular. Einen Grund müssen Sie nicht nennen. Nennen Sie eines davon:',
  optOutScope: {
    prefix: 'eine Adresse oder ein Präfix, etwa 192.0.2.0/24',
    host: 'einen Hostnamen, etwa ns1.example.org',
    domain: 'eine Domain mit allen Namen darunter',
    asn: 'ein autonomes System, etwa AS64500',
  },
  optOut2:
    'Geben Sie eine Kontaktadresse an. Darüber bestätigen die Betreiber den Umfang und melden, wann die Sperre gilt.',
  optOut3:
    'Knoten mit Verbindung zum Controller stoppen innerhalb von etwa zwei Minuten, nachdem ein Betreiber die Sperre gespeichert hat. Knoten ohne Verbindung stoppen, wenn ihr Plan abläuft, spätestens nach 6 Stunden.',
  optOut4:
    'Eine Sperre beendet Messungen zu Ihren Systemen. Traceroutes zu anderen Zielen können weiter über Ihre Router laufen.',
  optOutAction: 'Opt-out anfragen',
  abuseAction: 'Missbrauch melden',
  abuseText:
    'Wenn der Verkehr Schaden verursacht oder eine der Grenzen oben verletzt hat, melden Sie ihn als Missbrauch.',
};

export const report = {
  title: 'Opt-out und Missbrauch melden',
  description:
    'Bitten Sie darum, Messungen gegen Ihre Systeme zu beenden, melden Sie Missbrauch, oder lassen Sie Daten löschen.',
  back: 'Über die Messungen',
  kind: 'Anliegen',
  kinds: {
    opt_out: 'Messungen beenden',
    abuse: 'Missbrauch melden',
    data_removal: 'Gesammelte Daten löschen',
    other: 'Etwas anderes',
  },
  kindHints: {
    opt_out:
      'Keine Messungen mehr an eine Adresse, ein Präfix, einen Hostnamen, eine Domain oder ein AS.',
    abuse: 'Der Verkehr hat Schaden verursacht oder eine Grenze verletzt.',
    data_removal: 'Ergebnisse löschen, die für ein Ziel gesammelt wurden.',
    other: 'Jede andere Frage zu den Messungen.',
  },
  subject: 'Was betroffen ist',
  subjectHint: 'Adresse, Präfix, Hostname, Domain oder AS-Nummer. Höchstens 300 Zeichen.',
  contact: 'Kontakt',
  contactHint:
    'Eine E-Mail-Adresse oder ein anderer Weg, Sie zu erreichen. Ohne Kontakt können die Betreiber nichts bestätigen.',
  message: 'Nachricht',
  messageHint: 'Optional, wenn Sie genannt haben, was betroffen ist. Höchstens 5000 Zeichen.',
  needSubject: 'Nennen Sie, was betroffen ist, oder schreiben Sie eine Nachricht.',
  submit: 'Meldung senden',
  privacy:
    'Die Meldung wird mit Kontakt, Betreff und Nachricht gespeichert. Nur die Betreiber dieser Installation lesen sie. Sie wird zwei Jahre nach dem Abschluss gelöscht.',
  rateLimited:
    'Von einer Adresse lassen sich fünf Meldungen pro Stunde senden. Versuchen Sie es später noch einmal.',
  rateLimitedIn:
    'Von einer Adresse lassen sich fünf Meldungen pro Stunde senden. Versuchen Sie es in {minutes} Minuten noch einmal.',
  doneTitle: 'Meldung eingegangen',
  doneText:
    'Die Betreiber dieser Installation sehen sie in ihrer Liste der Meldungen. Wenn Sie einen Kontakt angegeben haben, können sie Ihnen dort antworten.',
  reference: 'Referenz',
  demoDone: 'Demo-Modus. Die Meldung wurde an niemanden gesendet.',
  another: 'Weitere Meldung senden',
};
