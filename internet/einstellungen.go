package internet

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Die Einstellungsseite der Website spricht mit der Adresse „/“: GET liefert den Zustand, POST ändert etwas.

type Zustand struct {
	Dienste    []string `json:"dienste"`
	Art        string   `json:"art"`       // auto, direkt oder hand
	Adresse    string   `json:"adresse"`   // Proxy von Hand
	Proxy      string   `json:"proxy"`     // gerade benutzter Proxy, leer heißt direkt
	Anmeldung  string   `json:"anmeldung"` // dieser Proxy wartet auf Name und Passwort
	Falsch     bool     `json:"falsch"`    // die letzte Anmeldung wurde abgelehnt
	Angemeldet bool     `json:"angemeldet"`
	Gefunden   bool     `json:"gefunden"` // Proxy selbst gesucht
	Gesperrt   bool     `json:"gesperrt"` // kein Weg ins Internet gefunden
}

type wunsch struct {
	Art      string  `json:"art"`
	Adresse  string  `json:"adresse"`
	Name     *string `json:"name"`
	Passwort string  `json:"passwort"`
}

func (g *Wege) Zustand() Zustand {
	p := g.fuer(&url.URL{Scheme: "https", Host: "github.com"})
	g.suchMu.Lock()
	f := g.fund
	g.suchMu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	z := Zustand{Dienste: slices.Sorted(maps.Keys(dienste)), Art: g.art, Anmeldung: g.wartet, Falsch: g.falsch}
	if g.hand != nil {
		z.Adresse = strings.TrimPrefix(g.hand.String(), "http://")
	}
	if p != nil {
		z.Proxy, z.Angemeldet = p.Host, p.User != nil && g.wartet == ""
	}
	if g.art == "auto" && !f.bis.IsZero() {
		z.Gefunden = p != nil && f.proxy != nil && p.Host == f.proxy.Host
		z.Gesperrt = p == nil && !f.frei
	}
	return z
}

// IstJSON zwingt den Browser zur Vorabfrage, und die bekommt nur eine erlaubte Webseite beantwortet.
func IstJSON(q *http.Request) bool {
	return strings.HasPrefix(q.Header.Get("Content-Type"), "application/json")
}

// Aendere übernimmt eine Einstellung. Einen neuen Proxy von Hand muss erlaubt bestätigen.
func (g *Wege) Aendere(q *http.Request, erlaubt func(ctx context.Context, proxy string) error) error {
	if !IstJSON(q) {
		return Nein{415, "JSON erwartet"}
	}
	var w wunsch
	if err := json.NewDecoder(http.MaxBytesReader(nil, q.Body, 10_000)).Decode(&w); err != nil {
		return Nein{400, "Unlesbare Einstellung"}
	}
	if w.Name != nil {
		p := g.fuer(&url.URL{Scheme: "https", Host: "github.com"})
		g.mu.Lock()
		host := g.wartet
		g.mu.Unlock()
		if host == "" && p != nil {
			host = p.Host
		}
		if host == "" {
			return Nein{400, "Es ist kein Proxy eingestellt"}
		}
		g.anmelden(host, *w.Name, w.Passwort)
		return nil
	}
	if w.Art == "hand" {
		u, err := leseProxy(strings.TrimSpace(w.Adresse))
		if err != nil {
			return Nein{400, err.Error()}
		}
		g.mu.Lock()
		neu := g.hand == nil || g.hand.Scheme != u.Scheme || g.hand.Host != u.Host
		g.mu.Unlock()
		if neu {
			if err := erlaubt(q.Context(), u.Scheme+"://"+u.Host); err != nil {
				return err
			}
		}
	}
	if err := g.waehle(w.Art, w.Adresse); err != nil {
		return Nein{400, err.Error()}
	}
	g.sichere()
	return nil
}

func (g *Wege) waehle(art, adresse string) error {
	var u *url.URL
	switch art {
	case "auto", "direkt":
	case "hand":
		var err error
		if u, err = leseProxy(strings.TrimSpace(adresse)); err != nil {
			return err
		}
	default:
		return errors.New("Diese Einstellung kenne ich nicht")
	}
	g.suchMu.Lock()
	g.fund = fund{} // neu suchen
	g.suchMu.Unlock()
	g.mu.Lock()
	defer g.mu.Unlock()
	if u != nil && u.User != nil { // Anmeldung aus der Adresse nur im Speicher behalten
		g.anmeldung[u.Host], u.User = u.User, nil
	}
	g.art, g.hand, g.wartet, g.falsch = art, u, "", false
	clear(g.merker)
	return nil
}

// Gemerkt wird nur der Weg ins Internet, nie Name oder Passwort.
func (g *Wege) sichere() {
	if g.datei == "" {
		return
	}
	z := g.Zustand()
	b, _ := json.Marshal(wunsch{Art: z.Art, Adresse: z.Adresse})
	if os.MkdirAll(filepath.Dir(g.datei), 0o700) == nil {
		os.WriteFile(g.datei, b, 0o600)
	}
}

func (g *Wege) lade() {
	var w wunsch
	if b, err := os.ReadFile(g.datei); err == nil && json.Unmarshal(b, &w) == nil {
		g.waehle(w.Art, w.Adresse)
	}
}
