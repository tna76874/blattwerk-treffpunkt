// Package web ist die Verwaltung über http, gleich für Host und Server. Wer verwalten darf, entscheidet das Programm davor.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/tna76874/blattwerk-treffpunkt/internet"
	"github.com/tna76874/blattwerk-treffpunkt/kern"
)

// Version steht auf der Website und im Fenster. Protokoll zählt hoch, wenn Website und Programm nicht mehr zusammenpassen.
const (
	Version   = "1.0"
	Protokoll = 1
)

func Sag(r http.ResponseWriter, code int, t string) {
	r.Header().Set("Content-Type", "text/plain; charset=utf-8")
	r.WriteHeader(code)
	io.WriteString(r, t)
}

func Gib(r http.ResponseWriter, d any) {
	r.Header().Set("Content-Type", "application/json")
	json.NewEncoder(r).Encode(d)
}

func Fehler(r http.ResponseWriter, err error) {
	var n kern.Nein
	var i internet.Nein
	switch {
	case errors.As(err, &n):
		Sag(r, 400, string(n))
	case errors.As(err, &i):
		Sag(r, i.Code, i.Text)
	case errors.Is(err, context.Canceled):
	default:
		fmt.Println("Fehler:", err)
		Sag(r, 500, "Das hat nicht geklappt")
	}
}

// Kopf setzt die Kopfzeilen und prüft, ob diese Webseite darf. false heißt: schon beantwortet.
func Kopf(seiten []string, r http.ResponseWriter, q *http.Request) bool {
	h, von := r.Header(), q.Header.Get("Origin")
	h.Set("Vary", "Origin")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if von == "" || !slices.Contains(seiten, von) {
		Sag(r, 403, "Diese Webseite darf den Treffpunkt nicht benutzen")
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

// NurJSON verlangt POST mit JSON. Das zwingt den Browser zur Vorabfrage, fremde Webseiten können so nichts auslösen.
func NurJSON(r http.ResponseWriter, q *http.Request) bool {
	if q.Method != http.MethodPost || !internet.IstJSON(q) {
		Sag(r, 405, "Nur mit POST und JSON")
		return false
	}
	return true
}

// Verwalte bedient /v/AUFTRAG, /warte und /pakete.
func Verwalte(t *kern.Treff, besitzer string, r http.ResponseWriter, q *http.Request) {
	var a any
	var err error
	ab, _ := strconv.ParseInt(q.URL.Query().Get("ab"), 10, 64)
	raum := q.URL.Query().Get("raum")
	switch {
	case q.URL.Path == "/warte":
		a, err = t.Warte(q.Context(), besitzer, raum, ab)
	case q.URL.Path == "/pakete":
		a, err = t.Pakete(besitzer, raum, ab)
	case strings.HasPrefix(q.URL.Path, "/v/"):
		if !NurJSON(r, q) {
			return
		}
		var b []byte
		if b, err = io.ReadAll(http.MaxBytesReader(r, q.Body, 200_000)); err == nil {
			a, err = t.Verwalte(besitzer, strings.TrimPrefix(q.URL.Path, "/v/"), b)
		}
	default:
		Sag(r, 404, "Das gibt es hier nicht")
		return
	}
	if err != nil {
		Fehler(r, err)
		return
	}
	Gib(r, a)
}

// Internet macht aus dem Internet-Teil die Funktion, die der Kern für seine Gäste braucht.
func Internet(g *internet.Wege) func(context.Context, string, string, string, []byte) ([]byte, string, error) {
	return func(ctx context.Context, methode, pfad, frage string, inhalt []byte) ([]byte, string, error) {
		a, art, err := g.Weiter(ctx, methode, pfad, frage, strings.NewReader(string(inhalt)))
		if err != nil {
			var n internet.Nein
			if errors.As(err, &n) {
				return nil, "", kern.Nein(n.Text)
			}
			return nil, "", kern.Nein("Der Server ist nicht erreichbar")
		}
		defer a.Body.Close()
		b, err := io.ReadAll(io.LimitReader(a.Body, kern.MaxAbruf+1))
		if len(b) > kern.MaxAbruf {
			return nil, "", kern.Nein("Das ist zu groß für den Weg über den Treffpunkt")
		}
		return b, art, err
	}
}
