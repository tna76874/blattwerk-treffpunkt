package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tna76874/blattwerk-treffpunkt/direkt"
	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
	"github.com/tna76874/blattwerk-treffpunkt/internet"
	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

// lokal ist derselbe Server im Schulnetz. Browser kommen über WebRTC, weil eine https-Seite dort nichts anderes ansprechen darf.
// Gruppen öffnet, wer an diesem Rechner sitzt: Verwaltet wird nur über http://localhost:8765. Den UDP-Port ins Schulnetz
// öffnet er erst, wenn die Lehrkraft den Server startet oder es schon Gruppen gibt. Steuern darf ihn nur eine Webseite, die im
// Fenster des Programms erlaubt wurde (webseiten.go). Ins eigene Netz reicht er nichts weiter (internet/wege.go).
type lokal struct {
	lauf    context.Context
	beende  context.CancelFunc
	wege    *internet.Wege
	ordner  string
	udp     string
	besucht atomic.Bool
	mu      sync.Mutex
	gruppen *gruppen.Server
	netz    *direkt.Host
	takt    chan struct{}      // zählt die Spielzeit, solange der Treffpunkt offen ist
	luanti  *luanti.Vermittler // freigegebene Luanti-Server, siehe freigabe.go
	fragt   sync.Mutex
	frage   func(ctx context.Context, text string) (bool, error)

	seitenMu sync.Mutex
	seiten   map[string]bool // Webseite → darf sie? Unbekannte fehlen, siehe webseiten.go
	neins    int
}

type zustand struct {
	internet.Zustand
	Name      string             `json:"name"`
	Version   string             `json:"version"`
	Protokoll int                `json:"protokoll"`
	Server    string             `json:"server"` // Fingerabdruck, leer: noch nicht gestartet
	Adressen  []direkt.Anschluss `json:"adressen"`
	Port      string             `json:"port"`
	Luanti    bool               `json:"luanti"` // kann auf Luanti-Server weiterleiten
}

func neuLokal(ordner, udp string) *lokal {
	lauf, beende := context.WithCancel(context.Background())
	h := &lokal{lauf: lauf, beende: beende, wege: internet.Neu(filepath.Join(ordner, "internet.json")), ordner: ordner, udp: udp, frage: frageNach, seiten: map[string]bool{}}
	for _, s := range h.ladeWebseiten() {
		h.seiten[s] = true
	}
	h.luanti = luanti.Neu(h.ladeZiele())
	return h
}

func (h *lokal) datei() string { return filepath.Join(h.ordner, "gruppen.json") }

func (h *lokal) zustand() zustand {
	z := zustand{Zustand: h.wege.Zustand(), Name: "blattwerk-treffpunkt", Version: Version, Protokoll: Protokoll, Adressen: direkt.Adressen(), Port: h.udp, Luanti: true}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.gruppen != nil {
		z.Server = h.gruppen.Name()
	}
	return z
}

// ausweis bleibt gleich, damit Einladungen gültig bleiben.
func (h *lokal) ausweis() ([]byte, error) {
	d := filepath.Join(h.ordner, "ausweis.pem")
	b, err := os.ReadFile(d)
	if errors.Is(err, fs.ErrNotExist) {
		if b, err = direkt.NeuerAusweis(); err == nil {
			err = os.WriteFile(d, b, 0o600)
		}
	}
	return b, err
}

func (h *lokal) starte() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.gruppen != nil {
		return nil
	}
	if err := os.MkdirAll(h.ordner, 0o700); err != nil {
		return err
	}
	a, err := h.ausweis()
	if err != nil {
		return err
	}
	name, err := direkt.Finger(a)
	if err != nil {
		return err
	}
	g, err := gruppen.Oeffne(h.datei(), name)
	if err != nil {
		return err
	}
	n, err := direkt.Starte(":"+h.udp, a, func(k *direkt.Kanal) { g.Bediene(k) })
	if err != nil {
		return gruppen.Nein("Der Anschluss " + h.udp + " ist belegt. Läuft der Server schon einmal?")
	}
	g.Spiele(h.luanti)
	h.gruppen, h.netz, h.takt = g, n, make(chan struct{})
	go g.Zeittakt(h.takt)
	return nil
}

// starteWieder öffnet nach einem Neustart von selbst, wenn es Gruppen gibt: Einladungen sollen gelten, auch wenn niemand etwas tut.
func (h *lokal) starteWieder() {
	if g, err := gruppen.Oeffne(h.datei(), ""); err == nil && g.Offene() > 0 {
		if err := h.starte(); err != nil {
			fmt.Println(err)
		}
	}
}

func (h *lokal) schliesse() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.gruppen != nil {
		close(h.takt)
		h.gruppen.Ende()
		h.netz.Schliesse()
		h.gruppen, h.netz = nil, nil
	}
}

func (h *lokal) ServeHTTP(r http.ResponseWriter, q *http.Request) {
	h.besucht.Store(true)
	if !h.darf(r, q) {
		return
	}
	switch q.URL.Path {
	case "/":
		if q.Method == http.MethodPost {
			if err := h.wege.Aendere(q, h.erlaubeProxy); err != nil {
				fehler(r, err)
				return
			}
		}
		gib(r, h.zustand())
		return
	case "/ende", "/starte", "/schliesse":
		if !nurJSON(r, q) {
			return
		}
		switch q.URL.Path {
		case "/ende":
			sag(r, 200, "Der Server ist beendet")
			h.beende()
			return
		case "/starte":
			if err := h.starte(); err != nil {
				fehler(r, err)
				return
			}
		case "/schliesse":
			h.schliesse()
		}
		gib(r, h.zustand())
		return
	}
	if strings.HasPrefix(q.URL.Path, "/luanti/") {
		if nurJSON(r, q) {
			h.freigaben(r, q)
		}
		return
	}
	if strings.HasPrefix(q.URL.Path, "/gruppen/") {
		if !nurJSON(r, q) {
			return
		}
		h.mu.Lock()
		g := h.gruppen
		h.mu.Unlock()
		if g == nil {
			sag(r, 409, "Starte zuerst den Server")
			return
		}
		verwalte(g, person{id: "hier", name: "dieser Computer"}, r, q)
		return
	}
	a, art, err := h.wege.Weiter(q.Context(), q.Method, q.URL.EscapedPath(), q.URL.RawQuery, q.Body)
	if err != nil {
		var n internet.Nein
		if !errors.As(err, &n) {
			err = internet.Nein{Code: 502, Text: "Der Server ist nicht erreichbar. Steht der Computer hinter einem Schul-Proxy? Den Weg ins Internet stellst du bei „Treffpunkt“ ein"}
		}
		fehler(r, err)
		return
	}
	defer a.Body.Close()
	r.Header().Set("Content-Type", art)
	if n, err := io.Copy(r, io.LimitReader(a.Body, internet.Grenze+1)); err != nil || n > internet.Grenze {
		panic(http.ErrAbortHandler) // abbrechen, damit niemand ein halbes Projekt für ganz hält
	}
}
