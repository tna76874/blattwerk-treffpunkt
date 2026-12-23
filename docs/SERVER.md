# Treffpunkt als Server

Der Server macht dasselbe wie das Programm auf dem eigenen Rechner, nur ist er aus dem Internet erreichbar. Räume öffnen
nur Lehrkräfte, die sich mit OIDC anmelden. Die Klasse wählt sich mit Einladungslink oder mit Adresse, Raumname und PIN ein
und legt im Raum eigene Konten an. Verwaltet wird alles auf der Blattwerk-Seite unter „Treffpunkt“.

## Hinter Traefik

`docs/traefik/` enthält eine fertige `docker-compose.yml`.

```sh
cd docs/traefik
cp .env.beispiel .env     # ausfüllen
docker compose up -d
docker compose logs -f
```

Entrypoints (`web`, `web-secure`), Certresolver (`default`) und das Netz (`traefik_default_network`) sind Voreinstellungen,
in der `.env` lassen sie sich ändern. Traefik muss `X-Forwarded-For` selbst setzen, das ist sein Normalfall.

## Beim Anmeldedienst (Keycloak, Authentik, Nextcloud, IServ …)

- Neuer Client, Typ OpenID Connect, Ablauf „Authorization Code“ mit PKCE
- Rückkehradresse: `https://TREFF_HOST/rueckkehr`
- Scopes: `openid profile email`. Die E-Mail-Adresse entscheidet, wer leiten darf. Meldet der Dienst sie als ungeprüft, gilt sie nicht.

## Einstellungen

| Variable | Bedeutung |
|---|---|
| `TREFF_DOMAIN` | Name des Servers, z. B. `treff.example.org` |
| `TREFF_WEBSEITEN` | Adressen der Blattwerk-Seiten, die ihn benutzen dürfen, mit Komma getrennt |
| `TREFF_LEITUNG` | Wer Räume öffnen darf: `name@schule.de`, `@schule.de` oder `*` |
| `TREFF_SCHLUESSEL` | Schlüssel der Datenbank, mindestens 32 Zeichen: `openssl rand -base64 33` |
| `TREFF_OIDC_AUSSTELLER`, `TREFF_OIDC_ID`, `TREFF_OIDC_GEHEIM` | Anmeldedienst. Ohne Geheimnis läuft der Client nur mit PKCE |
| `TREFF_LAUSCHE` | Anschluss hinter einem Reverse-Proxy, z. B. `:8080`. Fehlt er, holt der Server selbst ein Zertifikat von Let's Encrypt und braucht Port 80 und 443 |
| `TREFF_ORDNER` | Ordner der Datenbank |
| `TREFF_INTERNET` | `ja`: Räume dürfen git-Projekte über den Server laden, wenn die Leitung es einschaltet |

Jede Variable gibt es auch mit `_DATEI` am Ende, dann steht dort der Pfad zu einer Datei mit dem Wert (Docker Secrets).

`TREFF_LAUSCHE` nur hinter einem Reverse-Proxy benutzen und den Port nicht nach außen freigeben: Der Server glaubt dann der
Adresse in `X-Forwarded-For`.

## Sichern

Alles liegt in `/daten/treffpunkt.db`, verschlüsselt. Zum Wiederherstellen braucht man die Datei **und** `TREFF_SCHLUESSEL`.
Den Schlüssel deshalb getrennt von der Sicherung aufbewahren.

## Datenschutz

Auf dem Server liegen Daten von Schülerinnen und Schülern: Nutzernamen, von der Lehrkraft eingetragene Namen, Zeiten,
IP-Adressen der gerade Verbundenen (nur im Arbeitsspeicher), wer wem wann schreibt und die Punkte aus den Runden. Inhalte
und Arbeitsstände sind verschlüsselt und für den Server nicht lesbar. Vor dem Einsatz mit einer Klasse mit Schulleitung und
Datenschutzbeauftragten klären.
