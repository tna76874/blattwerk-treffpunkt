// Package internet holt Dinge aus dem Internet, an die der Browser allein nicht herankommt, auch durch einen Schul-Proxy.
// Was durchgelassen wird, legt je Aufgabe ein Dienst fest (dienste.go).
package internet

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Grenze für eine Antwort in Byte.
const Grenze = 40_000_000

// Nein ist eine Ablehnung mit Statuscode und einer Meldung für Menschen.
type Nein struct {
	Code int
	Text string
}

func (n Nein) Error() string { return n.Text }

// Weiter holt etwas aus dem Internet. pfad ist DIENST/rechner/pfad, noch kodiert; zurück kommt die Antwort mit ihrer Art.
func (g *Wege) Weiter(ctx context.Context, methode, pfad, frage string, inhalt io.Reader) (*http.Response, string, error) {
	name, rest, _ := strings.Cut(strings.TrimPrefix(pfad, "/"), "/")
	d, da := dienste[name]
	if !da {
		return nil, "", Nein{404, "Diesen Dienst kennt der Treffpunkt nicht. Lade das Programm neu herunter"}
	}
	body, err := io.ReadAll(io.LimitReader(inhalt, 2_000_001))
	if err != nil {
		return nil, "", err
	}
	if len(body) > 2_000_000 {
		return nil, "", Nein{413, "Anfrage zu groß"}
	}
	ziel := "https://" + rest
	if frage != "" {
		ziel += "?" + frage
	}
	for range 4 { // Umleitungen selbst verfolgen und jedes Ziel neu prüfen
		u, err := pruefe(d, methode, ziel)
		if err != nil {
			return nil, "", err
		}
		lauf, halt := context.WithTimeout(ctx, 2*time.Minute)
		n, err := http.NewRequestWithContext(lauf, methode, u.String(), bytes.NewReader(body))
		if err != nil {
			halt()
			return nil, "", Nein{400, "Unlesbare Adresse"}
		}
		n.Header.Set("User-Agent", d.absender)
		n.Header.Set("Accept", "*/*")
		if methode == http.MethodPost {
			n.Header.Set("Content-Type", d.sendet)
		}
		a, err := g.Hole(n)
		if err != nil {
			halt()
			return nil, "", err
		}
		a.Body = mitEnde{a.Body, halt}
		if o := a.Header.Get("Location"); a.StatusCode/100 == 3 && o != "" {
			a.Body.Close()
			v, err := u.Parse(o)
			if err != nil {
				return nil, "", Nein{502, "Unlesbare Umleitung"}
			}
			ziel = v.String()
			continue
		}
		if a.StatusCode != 200 {
			a.Body.Close()
			code := 502
			if a.StatusCode == 401 || a.StatusCode == 403 || a.StatusCode == 404 {
				code = a.StatusCode
			}
			return nil, "", Nein{code, fmt.Sprintf("Der Server antwortet mit %d", a.StatusCode)}
		}
		art, _, _ := mime.ParseMediaType(a.Header.Get("Content-Type"))
		if !slices.Contains(d.antworten, art) {
			a.Body.Close()
			return nil, "", Nein{502, d.falsch}
		}
		return a, art, nil
	}
	return nil, "", Nein{502, "Zu viele Umleitungen"}
}

type mitEnde struct {
	io.ReadCloser
	halt func()
}

func (m mitEnde) Close() error { defer m.halt(); return m.ReadCloser.Close() }
