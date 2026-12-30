# Blattwerk-Treffpunkt

Der Server zu den Gruppen in [Blattwerk](https://github.com/tna76874/blattwerk): zusammen üben, Duelle, Chat, Pinnwand, Netzwerk-Versuche. Er bringt nur die Browser einer Gruppe zusammen. Alle Daten liegen verschlüsselt bei der Gruppe selbst, jedes Gerät gleicht sich mit den anderen ab. Der Server kennt weder Namen noch Inhalte.

Es gibt **einen** Server. Er läuft auf dem Rechner einer Lehrkraft im Schulnetz genauso wie öffentlich im Internet, und eine Gruppe darf mehrere zugleich benutzen. Verschieden ist nur, wer Gruppen öffnen darf und wie die Browser ihn erreichen:

| | auf dem eigenen Rechner | im Internet |
|---|---|---|
| Gruppen öffnen | wer am Rechner sitzt | Lehrkräfte mit OIDC-Anmeldung |
| Verbindung | WebRTC, gesichert mit dem Fingerabdruck des Servers | WebSocket über TLS |
| Anleitung | [docs/PROGRAMM.md](docs/PROGRAMM.md) | [docs/SERVER.md](docs/SERVER.md), mit [Beispiel für Traefik](docs/traefik/docker-compose.yml) |

Eingestellt und verwaltet wird alles auf der Blattwerk-Seite unter **Treffpunkt**. Verschlüsselung, Grenzen und Protokoll: [docs/TECHNIK.md](docs/TECHNIK.md).

## Aufbau

| Ordner | Inhalt |
|---|---|
| `gruppen/` | der Server: Gruppen öffnen, Pakete weiterreichen, Einwahl mit PIN, löschen |
| `direkt/` | WebRTC-Verbindung von Browsern im selben Netz |
| `internet/` | Weg ins Internet für `git clone`, auch durch den Proxy der Schule. Nur auf dem eigenen Rechner |
| `sammlung/` | liest die Materialsammlung `material.json`, für Server und Pflegeprogramm |
| `pflege/` | das kleine Programm `blattwerk-pflege`: überträgt neues Material auf den Server, siehe [docs/SERVER.md](docs/SERVER.md#material-im-betrieb-aktualisieren) |
| `programm/` | das Programm: Mit `TREFF_DOMAIN` startet es öffentlich (`oeffentlich.go`), sonst mit Fenster auf dem eigenen Rechner (`lokal.go`) |

## Bauen und testen

```sh
go test ./...
sh bauen.sh        # Programme für Windows und Linux nach dist/, auch blattwerk-pflege
docker build -t blattwerk-treffpunkt .
```

Jeder Push auf `main` testet auf Windows und Linux, legt die Programme als Release ab (von dort lädt die Website sie) und veröffentlicht den Container.

## Lizenz

[AGPL 3.0 oder später](LICENSE)
