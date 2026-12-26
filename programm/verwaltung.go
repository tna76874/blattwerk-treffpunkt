package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"

	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
	"github.com/tna76874/blattwerk-treffpunkt/internet"
)

// Version steht auf der Website und im Fenster. Protokoll zählt hoch, wenn Website und Server nicht mehr zusammenpassen.
const (
	Version   = "2.0"
	Protokoll = 2
)

// person ist, wer Gruppen öffnen und löschen darf. Im Schulnetz ist das, wer am Rechner sitzt, sonst zeigt es die Anmeldung.
type person struct {
	id, name string
	aufsicht bool
}

func sag(r http.ResponseWriter, code int, t string) {
	r.Header().Set("Content-Type", "text/plain; charset=utf-8")
	r.WriteHeader(code)
	io.WriteString(r, t)
}

func gib(r http.ResponseWriter, d any) {
	r.Header().Set("Content-Type", "application/json")
	json.NewEncoder(r).Encode(d)
}

func fehler(r http.ResponseWriter, err error) {
	var n gruppen.Nein
	var i internet.Nein
	switch {
	case errors.As(err, &n):
		sag(r, 400, string(n))
	case errors.As(err, &i):
		sag(r, i.Code, i.Text)
	case errors.Is(err, context.Canceled):
	default:
		fmt.Println("Fehler:", err)
		sag(r, 500, "Das hat nicht geklappt")
	}
}

// jede heißt: Alle Webseiten dürfen. Das gilt auf dem eigenen Rechner, denn Blattwerk läuft an vielen Adressen.
var jede []string

// kopf setzt die Kopfzeilen und prüft, ob diese Webseite darf. false heißt: schon beantwortet.
func kopf(seiten []string, r http.ResponseWriter, q *http.Request) bool {
	h, von := r.Header(), q.Header.Get("Origin")
	h.Set("Vary", "Origin")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if !istWebseite(von) || seiten != nil && !slices.Contains(seiten, von) {
		sag(r, 403, "Diese Webseite darf den Server nicht benutzen")
		return false
	}
	h.Set("Access-Control-Allow-Origin", von)
	if q.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, POST")
		h.Set("Access-Control-Allow-Headers", "content-type, accept, authorization, git-protocol")
		h.Set("Access-Control-Allow-Private-Network", "true")
		h.Set("Access-Control-Max-Age", "600")
		r.WriteHeader(204)
		return false
	}
	return true
}

// istWebseite lehnt Aufrufe ohne Herkunft und solche aus Dateien oder abgeschotteten Rahmen („null“) ab.
func istWebseite(von string) bool {
	u, err := url.Parse(von)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// nurJSON verlangt POST mit JSON. Das zwingt den Browser zur Vorabfrage, fremde Webseiten können so nichts auslösen.
func nurJSON(r http.ResponseWriter, q *http.Request) bool {
	if q.Method != http.MethodPost || !internet.IstJSON(q) {
		sag(r, 405, "Nur mit POST und JSON")
		return false
	}
	return true
}

// verwalte bedient /gruppen/liste, /gruppen/auf und /gruppen/weg. Mehr gibt es an einem Server nicht zu verwalten.
func verwalte(s *gruppen.Server, wer person, r http.ResponseWriter, q *http.Request) {
	if !nurJSON(r, q) {
		return
	}
	var x struct {
		Pub     []byte `json:"pub"`
		Zeichen []byte `json:"zeichen"`
		Gruppe  string `json:"gruppe"`
	}
	if json.NewDecoder(http.MaxBytesReader(r, q.Body, 2000)).Decode(&x) != nil {
		sag(r, 400, "Das habe ich nicht verstanden")
		return
	}
	var a any = true
	var err error
	switch q.URL.Path {
	case "/gruppen/liste":
		a = map[string]any{"gruppen": s.Liste(wer.id, wer.aufsicht), "aufsicht": wer.aufsicht}
	case "/gruppen/auf":
		a, err = s.Auf(wer.id, x.Pub, x.Zeichen)
	case "/gruppen/weg":
		err = s.Loesche(wer.id, wer.aufsicht, x.Gruppe)
	default:
		sag(r, 404, "Das gibt es hier nicht")
		return
	}
	if err != nil {
		fehler(r, err)
		return
	}
	gib(r, a)
}
