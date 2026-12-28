# Weiterleitung zu einem Luanti-Server

Eine Gruppe kann statt in ihrer eigenen Welt auf einem gewöhnlichen [Luanti](https://www.luanti.org)-Server spielen. Ein Browser kann kein UDP, also reicht der Treffpunkt die Spielpakete weiter:

    Browser  –WebSocket oder WebRTC–  Treffpunkt  –UDP–  Luanti-Server

Im Internet und auf dem eigenen Rechner läuft dasselbe. Nur die Freigabe unterscheidet sich: Im Internet trägt der Betreiber die Server ein ([SERVER.md](SERVER.md#luanti-server)), auf dem eigenen Rechner die Lehrkraft ([PROGRAMM.md](PROGRAMM.md#luanti-server-freigeben)). Quelltext: `luanti/` (Regel und Weiterleitung), `gruppen/luanti.go` (wer darf).

## Wer darf was

- **Der Browser nennt nie eine Adresse**, nur die Kennung eines freigegebenen Servers.
- **Einschalten, Konten zulassen, trennen** kann nur die Leitung. Jede Anweisung trägt die Unterschrift der Gruppe über Server, Zufallszahl, Gruppe, Befehl und Inhalt. Anfangs ist alles aus.
- **Zur Auswahl steht nur, was antwortet.** Der Treffpunkt beginnt eine echte Anmeldung unter einem Zufallsnamen `gast-…` und bricht sie nach der ersten Antwort ab. Sie gilt 20 Sekunden. Im Protokoll des Luanti-Servers stehen diese Versuche.
- **Jede Person hat genau einen Benutzernamen.** Die Leitung sagt dem Treffpunkt, welcher Name zu welcher zufälligen Kennung gehört. Er behält davon nur eine Prüfsumme (HMAC). Wer sich unter einem anderen zugeteilten Namen anmeldet, wird getrennt. Wer selbst einen Namen eintippt, darf ein vorhandenes Konto benutzen, aber keines anlegen.
- **Spielzeiten** (`gruppen/zeiten.go`): Zeitfenster, Minuten am Tag und Aufgaben gegen Spielzeit stehen in der unterschriebenen Festlegung der Leitung. Der Treffpunkt misst selbst, trennt am Ende und lässt bis zur nächsten Spielzeit niemanden hinein, gleich mit welchem Gerät oder Browser. In seiner Datei stehen dafür je Kennung die Sekunden und Aufgaben des laufenden Tages, am nächsten Tag fallen sie weg. Welche Aufgaben es waren, erfährt er nicht. Die Zahl meldet der Browser des Kindes, sie wächst höchstens um eine je 6 Sekunden. Die Belege liegen verschlüsselt für die Leitung in der Gruppe.
- **Konten, die mit `Leitung-` beginnen,** kann nur die Leitung benutzen, egal wem sie zugeteilt sind. Auf einem eigenen Luanti-Server, den nur der Treffpunkt erreicht, darf eine Mod daran Rechte knüpfen. Auf anderen nicht: Dort könnte sich jeder so nennen.
- Die Festlegungen der Leitung stehen in `gruppen.json`, damit sie einen Neustart überstehen: Kennung des Servers, ob eingeschaltet, wer draußen bleibt, und zu jeder zufälligen Kennung die Prüfsumme des Benutzernamens.

## Was der Treffpunkt sieht

Er liest die Spielpakete, sonst könnte er sie nicht filtern: Bewegungen, Gebautes, Fenster des Spiels und den Benutzernamen beim Anmelden. Er schreibt nichts davon auf. Alles andere der Gruppe bleibt Ende zu Ende verschlüsselt, auch der Chat im Spiel und die Kontenliste.

**Passwörter** gehen auf keinem Weg lesbar hinaus. Luanti meldet mit SRP an: Übertragen wird ein Beweis, dass man das Passwort kennt. Beim Registrieren geht ein Prüfwert hinaus, aus dem sich nur schwache Passwörter erraten lassen. Darum sind die erzeugten 28 Zeichen lang. Konten, die ein Betreiber mit `/setpassword` angelegt hat, führt Luanti unter dem „alten Verfahren“. Auch dort läuft SRP, der Browser rechnet nur vorher einen alten Hash aus. Der Hash selbst wird nie übertragen. Klartext und Hash schickte nur das Protokoll vor SRP, diese Pakettypen gibt es nicht mehr, und Unbekanntes wird verworfen.

## Aufbau des Filters

Der Treffpunkt reicht keine UDP-Pakete durch. Er beendet das Transportprotokoll von Luanti auf beiden Seiten: Zum Browser spielt er den Server, zum Server den Browser. Beide Seiten haben eigene Nummern, Bestätigungen und Wiederholungen. Dazwischen gehen nur ganze, zusammengesetzte und geprüfte Nachrichten, und zwar neu verpackt.

- Verbotenes kann nicht in Teilpaketen, in ineinander gesteckten Lagen oder auf einem falschen Kanal durchrutschen. Teilpakete werden erst zusammengesetzt, dann geprüft. Verschachteltes, das Luanti selbst nie schickt, wird verworfen.
- Ein verworfenes zuverlässiges Paket ist trotzdem bestätigt. Die Verbindung läuft also weiter.
- Kontrollpakete, Lücken in der Nummerierung und halbe Nachrichten einer Seite erreichen die andere nie.

## Pakettypen

Eine Sitzung hat drei Zustände: **anmelden** bis `AUTH_ACCEPT`, **laden** bis `CLIENT_READY`, danach **spielen**. Was nicht in den Tabellen steht, wird verworfen. Vom Browser müssen auch Kanal, Zuverlässigkeit und Größe stimmen.

### Vom Browser zum Luanti-Server

| Typ | Wann | Was geschieht | Warum |
|---|---|---|---|
| 0x02 INIT | anmelden | durch, einmal | Der Name muss zugelassen sein |
| 0x50 FIRST_SRP | anmelden | durch, höchstens einmal | Legt ein Konto an, würde später aber das Passwort ändern. Nur, wenn der Server es in HELLO anbietet, die Freigabe es erlaubt, der Name zugeteilt und das Passwort nicht leer ist |
| 0x51, 0x52 SRP A und M | anmelden | durch, je einmal | Anmelden mit Passwort, nur mit einem angebotenen Verfahren |
| 0x11 INIT2, 0x43 CLIENT_READY | laden | durch | Ablauf |
| 0x23 PLAYERPOS, 0x24 und 0x25 Blöcke erhalten, 0x3a Klänge beendet, 0x40 und 0x41 Medien, 0x53 Fenstergröße | laden, spielen | durch | Bewegen und Laden |
| 0x31 Inventar, 0x35 Schaden, 0x37 Gegenstand, 0x38 Wiederbeleben, 0x39 INTERACT | spielen | durch | Spielen |
| 0x3b und 0x3c Eingaben in Fenstern | spielen | durch | Truhen, Schilder, Läden. **Hier kann Text zum Server gelangen** |
| 0x32 CHAT_MESSAGE | spielen | nur `/befehl` der Leitung | Kinder schreiben nie dorthin. Befehle mit „password“ gehen auch für die Leitung nicht, das Passwort stünde lesbar darin |
| 0x17 bis 0x19 MODCHANNEL | nie | verworfen | Nur für Lua im Browser, das ist aus |

### Vom Luanti-Server zum Browser

| Typ | Wann | Was geschieht | Warum |
|---|---|---|---|
| 0x02 HELLO | anmelden | umgeschrieben | Es bleibt das eine Verfahren stehen, das hier gilt |
| 0x60 SRP S und B | anmelden | durch, einmal | Anmelden |
| 0x03 AUTH_ACCEPT | anmelden | umgeschrieben | Verfahren zum Ändern des Passworts entfernt |
| 0x04, 0x05 SUDO_MODE | nie | verworfen | Weg zum Ändern des Passworts |
| 0x0A, 0x35 ACCESS_DENIED | immer | umgeschrieben | Text gekürzt und gesäubert, keine Aufforderung zum Wiederkommen |
| 0x2A CSM_RESTRICTION_FLAGS | danach | umgeschrieben | Lua im Browser ganz gesperrt |
| 0x3c ANNOUNCE_MEDIA | danach | umgeschrieben | Adresse des Medienservers geleert, Medien kommen über UDP |
| 0x42, 0x44, 0x61 Formspecs | danach | umgeschrieben | `button_url` wird ein gewöhnlicher Knopf, Verweise in `hypertext` verlieren die Adresse |
| 0x2F CHAT_MESSAGE | danach | verworfen, außer Antworten an die Leitung | Fremder Chat bleibt unsichtbar. Bis 5 Sekunden nach einem Befehl sieht die Leitung Systemtexte, nie Nachrichten anderer Spielender |
| 0x56 UPDATE_PLAYER_LIST | nie | verworfen | Namen fremder Spielender, der Client braucht sie nur zum Vervollständigen im Chat |
| 0x57, 0x58 MODCHANNEL | nie | verworfen | Wie oben |
| 0x20 bis 0x22 Blöcke, 0x59 Metadaten | danach | durch | Welt |
| 0x3a, 0x3d Definitionen, 0x38 und 0x2C Medien | danach | durch | Blöcke, Texturen, Modelle und Klänge der Mods |
| 0x3f, 0x40, 0x55 Klänge, 0x46, 0x47, 0x53, 0x64 Partikel | danach | durch | Darstellung |
| 0x31, 0x32 Objekte, 0x27, 0x43 Inventare, 0x33, 0x4e Leben und Luft, 0x37 alter Todesbildschirm, 0x34, 0x5d, 0x2B, 0x45 Bewegen, 0x41 Rechte | danach | durch | Spielen |
| 0x29, 0x36, 0x48 bis 0x4d, 0x4f bis 0x52, 0x54, 0x5a bis 0x5c, 0x62, 0x63 | danach | durch | Tageszeit, Kamera, Anzeigen, Himmel, Licht, Karte |

„danach“ heißt laden und spielen.

Wird der Chat verworfen, fehlt zum Spielen nichts: Ablehnungen beim Anmelden, Fenster, Anzeigen und Todesbildschirm haben eigene Pakettypen. Mods, die Hinweise nur in den Chat schreiben, bleiben allerdings stumm.

**Doppelter Boden im Browser:** Formspecs an einzelnen Blöcken stehen gepackt in den Blockdaten, dort sieht der Treffpunkt nicht hinein. Deshalb öffnet das Programm im Browser grundsätzlich keine Adressen. Auch der Passwortknopf, der Weg zum Ändern und Lua fehlen dort. Dagegen, dass jemand sein eigenes Programm verändert, hilft das nicht. Er öffnet damit aber nur bei sich selbst eine Seite.

## Grenzen

| | |
|---|---|
| Vom Browser | 2000 Pakete und 300 KB je Sekunde, kurz bis 4000 und 2 MB |
| An den Luanti-Server | 150 Nachrichten je Sekunde, kurz bis 500, je höchstens 1 MiB |
| Vom Luanti-Server | 4 MB je Sekunde, kurz bis 12 MB, je Nachricht höchstens 24 MiB |
| Warteschlange | 4 MB zum Browser, 512 KB zum Server, 8 angefangene Nachrichten je Kanal für höchstens 30 Sekunden |
| Zeit | erstes Wort in 10 Sekunden, Anmelden in 60, Ende nach 30 Sekunden Stille und nach 6 Stunden |
| Sitzungen | eine je Person (die neueste zählt), 60 je Gruppe, 600 insgesamt, 12 Anläufe je Person und Minute |
| Nachsehen, wer antwortet | 3 Sekunden, 8 zugleich, höchstens 50 freigegebene Server |

Jede Sitzung hat einen eigenen UDP-Anschluss, fest verbunden mit der freigegebenen Adresse. Antworten von anderswo nimmt das Betriebssystem gar nicht an. Nachgeschlagen werden nur freigegebene Namen. Zeigt einer auf den eigenen Rechner oder ein privates Netz, geht nichts hinaus, außer der Eintrag erlaubt es mit `intern`. Als Verteiler für fremde UDP-Pakete taugt der Treffpunkt nicht: Der Inhalt muss gültiges Luanti sein, und das Ziel steht fest.

## Was offen bleibt

- **Alle kommen von einer Adresse**, der des Treffpunkts. Sperrt der Luanti-Server sie oder begrenzt er Konten je Adresse, trifft es alle. Der Betreiber dort sollte Bescheid wissen.
- **Text im Spiel:** Schilder, Bücher und Namensschilder über Figuren zeigen, was andere dort schreiben. Umgekehrt können Kinder in Eingabefelder schreiben. Sperren lässt sich das mit `sperre-hinaus=0x3b+0x3c`, dann gehen aber auch Truhen mit Knöpfen, Läden und Schilder nicht mehr.
- **Antworten auf Befehle** lassen sich nicht sicher von anderem Systemtext trennen, der in diesen 5 Sekunden kommt.
- **Inhalte des fremden Servers** prüft niemand. Bilder und Modelle liest das Programm im Browser. Es läuft dort abgeschottet, aber ein bösartiger Server könnte es zum Absturz bringen. Freigeben heißt vertrauen.
- **Benutzernamen** sieht der Luanti-Server. Stehen in einer Kontenliste echte Namen, kennt er sie. Selbst erzeugte Namen verraten nichts.

## Prüfen

`go test ./luanti ./gruppen` spielt auch bösartige Browser und bösartige Luanti-Server durch. Dazu gibt es `go test ./luanti -fuzz FuzzStrang` und die übrigen Fuzz-Tests. Mit einem laufenden Server auf dem eigenen Rechner: `LUANTI_ECHT='echt | Echt | 127.0.0.1:30000 | intern' go test ./luanti -run TestEcht -v`.

## Was eine Mod auf dem Luanti-Server später könnte

Zurzeit braucht der Server keine. Mit einer eigenen Mod gingen auch dort: alle anhalten, holen, Nachrichten auf den Bildschirm, Bauen verbieten, eigene Anzeigenamen, sauber getrennte Antworten auf Befehle, Zurücknehmen von Zerstörtem und eine Anmeldung ganz ohne Passwort.
