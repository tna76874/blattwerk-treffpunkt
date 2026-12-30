# Der Server auf dem eigenen Rechner

1. Auf der Blattwerk-Seite **Treffpunkt → Treffpunkt aufmachen → Auf diesem Computer** öffnen, Programm laden, starten. Installiert wird nichts.
2. **Server starten**, Gruppe anlegen, Klasse einladen.

Das Fenster „Blattwerk-Treffpunkt“ zeigt, dass das Programm läuft. Schließt man es, findet sich die Klasse nicht mehr, bis der Server wieder läuft. Verloren geht nichts: Alle Daten liegen in den Browsern der Gruppe, auch die der Lehrkraft. Den Leitungsschlüssel unter **Regeln** sichern.

Das Programm gibt es für Windows und Linux. Mitmachen geht mit jedem Browser, auch auf Mac, Tablet und Handy.

Das Programm ist nicht signiert. Windows: „Weitere Informationen“ → „Trotzdem ausführen“.

## Netz

- Die Klasse muss **UDP 8766** auf diesem Rechner erreichen. Die Firewall fragt beim ersten Mal, private Netze erlauben.
- Trennt das WLAN die Geräte voneinander („Client Isolation“) oder sind Lehrer- und Schülernetz getrennt, muss die Administration diesen einen Port freigeben.
- Port 8765 ist nur vom eigenen Rechner erreichbar. Darüber spricht die Website mit dem Programm. Meldet sich eine Webseite zum ersten Mal, fragt das Programm in seinem eigenen Fenster, ob sie es steuern darf. Sag nur Ja, wenn dort die Adresse deines Blattwerks steht. Das Ja gilt auf Dauer, ein Nein bis zum nächsten Start. Ohne Ja erfährt eine Webseite nichts und kann nichts auslösen. Adressen ohne https nimmt das Programm nur von diesem Rechner selbst an.
- Ändert sich die Adresse des Rechners, trägt die Website sie selbst in der Gruppe ein. Wer gerade nicht verbunden war, gibt die neue Adresse unter **Mein Platz** ein oder bekommt einen neuen Link.

## Weg ins Internet

Für `git clone` sucht das Programm den Weg selbst: Einstellung des Systems, `HTTPS_PROXY`, ein Proxy-Programm auf demselben Rechner (Ports 3128, 8080, 3129, 8888, zum Beispiel bei paedML), `http://wpad/wpad.dat`, dann `proxy` und `firewall` im Schulnetz. Sonst trägt man die Adresse auf der Website ein, das Programm fragt dann einmal in seinem Fenster nach. Name und Passwort für den Proxy bleiben nur im Arbeitsspeicher, nach jedem Start gibt man sie neu ein. Es geht die einfache Anmeldung (Basic).

Die Klasse darf diesen Weg mitbenutzen, wenn die Lehrkraft ihn unter **Regeln** einschaltet und ihre Blattwerk-Seite offen ist.

## Luanti-Server freigeben

Soll eine Gruppe auf einem gewöhnlichen Luanti-Server spielen, trägst du ihn in Blattwerk im Reiter **Luanti** unter „Luanti-Server“ ein. Das geht nur an diesem Rechner. Das Programm fragt in einem eigenen Fenster nach, denn das kann keine Webseite für dich anklicken. Erlaubt sind auch Adressen im eigenen Netz, zum Beispiel `localhost:30000`, wenn der Luanti-Server auf demselben Rechner läuft. Unter Linux braucht das Fenster `zenity` oder `kdialog`, sonst fragt das Programm im Terminal. Was gefiltert wird, steht in [LUANTI.md](LUANTI.md).

## Dateien

| System | Ordner |
|---|---|
| Windows | `%AppData%\blattwerk-treffpunkt\` |
| Linux | `~/.config/blattwerk-treffpunkt/` |

`ausweis.pem` ist der Ausweis des Servers, `gruppen.json` die Liste der offenen Gruppen, ohne Namen und Inhalte, `luanti.json` die freigegebenen Luanti-Server, `webseiten.json` die erlaubten Webseiten. Willst du eine Erlaubnis zurücknehmen, lösch bei geschlossenem Programm ihre Zeile oder die ganze Datei. Geht der Ausweis verloren, gelten die Links zu diesem Server nicht mehr. Zum Umziehen den Ordner bei geschlossenem Programm kopieren.

Eine `treffpunkt.db` aus Version 1 bleibt unangetastet liegen, wird aber nicht mehr benutzt. Räume und Konten daraus lassen sich nicht übernehmen.

## Schalter

| Schalter | Bedeutung |
|---|---|
| `-webseite https://…` | Blattwerk-Seite, die sich beim Start öffnet und das Programm steuern darf, ohne dass es nachfragt. Ohne Angabe öffnet sich keine: Eine feste Adresse ist nicht eingebaut |
| `-ordner PFAD` | anderer Ordner |
| `-udp 8766` | anderer Port für die Klasse |
| `-still` | ohne Fenster und ohne Browser |
