# Der Server im Internet

Dasselbe Programm wie auf dem eigenen Rechner, nur öffentlich erreichbar. Er vermittelt zwischen den Browsern und kennt weder Namen noch
Inhalte, siehe [TECHNIK.md](TECHNIK.md). Gruppen öffnen nur Lehrkräfte, die sich mit OIDC anmelden. Die Klasse braucht kein Konto.

## Zusammen mit Blattwerk

Wer Website und Treffpunkt auf demselben Server betreibt, nimmt das fertige Beispiel im Blattwerk-Repo:
[docs/compose](https://github.com/tna76874/blattwerk/tree/main/docs/compose), Anleitung in
[DOCKER.md](https://github.com/tna76874/blattwerk/blob/main/docs/DOCKER.md#mit-treffpunkt-und-arbeitsblättern). Es verknüpft beide, mit Caddy oder
hinter Traefik. Was hier folgt, ist nur der Treffpunkt allein.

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
| `TREFF_ORDNER` | Ordner für `gruppen.json` und das übertragene Material |
| `TREFF_AUFSICHT` | Wer im Notfall jede Gruppe löschen darf, einzelne Adressen mit Komma getrennt. Der Anmeldedienst muss die Adresse als geprüft melden (`email_verified`) |
| `TREFF_MATERIAL_SCHLUESSEL` | Schlüssel zum verschlüsselten Material-Repo, beginnt mit `bwm1_`, siehe unten. Damit braucht es weder `TREFF_MATERIAL` noch `TREFF_PFLEGE` |
| `TREFF_MATERIAL_QUELLE` | Adresse des Material-Repos, nur für ein eigenes. Voreinstellung ist [blattwerk-material](https://github.com/tna76874/blattwerk-material) |
| `TREFF_MATERIAL` | Pfad zur Materialsammlung `material.json`, siehe unten. Fehlt er, gibt es kein Material |
| `TREFF_MATERIAL_FUER` | Wer ihn bekommt, Schreibweise wie `TREFF_LEITUNG`. Fehlt die Liste, gilt `TREFF_LEITUNG`. `*` ist hier nicht erlaubt |
| `TREFF_PFLEGE` | Wer das Material über das Netz aktualisieren darf, einzelne Adressen mit Komma getrennt, siehe unten. Der Anmeldedienst muss sie als geprüft melden (`email_verified`). Fehlt sie, ist das ausgeschaltet |
| `TREFF_LUANTI` | Luanti-Server, auf denen Gruppen spielen dürfen, siehe unten. Fehlt er, geht das nicht |

Jede Variable gibt es auch mit `_DATEI` am Ende, dann steht dort der Pfad zu einer Datei mit dem Wert (Docker Secrets).

`TREFF_LAUSCHE` nur hinter einem Reverse-Proxy benutzen und den Port nicht nach außen freigeben: Der Server glaubt dann der
Adresse in `X-Forwarded-For`.

Den Namen (`TREFF_DOMAIN`) nicht ändern, solange Gruppen ihn benutzen: Er steht in jeder Unterschrift, alle Einladungen dorthin würden
ungültig.

## Arbeitsblätter für Lehrkräfte

Der Server kann den ganzen Bestand ausgeben: Arbeitsblätter, Lösungen, Lösungscodes, Sammelbände und Arbeitshefte. Angemeldete Lehrkräfte
sehen sie auf der Blattwerk-Seite direkt bei Fach und Lektion, einzeln oder als ZIP zum Herunterladen. Die Blätter liegen nur hier.
Den Anmeldeknopf bekommt Blattwerk mit `BLATTWERK_TREFFPUNKT=treff.example.org` (Docker-Image).

### Mit einem Schlüssel aus dem Material-Repo (empfohlen)

Das Material liegt verschlüsselt im öffentlichen Repo [blattwerk-material](https://github.com/tna76874/blattwerk-material). Wer Blattwerk
herausgibt, stellt für deine Schule einen Schlüssel aus. Den trägst du ein, mehr ist nicht zu tun:

```sh
TREFF_MATERIAL_SCHLUESSEL=bwm1_…                       # in der .env, danach: docker compose up -d
```

Im Protokoll steht dann „Material, Stand … ausgestellt für …“.

- **Nur der Server kennt den Schlüssel.** Er holt die Dateien, entschlüsselt sie und schickt sie angemeldeten Lehrkräften. Weder Schlüssel
  noch Adressen im Repo kommen in einer Antwort vor. Wie immer bestimmt `TREFF_MATERIAL_FUER`, wer etwas bekommt.
- **Geladen wird bei Bedarf.** Beim Start kommt nur das Verzeichnis. Jede Datei holt der Server, wenn sie zum ersten Mal jemand öffnet, und
  hebt sie verschlüsselt in `/daten/materialrepo/` auf. Was es in keinem Stand mehr gibt, löscht er.
- **Passend zur Website.** Die Website nennt den Commit, aus dem sie gebaut ist. Der Server gibt das Material heraus, das dazu gehört. Kennt er
  den Commit nicht, gilt der neueste Stand. Alle zehn Minuten sieht er nach, ob es einen neuen gibt, ohne Neustart.
- **In jedem PDF steht, für wen der Schlüssel ausgestellt ist**, dazu Name der angemeldeten Lehrkraft, Datum und Uhrzeit des Ladens
  (Dokumenteigenschaften, Thema und Stichwörter, nicht auf der Seite). Wer ein PDF weitergibt, gibt diese Angaben mit.
- **Ohne Netz** läuft er mit dem weiter, was er schon hat. Er braucht ausgehend nur `https://raw.githubusercontent.com`.
- **Gesperrt** ist ein Schlüssel, sobald sein Schein aus dem Repo verschwindet. Dann gibt der Server kein Material mehr heraus.

Den Schlüssel wie ein Passwort behandeln, am besten als Docker Secret mit `TREFF_MATERIAL_SCHLUESSEL_DATEI`.

### Mit einer eigenen Datei

1. Im privaten Repo `blattwerk-inhalt` die Sammlung schreiben: `python3 werkzeuge/material/sammeln.py`. Es entsteht `material.json`, eine
   einzige Datei mit allen PDFs, Lösungscodes und Quizrunden. Der Server benutzt sie so, wie sie ist.
2. Datei auf den Server legen und in der `docker-compose.yml` die Zeilen zu `TREFF_MATERIAL` und `material.json` einschalten. Der Benutzer im
   Container (Nummer 65532) muss sie lesen dürfen, zum Beispiel mit `chown 65532 material.json` und `chmod 400 material.json`.
3. `docker compose up -d`. Beim Start liest der Server die Datei einmal durch, das dauert einige Sekunden. Eine neue Fassung
   wirkt nach `docker compose restart`. Alle melden sich danach neu an. Ohne Neustart und ohne Kopieren geht es so:

### Material im Betrieb aktualisieren

Das kleine Programm `blattwerk-pflege` überträgt eine neue `material.json`, aber nur die PDFs, die auf dem Server fehlen. Es liegt bei den
[Programmen zum Herunterladen](https://github.com/tna76874/blattwerk-treffpunkt/releases/tag/aktuell) für Windows und Linux.

Einmal einrichten: in der `.env` `TREFF_PFLEGE=name@schule.de` setzen und `docker compose up -d`. `TREFF_MATERIAL` braucht man dann nicht mehr,
das Material darf auch ganz über diesen Weg kommen.

```sh
python3 werkzeuge/material/sammeln.py                  # im Repo blattwerk-inhalt
./blattwerk-pflege treff.example.org
```

Es vergleicht die `material.json` dieses Projekts mit dem Server. Es findet sie von selbst, wenn man es in `blattwerk-inhalt` oder einem Ordner
daneben oder darüber startet. Eine andere Datei gibt man als zweite Angabe mit.

1. Der Browser öffnet sich, du meldest dich mit deinem Konto an.
2. Der Server schreibt einen **Einmalschlüssel** in sein Protokoll. Du liest ihn dort ab (`docker compose logs --tail 20 treffpunkt`) und tippst
   ihn ein. Vergleiche die Vorgangsnummer: Steht im Protokoll eine andere, ist es nicht deine Anfrage.
3. Das Programm zeigt, was neu ist, was sich ändert und was wegfällt, und fragt nach. Achtung bei `sammeln.py --nur …`: Alles, was in der
   Datei fehlt, fällt auf dem Server weg.
4. Es überträgt. Was angekommen und geprüft ist, gilt nach wenigen Sekunden, ohne Neustart und ohne neue Anmeldung. Weggefallenes
   verschwindet erst, wenn alles da ist. Zehn Minuten später löscht der Server die ersetzten und weggefallenen PDFs auch von der Platte.

Der Schlüssel gilt zehn Minuten, einmal und nur für die Anmeldung, die ihn angefragt hat. Nach fünf falschen Eingaben ist er ungültig. Für jeden
Durchlauf braucht es Anmeldung und Schlüssel neu. Kurze Störungen überbrückt das Programm selbst. Bricht es ganz ab, startest du es noch
einmal, und es geht dort weiter, wo es aufgehört hat. Das darf man beliebig oft wiederholen: Am Ende steht genau die neue Sammlung da.

Das übertragene Material liegt in `/daten/material/`. Beim ersten Mal übernimmt der Server aus `TREFF_MATERIAL`, was gleich geblieben ist. Er
braucht dafür so viel Platz, wie alle PDFs zusammen haben, während einer Aktualisierung dazu das, was sich ändert. Gibt es beides, gilt beim Start die jüngere
Sammlung. Begrenzt der Reverse-Proxy die Größe einer Anfrage (nginx: `client_max_body_size`), muss das größte PDF hindurchpassen.

### Was die Datei bestimmt

Die Datei bestimmt, was Lehrkräfte auf der Website sehen: Arten, Namen und Reihenfolge stehen darin, neue erscheinen von selbst. Jeder
Browser lädt ein PDF nur einmal je Person und hebt es verschlüsselt auf. Auch ohne Material-Repo trägt der Server Name und Zeit in die
Dokumenteigenschaften ein. Die Zeit ist die, zu der das PDF vom Server kam, nicht die eines späteren Druckens aus dem Browservorrat. Den Schlüssel dazu gibt es nur nach der Anmeldung, er liegt in
`/daten/material.schluessel`. Löscht man ihn, laden alle neu.

Zu Blättern und Lerneinheiten kann die Sammlung Quizrunden für [Drehmoment](https://tna76874.github.io/drehmoment/) enthalten (`quizze`). Der
Katalog nennt nur Runde und Titel, den Inhalt gibt es einzeln über `/material/quiz?id=…`, wie alles hier nur nach der Anmeldung. Ältere Sammlungen
ohne Quizze gelten weiter. Zum Übertragen braucht es Server und `blattwerk-pflege` ab dieser Fassung, ältere übergehen die Quizze.

Mit den Codes öffnen Lehrkräfte auf der Website Lösungen, ohne etwas einzutippen.

**In der Sammlung stehen alle Lösungen und Codes im Klartext**, auch in `/daten/material/`. Sie gehört nie in ein öffentliches Repo, ein Image oder einen Ordner, den ein
Webserver ausliefert. Haben auch Lernende Adressen unter `@schule.de`, dann in `TREFF_MATERIAL_FUER` die Lehrkräfte einzeln eintragen.

## Luanti-Server

Gruppen können statt in ihrer eigenen Welt auf einem gewöhnlichen Luanti-Server spielen. Der Treffpunkt leitet dorthin weiter, aber nur zu Servern, die du hier freigibst. Ein Eintrag je Zeile oder durch `;` getrennt, `#` beginnt eine Bemerkung:

```yaml
      TREFF_LUANTI: |
        bau | Bauserver der Schule | luanti.example.org:30000
        kurs | Kursserver | luanti.example.org:30001 | ohne-registrierung
        haus | Im selben Netz | luanti:30000 | intern
```

Das sind: Kennung (kleine Buchstaben, Ziffern, Striche), Name für die Lehrkraft, Adresse (ohne Port gilt 30000) und auf Wunsch, mit Komma getrennt:

| Zusatz | Wirkung |
|---|---|
| `ohne-registrierung` | Niemand legt dort ein Konto an, auch wenn der Luanti-Server es anbietet |
| `intern` | Die Adresse darf im eigenen Netz oder auf demselben Rechner liegen. Ohne den Zusatz geht dorthin nichts hinaus, auch wenn sich der Namenseintrag ändert |
| `sperre-hinaus=0x3b+0x3c` | sperrt zusätzliche Pakettypen vom Browser, hier Eingaben in Fenstern |
| `sperre-herein=0x2c` | dasselbe für Pakete des Luanti-Servers |

**Eigener Luanti-Server:** Ein fertiges Beispiel, in dem ihn nur der Treffpunkt erreicht und alle ohne Passwort hineinkommen, liegt bei Blattwerk in [`docs/compose`](https://github.com/tna76874/blattwerk/blob/main/docs/DOCKER.md#mit-eigenem-luanti-server).

Die Regel lässt sich so nur verschärfen. Ein Tippfehler oder ein Typ, ohne den keine Anmeldung geht, beendet den Start mit einer Meldung. Alle Pakettypen und Grenzen stehen in [LUANTI.md](LUANTI.md).

- **Netz:** Der Container braucht ausgehendes UDP zu diesen Adressen und Namensauflösung. Von außen muss dafür nichts geöffnet werden.
- **Last:** Beim ersten Beitreten lädt jede Person alle Medien des Luanti-Servers durch den Treffpunkt, bei großen Spielen 50 MB und mehr. Danach liegen sie im Browser. Beim Spielen sind es wenige KB je Sekunde.
- **Beim Luanti-Server** kommen alle von der Adresse des Treffpunkts. Ein Limit für Konten je Adresse muss dort aus sein. Ein Medienserver (`remote_media`) stört nicht, wird aber nicht benutzt.
- **Freigeben heißt vertrauen:** Bilder, Modelle und Texte des Luanti-Servers sehen die Kinder ungeprüft.

## Sichern

Wichtig ist nur `/daten/gruppen.json`. Darin stehen Kennungen und öffentliche Schlüssel der Gruppen. Geht sie verloren, öffnet die
Lehrkraft ihre Gruppen neu, die Daten liegen ohnehin bei der Klasse. Nur die Liste der gelöschten Gruppen wäre weg.

Von Version 1 bleibt `treffpunkt.db` unbenutzt liegen. Räume und Konten daraus lassen sich nicht übernehmen, `TREFF_SCHLUESSEL`,
`TREFF_NUR_RELAY` und `TREFF_INTERNET` haben keine Wirkung mehr.

## Datenschutz

Auf dem Server liegen keine Namen und keine Inhalte der Gruppen. Er verarbeitet IP-Adressen und zufällige Kennungen der gerade Verbundenen, Größe und
Zeitpunkt der Pakete, alles nur im Arbeitsspeicher. Spielt eine Gruppe auf einem Luanti-Server, liest er deren Spielpakete und die Benutzernamen dort, um sie zu filtern. Gespeichert werden davon nur Prüfsummen der Benutzernamen. Die Daten der Klasse liegen verschlüsselt auf den Geräten aller Mitglieder. Vor dem
Einsatz mit Schulleitung und Datenschutzbeauftragten klären.
