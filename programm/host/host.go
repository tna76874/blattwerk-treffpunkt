package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tna76874/blattwerk-treffpunkt/direkt"
	"github.com/tna76874/blattwerk-treffpunkt/internet"
	"github.com/tna76874/blattwerk-treffpunkt/kern"
	"github.com/tna76874/blattwerk-treffpunkt/web"
)

// host beantwortet die Website auf demselben Rechner (http://localhost:8765). Nur das Öffnen des Treffpunkts macht einen
// Port ins Schulnetz auf, und auch der spricht nur das Protokoll aus kern/sitzung.go.
type host struct {
	seiten  []string
	lauf    context.Context
	beende  context.CancelFunc
	wege    *internet.Wege
	ordner  string
	udp     string
	besucht atomic.Bool
	mu      sync.Mutex
	treff   *kern.Treff
	tresor  *kern.Tresor
	netz    *direkt.Host
}

type zustand struct {
	internet.Zustand
	Name      string             `json:"name"`
	Version   string             `json:"version"`
	Protokoll int                `json:"protokoll"`
	Treff     bool               `json:"treff"`     // Datenbank offen, Gäste können kommen
	Datenbank bool               `json:"datenbank"` // es gibt schon eine
	Finger    string             `json:"finger"`
	Adressen  []direkt.Anschluss `json:"adressen"`
	Port      string             `json:"port"`
	Datei     string             `json:"datei"`
}

func neuerHost(seiten []string, ordner, udp string) *host {
	lauf, beende := context.WithCancel(context.Background())
	return &host{seiten: seiten, lauf: lauf, beende: beende, wege: internet.Neu(filepath.Join(ordner, "internet.json")), ordner: ordner, udp: udp}
}

func (h *host) datei() string { return filepath.Join(h.ordner, "treffpunkt.db") }

func (h *host) zustand() zustand {
	z := zustand{Zustand: h.wege.Zustand(), Name: "blattwerk-treffpunkt", Version: web.Version, Protokoll: web.Protokoll, Adressen: direkt.Adressen(), Port: h.udp, Datei: h.datei()}
	_, err := os.Stat(h.datei())
	z.Datenbank = err == nil
	h.mu.Lock()
	defer h.mu.Unlock()
	if z.Treff = h.treff != nil; z.Treff {
		z.Finger = h.netz.Finger
	}
	return z
}

func (h *host) oeffne(passwort string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.treff != nil {
		return kern.Nein("Der Treffpunkt ist schon offen")
	}
	if _, err := os.Stat(h.datei()); err != nil && len([]rune(passwort)) < 10 {
		return kern.Nein("Das Passwort der Datenbank braucht mindestens 10 Zeichen")
	}
	if err := os.MkdirAll(h.ordner, 0o700); err != nil {
		return err
	}
	tr, err := kern.OeffneTresor(h.datei(), passwort)
	if errors.Is(err, kern.ErrPasswort) || errors.Is(err, kern.ErrBelegt) {
		return kern.Nein(err.Error())
	} else if err != nil {
		return err
	}
	var ausweis []byte
	da, err := tr.Lies("host", "ausweis", &ausweis)
	if err == nil && !da {
		if ausweis, err = direkt.NeuerAusweis(); err == nil {
			err = tr.Setze("host", "ausweis", ausweis)
		}
	}
	var t *kern.Treff
	if err == nil {
		t, err = kern.Oeffne(tr)
	}
	if err != nil {
		tr.Schliesse()
		return err
	}
	n, err := direkt.Starte(":"+h.udp, ausweis, t.Bediene)
	if err != nil {
		tr.Schliesse()
		return kern.Nein("Der Anschluss " + h.udp + " ist belegt. Läuft der Treffpunkt schon einmal?")
	}
	t.Ausweis, t.Internet = func() string { return n.Finger }, web.Internet(h.wege)
	h.treff, h.tresor, h.netz = t, tr, n
	return nil
}

func (h *host) schliesse() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.treff != nil {
		h.treff.Ende()
		h.netz.Schliesse()
		h.tresor.Schliesse()
		h.treff, h.tresor, h.netz = nil, nil, nil
	}
}

func (h *host) ServeHTTP(r http.ResponseWriter, q *http.Request) {
	if !web.Kopf(h.seiten, r, q) {
		return
	}
	h.besucht.Store(true)
	switch q.URL.Path {
	case "/":
		if q.Method == http.MethodPost {
			if err := h.wege.Aendere(q); err != nil {
				web.Fehler(r, err)
				return
			}
		}
		web.Gib(r, h.zustand())
		return
	case "/ende", "/oeffne", "/schliesse", "/loesche":
		if !web.NurJSON(r, q) {
			return
		}
		var x struct {
			Passwort string `json:"passwort"`
			Sicher   bool   `json:"sicher"`
		}
		if json.NewDecoder(http.MaxBytesReader(r, q.Body, 10_000)).Decode(&x) != nil {
			web.Sag(r, 400, "Das habe ich nicht verstanden")
			return
		}
		var err error
		switch q.URL.Path {
		case "/ende":
			web.Sag(r, 200, "Der Treffpunkt ist beendet")
			h.beende()
			return
		case "/oeffne":
			err = h.oeffne(x.Passwort)
		case "/schliesse":
			h.schliesse()
		case "/loesche": // Passwort vergessen: von vorn anfangen
			if !x.Sicher {
				web.Sag(r, 400, "Bitte bestätigen")
				return
			}
			h.schliesse()
			err = os.Remove(h.datei())
		}
		if err != nil {
			web.Fehler(r, err)
			return
		}
		web.Gib(r, h.zustand())
		return
	}
	if strings.HasPrefix(q.URL.Path, "/v/") || q.URL.Path == "/warte" || q.URL.Path == "/pakete" {
		h.mu.Lock()
		t := h.treff
		h.mu.Unlock()
		if t == nil {
			web.Sag(r, 409, "Öffne zuerst den Treffpunkt")
			return
		}
		web.Verwalte(t, "", r, q)
		return
	}
	a, art, err := h.wege.Weiter(q.Context(), q.Method, q.URL.EscapedPath(), q.URL.RawQuery, q.Body)
	if err != nil {
		var n internet.Nein
		if !errors.As(err, &n) {
			err = internet.Nein{Code: 502, Text: "Der Server ist nicht erreichbar. Steht der Computer hinter einem Schul-Proxy? Den Weg ins Internet stellst du bei „Treffpunkt“ ein"}
		}
		web.Fehler(r, err)
		return
	}
	defer a.Body.Close()
	r.Header().Set("Content-Type", art)
	if n, err := io.Copy(r, io.LimitReader(a.Body, internet.Grenze+1)); err != nil || n > internet.Grenze {
		panic(http.ErrAbortHandler) // abbrechen, damit niemand ein halbes Projekt für ganz hält
	}
}
