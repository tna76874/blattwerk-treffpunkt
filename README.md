# Blattwerk-Treffpunkt

Verbindet eine Klasse auf [Blattwerk](https://github.com/tna76874/blattwerk): zusammen üben, Duelle, Chat, Netzwerk-Versuche. Eine Person macht den Treffpunkt auf, alle anderen brauchen nur den Browser.

| | Programm auf dem eigenen Rechner | Server |
|---|---|---|
| erreichbar | im selben Netz | aus dem Internet |
| Räume öffnen | wer am Rechner sitzt, mit dem Passwort der Datenbank | Lehrkräfte mit OIDC-Anmeldung |
| Klasse kommt herein | Link, QR-Code oder Adresse und PIN | dasselbe |
| Anleitung | [docs/PROGRAMM.md](docs/PROGRAMM.md) | [docs/SERVER.md](docs/SERVER.md), mit [Beispiel für Traefik](docs/traefik/docker-compose.yml) |

Eingestellt und verwaltet wird beides auf der Blattwerk-Seite unter **Treffpunkt**. Jede Schule kann die Seite und den Server selbst betreiben.

## Aufbau

| Ordner | Inhalt |
|---|---|
| `kern/` | Räume, Konten, Nachrichten, Runden, verschlüsselte Datenbank, Einwahl mit PIN. Gleich für beide |
| `direkt/` | WebRTC-Verbindung von Browsern im selben Netz |
| `internet/` | Weg ins Internet, zum Beispiel für `git clone`, auch durch den Proxy der Schule |
| `web/` | HTTP-Schnittstelle der Verwaltung |
| `programm/host/`, `programm/server/` | die beiden Programme |

## Sicherheit

- Der Browser verschlüsselt Arbeitsstände und Nachrichten, bevor sie den Rechner verlassen. Der Treffpunkt kennt weder Inhalte noch Passwörter und kann keine zurücksetzen.
- Die Datenbank ist zusätzlich verschlüsselt (Argon2id, XChaCha20-Poly1305), auch die Namen der Einträge.
- Die PIN geht nie über die Leitung (PAKE über ristretto255). Je Verbindung ist ein Versuch möglich, nach mehreren falschen ist Pause.
- Lesbar sind für den Treffpunkt: Namen, Zeiten, Adressen, wer wem schreibt, welche Seite offen ist, Punkte.

Eine unabhängige Prüfung der Verschlüsselung gab es nicht.

## Bauen und testen

```sh
go test ./...
sh bauen.sh        # Programme für Windows, Mac und Linux nach dist/
docker build -t blattwerk-treffpunkt .
```

Jeder Push auf `main` testet auf Windows, Mac und Linux, legt die Programme als Release ab (von dort lädt die Website sie) und veröffentlicht den Container.

## Lizenz

[AGPL 3.0 oder später](LICENSE)
