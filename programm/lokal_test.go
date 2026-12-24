package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
)

const seite = "https://s.hilberg.eu"

func ruf(h *lokal, methode, pfad, von, art, inhalt string) (int, string) {
	q := httptest.NewRequest(methode, pfad, strings.NewReader(inhalt))
	if von != "" {
		q.Header.Set("Origin", von)
	}
	q.Header.Set("Content-Type", art)
	r := httptest.NewRecorder()
	h.ServeHTTP(r, q)
	return r.Code, r.Body.String()
}

func frisch(t *testing.T) *lokal {
	h := neuLokal(strings.Split(webseiten, ","), t.TempDir(), "0")
	t.Cleanup(h.schliesse)
	return h
}

func TestWebseiten(t *testing.T) {
	h := frisch(t)
	for von, soll := range map[string]int{seite: 204, "http://localhost:5173": 204, "http://localhost:8080": 403, "http://localhost:5173.boese.example": 403, "null": 403, "": 403} {
		if c, _ := ruf(h, "OPTIONS", "/gruppen/liste", von, "", ""); c != soll {
			t.Error(von, c)
		}
	}
	for _, p := range []string{"/", "/starte", "/gruppen/liste", "/ende", "/git/github.com/a/info/refs"} {
		if c, _ := ruf(h, "POST", p, "https://boese.example", "application/json", "{}"); c != 403 {
			t.Error("fremde Seite", p, c)
		}
	}
	for _, p := range []string{"/starte", "/ende", "/gruppen/auf"} { // ohne JSON gäbe es keine Vorabfrage
		if c, _ := ruf(h, "POST", p, seite, "text/plain", "{}"); c != 405 {
			t.Error(p, c)
		}
	}
	if h.lauf.Err() != nil {
		t.Error("beendet")
	}
	if c, _ := ruf(h, "POST", "/ende", seite, "application/json", "{}"); c != 200 || h.lauf.Err() == nil {
		t.Error("läuft noch")
	}
}

func TestServerImSchulnetz(t *testing.T) {
	h := frisch(t)
	tu := func(pfad string, d any, code int) string {
		t.Helper()
		x, _ := json.Marshal(d)
		c, b := ruf(h, "POST", pfad, seite, "application/json", string(x))
		if c != code {
			t.Fatal(pfad, c, b)
		}
		return b
	}
	starte := func() (z zustand) { json.Unmarshal([]byte(tu("/starte", nil, 200)), &z); return }
	tu("/gruppen/liste", map[string]any{}, 409)
	h.starteWieder()
	if h.gruppen != nil {
		t.Fatal("Ohne Gruppen bleibt der Anschluss ins Schulnetz zu")
	}
	z := starte()
	if len(z.Server) != 43 {
		t.Fatal(z)
	}
	p, k, _ := ed25519.GenerateKey(rand.Reader)
	auf := map[string]any{"pub": []byte(p), "zeichen": ed25519.Sign(k, gruppen.Satz([]byte("blattwerk server v1 auf"), []byte(z.Server)))}
	tu("/gruppen/auf", auf, 200)
	tu("/schliesse", nil, 200)
	h.starteWieder()
	if h.gruppen == nil || starte().Server != z.Server {
		t.Fatal("Einladungen gelten nach dem Neustart nicht mehr")
	}
	if b := tu("/gruppen/liste", map[string]any{}, 200); !strings.Contains(b, gruppen.Kennung(p)) {
		t.Error("Gruppe weg", b)
	}
	tu("/gruppen/weg", map[string]string{"gruppe": gruppen.Kennung(p)}, 200)
	if h.gruppen.Stand(gruppen.Kennung(p)) != "weg" {
		t.Error("nicht gelöscht")
	}
}

func TestInternet(t *testing.T) {
	h := frisch(t)
	h.wege.Hole = func(q *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/x-git-upload-pack-advertisement"}}, Body: io.NopCloser(strings.NewReader("ok " + q.URL.Host))}, nil
	}
	if c, b := ruf(h, "GET", "/git/codeberg.org/a/b/info/refs?service=git-upload-pack", seite, "", ""); c != 200 || b != "ok codeberg.org" {
		t.Error(c, b)
	}
	if c, _ := ruf(h, "GET", "/git/192.168.1.1/a/info/refs?service=git-upload-pack", seite, "", ""); c != 403 {
		t.Error("eigenes Netz", c)
	}
}

func TestFenster(t *testing.T) {
	if err := zeige(t.Context(), [][]string{{"gibt-es-nicht"}}); err != errKeinFenster {
		t.Error(err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip()
	}
	if err := zeige(t.Context(), [][]string{{"sh", "-c", "exit 1"}, {"sh", "-c", "exit 0"}}); err != nil {
		t.Error(err)
	}
	ctx, halt := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer halt()
	if err := zeige(ctx, [][]string{{"sh", "-c", "exec sleep 20"}}); err != nil || ctx.Err() == nil {
		t.Error("das Fenster schließt mit dem Programm", err)
	}
}
