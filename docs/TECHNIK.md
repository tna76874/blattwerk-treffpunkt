# Technik: eine Gruppe als verteilte Datenbank

Niemand muss dem Server vertrauen, auch nicht dem auf dem Rechner der Lehrkraft. Er prüft Unterschriften und reicht verschlüsselte Pakete
weiter. Jedes Mitglied hält den ganzen Stand der Gruppe verschlüsselt in seinem Browser (IndexedDB). Treffen sich zwei, tauschen sie aus, was
dem anderen fehlt. Schreiben mehrere dasselbe, gilt überall das Neuere. So kommt am Ende jedes Gerät zum selben Stand.

## Hineinkommen

**Mit dem eigenen Link oder QR-Code.** Die Lehrkraft lädt ihre Klassenliste, ihr Browser erzeugt je Person eine Einladung. Sie gilt, solange der
Server läuft, auch wenn die Lehrkraft nicht da ist. Sie enthält zwei unabhängige Schlüssel: einen für den Server und einen für die Inhalte.
Beide stehen hinter dem `#`, das ein Browser nie an einen Server schickt. Wer den Link hat, ist diese Person. Die Lehrkraft kann ihn sperren
und einen neuen ausgeben, der Arbeitsstand bleibt erhalten.

**Mit Adresse und PIN.** Das geht nur, solange die Lehrkraft Blattwerk offen hat, denn ihr Browser prüft die PIN und stellt der Person dann
eine eigene Einladung aus. Beide Browser beweisen einander die PIN, ohne sie zu verraten (PAKE über ristretto255). Der Server kennt nur die
vorderen Ziffern, die Nummer der Tür. Nach 20 falschen Versuchen schließt sie.

Einen Code, mit dem beliebige Leute beitreten, gibt es nicht.

**Umzug auf ein anderes eigenes Gerät.** Das alte Gerät öffnet eine Tür (vier Zeichen), das neue nennt sie. Der Server reicht dann nur
zwischen diesen beiden Paketen durch, ohne Ausweis und ohne Zugang zu einer Gruppe. Beide beweisen einander das Geheimnis aus dem Code mit
derselben PAKE wie bei der PIN: vier weitere Zeichen beim Eintippen, 128 Bit im QR-Code. Eine Tür gilt sechs Minuten, lässt immer nur ein Gerät
herein und höchstens fünf nacheinander, der Browser schließt sie nach drei falschen Codes. Vor dem Senden bestätigt der Mensch eine Zahl, die auf beiden Geräten
gleich sein muss. Der Server speichert davon nichts. Quelltext: `gruppen/umzug.go`.

## Was der Server weiß

| gespeichert (`gruppen.json`) | nur im Arbeitsspeicher | nie |
|---|---|---|
| Kennung und öffentlicher Schlüssel der Gruppe, Hash der Lehrkraft, Zeitpunkt des Öffnens, Kennungen gesperrter Links, bis zu vier versiegelte Marken mit ihrer Nummer, bei einem [Luanti-Server](LUANTI.md) dessen Kennung, wer draußen bleibt, und Prüfsummen der Benutzernamen | wer gerade verbunden ist (zufällige Kennung, IP-Adresse), Größe und Zeitpunkt der Pakete, Name der angemeldeten Lehrkraft, zu jeder Marke die Kennung dessen, der sie gerade hält, und bis wann | Namen der Gruppe und der Klasse, Inhalte, Einladungen, PINs, private Schlüssel |

Eine Mitgliederliste braucht er nicht: Jede Einladung trägt einen Pass, den der Schlüssel der Gruppe unterschrieben hat.

## Mehrere Server

Eine Gruppe darf sich an mehreren Servern treffen, zum Beispiel im Unterricht am Rechner der Lehrkraft und zu Hause an einem im Internet. Die
Lehrkraft trägt sie unter **Server** ein, alle Mitglieder erfahren es über die Gruppe selbst. Der Stand ist überall derselbe, weil er bei den
Mitgliedern liegt. Fällt einer aus, geht es über den anderen weiter.

## Marken

Manches darf es nur einmal geben, zum Beispiel den gültigen Spielstand einer gemeinsamen Welt. Dafür hebt der Server je Gruppe bis zu vier
Marken auf: versiegelte Zettel bis 4000 Zeichen mit fortlaufender Nummer. Lesen kann er sie nicht. Er sorgt nur für eines: **Ersetzen darf eine
Marke nur, wer ihre jetzige Nummer nennt.** Wollen zwei zugleich, gewinnt genau einer. Wer sie zuletzt gesetzt hat, hält sie 20 Sekunden und
kann das verlängern (wer das ist, steht nur im Arbeitsspeicher, nie in der Datei); so lange weist der Server andere ab. Anlegen, löschen und einer haltenden Person wegnehmen darf sie nur die Leitung, mit
Unterschrift der Gruppe. Eine Marke gilt erst, wenn sie auf der Platte steht. Sie lebt an genau einem Server, mehrere gleichen sie nicht ab. Der
Spielstand selbst liegt bei den Mitgliedern, nie hier. Was der Server dabei mitbekommt: welche zufällige Kennung gerade hält und wann sich eine
Marke ändert, also wann ungefähr gespielt wird. Den Inhalt, die Namen und den Spielstand sieht er nicht. Das Gegenstück im Browser beschreibt
[LUANTI.md](https://github.com/tna76874/blattwerk/blob/main/docs/LUANTI.md).

## Löschen

Eine Gruppe löschen kann, wer sie geöffnet hat, wer den Leitungsschlüssel hat, und im Notfall die Aufsicht (`TREFF_AUFSICHT`). Der Server
sagt es allen Verbundenen sofort und allen anderen, sobald sie die Seite wieder öffnen. Die Browser löschen dann alles, was sie von der Gruppe
aufbewahren. Dafür merkt er sich von einer gelöschten Gruppe nur noch die Kennung. Kennt ein Server eine Gruppe gar nicht, etwa nach dem
Verlust seiner Datei, löscht niemand etwas.

Erzwingen lässt sich das nicht: Ein Browser, der nie wieder online geht oder dessen Programm verändert wurde, behält seinen Geheimtext.

## Verschlüsselung

- Schlüssel der Gruppe: 32 zufällige Bytes im Browser der Lehrkraft, daraus mit HKDF-SHA-256 alle weiteren. Unterschriften Ed25519, Schlüsseltausch X25519, Inhalte AES-256-GCM.
- Jeder Eintrag ist von seinem Absender unterschrieben. Fälschungen und Anweisungen, die nur der Leitung zustehen, verwirft jeder Browser selbst.
- Einträge an einzelne Personen tragen statt der Empfänger eine Marke, die nur Absender und Empfänger erkennen.
- Zwischen zwei Browsern kommt eine zweite Schicht mit flüchtigen Schlüsseln dazu. Der Server sieht nicht einmal, wessen Einträge gerade wandern.
- Wird ein Link gesperrt, gilt für alles Neue ein neuer Gruppenschlüssel.
- Der Name des Servers steht in jeder Unterschrift, im Internet die Domain, im Schulnetz der Fingerabdruck seines Zertifikats. Bei einem anderen Server gilt sie nicht.

## Grenzen

- **Die Lehrkraft gibt alle Schlüssel aus und könnte damit alles lesen**, auch Nachrichten zwischen anderen und Arbeitsstände. Die Oberfläche zeigt ihr das nicht, technisch verhindern lässt es sich nicht.
- Neues kommt nur an, wenn zwei Mitglieder gleichzeitig online sind. Der Server hebt keine Inhalte auf.
- Mitglieder sehen von fremden Einträgen Absender, Zeit und Größe.
- Ein gesperrtes Mitglied behält, was es schon hat.
- Wer den Einladungslink einer Person mitliest, liest auch ihre alten Nachrichten. Links nicht über offene Kanäle verschicken.
- Wer mit PIN kommt, gibt seinen Namen selbst ein. „Prüfen“ klärt, wer dort sitzt.
- Ein bösartiger Server kann Verbindungen verweigern oder behaupten, eine Gruppe sei gelöscht. Dann trennt sie sich, aber die Daten bleiben auf allen Geräten: Gelöscht wird nur mit einer Unterschrift der Leitung. Lesen oder fälschen kann er nichts.
- Die Website liefert das Programm für den Browser aus. Wer sie verändert, kann Schlüssel abfangen.
- Sind alle Browser einer Gruppe geleert, sind ihre Daten weg. Je Mitglied ist Platz für etwa 10 MB.

Eine unabhängige Prüfung gab es nicht.

## Protokoll

JSON über WebSocket (`/ws`) oder einen WebRTC-Datenkanal, sonst kein Unterschied. Unterschriften über Teile mit 4 Byte Länge davor, erster Teil
`blattwerk server v1 <Zweck>`.

| vom Server | vom Browser |
|---|---|
| `frage` (Zufallszahl) | `hallo`: Gruppe, Kennung, Schlüssel, Pass der Leitung, Unterschrift unter die Zufallszahl |
| `da`, `kommt`, `geht`: wer verbunden ist | `an`: Paket an eine Verbindung |
| `von`: Paket von einer Verbindung | `sperre`, `loesche`, `tuer`: nur mit Unterschrift der Gruppe. Zu `loesche` gehört die `quittung`: Schlüssel der Gruppe und Unterschrift unter „geloescht“ und die Kennung. Der Server hebt sie auf und schickt sie mit `geloescht` und `stand` mit, jeder Browser prüft sie |
| `tuer`: Nummer der Tür, `klopf`: jemand mit PIN | `klopf`: ohne Ausweis, höchstens sechs kurze Pakete an eine offene Tür |
| `stand`: `da`, `weg` oder `unbekannt` | `stand`: ohne Ausweis, gibt es die Gruppe noch? |
| `luanti`: Antworten und Spielpakete | `luanti`: `liste`, `spielt`, `setze`, `raus` nur mit Unterschrift der Gruppe, dazu `auf`, `p`, `zu`, siehe [Weiterleitung](LUANTI.md) |
| `umzug`: `tuer`, `da`, `p` (Paket), `weg` | `umzug`: ohne Ausweis, `auf`, `an`, `p`, `raus` |
| `geloescht`, `nein`, `fehler` | |
| `marke`: Nummer und Inhalt, als Antwort oder weil jemand sie ersetzt hat | `marke`: lesen, halten oder ersetzen |

Das Material aktualisiert `blattwerk-pflege` über `/pflege/…` (Ablauf oben in `programm/pflege.go`). Seine Anmeldung gilt nur dort, die der Website dort nicht, und Anfragen von Webseiten lehnt der Server ab.

Verwaltet wird über HTTP: `/gruppen/auf`, `/gruppen/weg`, `/gruppen/liste`, im Internet mit OIDC, auf dem eigenen Rechner nur von dort. Quelltext:
`gruppen/`, Gegenstück in Blattwerk: `src/treff/gruppe/`.
