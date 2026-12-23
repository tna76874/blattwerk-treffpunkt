# Treffpunkt auf dem eigenen Rechner

1. Auf der Blattwerk-Seite **Treffpunkt → Treffpunkt aufmachen** öffnen, Programm laden, starten. Installiert wird nichts.
2. Beim ersten Mal ein Passwort für die Datenbank ausdenken. Es wird nirgends gespeichert. Ohne es sind Räume und Konten verloren.
3. Raum anlegen und die Klasse einladen.

Das Fenster „Blattwerk-Treffpunkt“ zeigt, dass das Programm läuft. Schließt man es, sind alle getrennt. Konten und Stände bleiben in der Datenbank und sind beim nächsten Start wieder da.

Das Programm ist nicht signiert. Windows: „Weitere Informationen“ → „Trotzdem ausführen“. Mac: Systemeinstellungen → Datenschutz & Sicherheit → „Dennoch öffnen“.

## Netz

- Die Klasse muss **UDP 8766** auf diesem Rechner erreichen. Die Firewall fragt beim ersten Mal, private Netze erlauben.
- Trennt das WLAN die Geräte voneinander („Client Isolation“) oder sind Lehrer- und Schülernetz getrennt, muss die Administration diesen einen Port freigeben.
- Port 8765 ist nur vom eigenen Rechner erreichbar. Darüber spricht die Website mit dem Programm.
- Ändert sich die Adresse des Rechners, braucht es einen neuen Link. Konten bleiben.

## Weg ins Internet

Für `git clone` sucht das Programm den Weg selbst: Einstellung des Systems, `HTTPS_PROXY`, ein Proxy-Programm auf demselben Rechner (Ports 3128, 8080, 3129, 8888, zum Beispiel bei paedML), `http://wpad/wpad.dat`, dann `proxy` und `firewall` im Schulnetz. Sonst trägt man die Adresse auf der Website ein. Name und Passwort für den Proxy bleiben nur im Arbeitsspeicher, nach jedem Start gibt man sie neu ein. Es geht die einfache Anmeldung (Basic).

## Datenbank

| System | Ort |
|---|---|
| Windows | `%AppData%\blattwerk-treffpunkt\treffpunkt.db` |
| Mac | `~/Library/Application Support/blattwerk-treffpunkt/treffpunkt.db` |
| Linux | `~/.config/blattwerk-treffpunkt/treffpunkt.db` |

Zum Sichern oder Umziehen die Datei bei geschlossenem Programm kopieren.

## Schalter

| Schalter | Bedeutung |
|---|---|
| `-webseite https://…` | andere Blattwerk-Seite erlauben |
| `-ordner PFAD` | Ort der Datenbank |
| `-udp 8766` | anderer Port für die Klasse |
| `-still` | ohne Fenster und ohne Browser |
