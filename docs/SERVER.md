# Der Server im Internet

Dasselbe Programm wie auf dem eigenen Rechner, nur öffentlich erreichbar. Er vermittelt zwischen den Browsern und kennt weder Namen noch
Inhalte, siehe [TECHNIK.md](TECHNIK.md). Gruppen öffnen nur Lehrkräfte, die sich mit OIDC anmelden. Die Klasse braucht kein Konto.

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
| `TREFF_LEITUNG` | Wer Gruppen öffnen darf: `name@schule.de`, `@schule.de` oder `*` |
| `TREFF_OIDC_AUSSTELLER`, `TREFF_OIDC_ID`, `TREFF_OIDC_GEHEIM` | Anmeldedienst. Ohne Geheimnis läuft der Client nur mit PKCE |
| `TREFF_LAUSCHE` | Anschluss hinter einem Reverse-Proxy, z. B. `:8080`. Fehlt er, holt der Server selbst ein Zertifikat von Let's Encrypt und braucht Port 80 und 443 |
| `TREFF_ORDNER` | Ordner für `gruppen.json` |
| `TREFF_AUFSICHT` | Wer im Notfall jede Gruppe löschen darf, einzelne Adressen mit Komma getrennt. Der Anmeldedienst muss die Adresse als geprüft melden (`email_verified`) |

Jede Variable gibt es auch mit `_DATEI` am Ende, dann steht dort der Pfad zu einer Datei mit dem Wert (Docker Secrets).

`TREFF_LAUSCHE` nur hinter einem Reverse-Proxy benutzen und den Port nicht nach außen freigeben: Der Server glaubt dann der
Adresse in `X-Forwarded-For`.

Den Namen (`TREFF_DOMAIN`) nicht ändern, solange Gruppen ihn benutzen: Er steht in jeder Unterschrift, alle Einladungen dorthin würden
ungültig.

## Sichern

Es gibt nur eine Datei, `/daten/gruppen.json`. Darin stehen Kennungen und öffentliche Schlüssel der Gruppen. Geht sie verloren, öffnet die
Lehrkraft ihre Gruppen neu, die Daten liegen ohnehin bei der Klasse. Nur die Liste der gelöschten Gruppen wäre weg.

Von Version 1 bleibt `treffpunkt.db` unbenutzt liegen. Räume und Konten daraus lassen sich nicht übernehmen, `TREFF_SCHLUESSEL`,
`TREFF_NUR_RELAY` und `TREFF_INTERNET` haben keine Wirkung mehr.

## Datenschutz

Auf dem Server liegen keine Namen und keine Inhalte. Er verarbeitet IP-Adressen und zufällige Kennungen der gerade Verbundenen, Größe und
Zeitpunkt der Pakete, alles nur im Arbeitsspeicher. Die Daten der Klasse liegen verschlüsselt auf den Geräten aller Mitglieder. Vor dem
Einsatz mit Schulleitung und Datenschutzbeauftragten klären.
