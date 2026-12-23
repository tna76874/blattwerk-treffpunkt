package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const seite = "https://s.hilberg.eu"

func ruf(h *host, methode, pfad, von, art, inhalt string) (int, string) {
	q := httptest.NewRequest(methode, pfad, strings.NewReader(inhalt))
	if von != "" {
		q.Header.Set("Origin", von)
	}
	q.Header.Set("Content-Type", art)
	r := httptest.NewRecorder()
	h.ServeHTTP(r, q)
	return r.Code, r.Body.String()
}

func frisch(t *testing.T) *host {
	h := neuerHost(strings.Split(webseiten, ","), t.TempDir(), "0")
	t.Cleanup(h.schliesse)
	return h
}

func TestWebseiten(t *testing.T) {
	h := frisch(t)
	for von, soll := range map[string]int{seite: 204, "http://localhost:5173": 204, "http://localhost:8080": 403, "http://localhost:5173.boese.example": 403, "null": 403, "": 403} {
		if c, _ := ruf(h, "OPTIONS", "/v/raeume", von, "", ""); c != soll {
			t.Error(von, c)
		}
	}
	for _, p := range []string{"/", "/oeffne", "/v/raeume", "/ende", "/git/github.com/a/info/refs"} {
		if c, _ := ruf(h, "POST", p, "https://boese.example", "application/json", "{}"); c != 403 {
			t.Error("fremde Seite", p, c)
		}
	}
	for _, p := range []string{"/oeffne", "/ende", "/loesche"} { // ohne JSON gäbe es keine Vorabfrage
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

func TestTreffpunkt(t *testing.T) {
	h := frisch(t)
	tu := func(pfad, d string, code int) (z zustand) {
		t.Helper()
		c, b := ruf(h, "POST", pfad, seite, "application/json", d)
		if c != code {
			t.Fatal(pfad, d, c, b)
		}
		json.Unmarshal([]byte(b), &z)
		return
	}
	tu("/v/raeume", "{}", 409)
	tu("/oeffne", `{"passwort":"kurz"}`, 400)
	z := tu("/oeffne", `{"passwort":"lang genug 1"}`, 200)
	if !z.Treff || len(z.Finger) != 43 {
		t.Fatal(z)
	}
	tu("/v/raum.neu", `{"name":"7b"}`, 200)
	tu("/schliesse", "{}", 200)
	tu("/oeffne", `{"passwort":"falsches Wort"}`, 400)
	if n := tu("/oeffne", `{"passwort":"lang genug 1"}`, 200); n.Finger != z.Finger {
		t.Error("Einladungen gelten nach dem Neustart nicht mehr")
	}
	if _, b := ruf(h, "POST", "/v/raeume", seite, "application/json", "{}"); !strings.Contains(b, `"7b"`) {
		t.Error("Raum weg", b)
	}
	tu("/loesche", "{}", 400)
	if z := tu("/loesche", `{"sicher":true}`, 200); z.Datenbank || z.Treff {
		t.Error(z)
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
