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

const seite = "https://blattwerk.example"

func ruf(h *lokal, methode, pfad, von, art, inhalt string) (int, string) {
	q := httptest.NewRequest(methode, pfad, strings.NewReader(inhalt))
	if von != "" {
		q.Header.Set("Origin", von)
	}
	q.Host = "localhost:8765"
	q.Header.Set("Content-Type", art)
	r := httptest.NewRecorder()
	h.ServeHTTP(r, q)
	return r.Code, r.Body.String()
}

func frisch(t *testing.T) *lokal {
	h := neuLokal(t.TempDir(), "0")
	h.frage = func(context.Context, string) (bool, error) { t.Error("unerwartete Frage"); return false, nil }
	h.erlaube(seite + "/unterordner/")
	t.Cleanup(h.schliesse)
	return h
}

func TestWebseiten(t *testing.T) {
	h := frisch(t)
	for von, soll := range map[string]int{seite: 204, "https://andere.example": 403, "http://localhost:5173": 403, "file://": 403, "null": 403, "": 403} {
		if c, _ := ruf(h, "OPTIONS", "/gruppen/liste", von, "", ""); c != soll {
			t.Error(von, c)
		}
	}
	for _, p := range []string{"/", "/starte", "/gruppen/liste", "/ende", "/git/github.com/a/info/refs"} {
		if c, _ := ruf(h, "POST", p, "", "application/json", "{}"); c != 403 {
			t.Error("ohne Webseite", p, c)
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

func TestWebseiteFreigeben(t *testing.T) {
	h := frisch(t)
	const neu = "https://neu.example"
	gefragt, antwort := make(chan string, 9), make(chan bool)
	h.frage = func(_ context.Context, x string) (bool, error) { gefragt <- x; return <-antwort, nil }
	ruhig := func() { h.fragt.Lock(); h.fragt.Unlock() } // bis die Antwort verarbeitet ist
	// Aufrufe, die etwas ändern, kommen nicht durch und öffnen auch kein Fenster.
	for _, p := range []string{"/", "/starte", "/ende", "/gruppen/liste", "/gruppen/weg", "/luanti/liste"} {
		if c, _ := ruf(h, "POST", p, neu, "application/json", "{}"); c != 428 {
			t.Error(p, c)
		}
	}
	if c, _ := ruf(h, "GET", "/git/github.com/a/b/info/refs?service=git-upload-pack", neu, "", ""); c != 428 || len(gefragt) > 0 {
		t.Error("Abruf", c)
	}
	// Die Frage nach dem Zustand verrät nichts und öffnet genau ein Fenster.
	for range 3 {
		if c, b := ruf(h, "GET", "/", neu, "", ""); c != 428 || strings.Contains(b, "adressen") {
			t.Error(c, b)
		}
	}
	if x := <-gefragt; !strings.Contains(x, "\n"+neu+"\n") || len(gefragt) > 0 {
		t.Error(x)
	}
	ruf(h, "GET", "/", "https://noch-eine.example", "", "") // solange ein Fenster offen ist, kommt kein zweites
	antwort <- true
	ruhig()
	if c, _ := ruf(h, "GET", "/", neu, "", ""); c != 200 || len(gefragt) > 0 {
		t.Error("nach dem Ja", c)
	}
	if x := neuLokal(h.ordner, "0"); !x.seiten[neu] || x.seiten["https://noch-eine.example"] {
		t.Error("nach dem Neustart", x.seiten)
	}
	// Ein Nein gilt bis zum Neustart, und nach einigen Neins fragt das Programm gar nicht mehr.
	for i := range maxFragen {
		x := "https://nein" + string(rune('a'+i)) + ".example"
		ruf(h, "GET", "/", x, "", "")
		<-gefragt
		antwort <- false
		ruhig()
		if c, _ := ruf(h, "GET", "/", x, "", ""); c != 403 {
			t.Error("nach dem Nein", c)
		}
	}
	ruf(h, "GET", "/", "https://zuviel.example", "", "")
	ruhig()
	if len(gefragt) > 0 || neuLokal(h.ordner, "0").seiten["https://neina.example"] {
		t.Error("fragt weiter oder merkt sich ein Nein als Ja")
	}
}

func TestHerkunft(t *testing.T) {
	for x, soll := range map[string]string{"https://A.example/pfad/": "https://a.example", "http://localhost:5173": "http://localhost:5173", "http://127.0.0.1:80/x": "http://127.0.0.1:80",
		"http://a.example": "", "http://localhost.boese.example": "", "https://ich@a.example": "", "null": "", "file://": "", "": "", "javascript:alert(1)": "", "https://ä.example": ""} {
		if h := herkunft(x); h != soll {
			t.Error(x, h)
		}
	}
	// Ein fremder Name, der auf diesen Rechner zeigt, kommt nicht durch, auch nicht mit erlaubter Herkunft.
	h, q, r := frisch(t), httptest.NewRequest("GET", "/", nil), httptest.NewRecorder()
	q.Host = "boese.example:8765"
	q.Header.Set("Origin", seite)
	if h.ServeHTTP(r, q); r.Code != 403 {
		t.Error("umgebogener Name", r.Code)
	}
}

func TestProxyBestaetigen(t *testing.T) {
	h, gefragt, ja := frisch(t), "", false
	h.frage = func(_ context.Context, x string) (bool, error) { gefragt = x; return ja, nil }
	setze := func(d string, code int) string {
		t.Helper()
		c, b := ruf(h, "POST", "/", seite, "application/json", d)
		if c != code {
			t.Fatal(c, b)
		}
		return b
	}
	hand := `{"art":"hand","adresse":"ich:geheim@10.1.1.1:8080"}`
	if setze(hand, 400); !strings.Contains(gefragt, "http://10.1.1.1:8080") || strings.Contains(gefragt, "geheim") {
		t.Error(gefragt)
	}
	if h.wege.Zustand().Adresse != "" {
		t.Error("ohne Ja übernommen")
	}
	ja = true
	if b := setze(hand, 200); !strings.Contains(b, "10.1.1.1:8080") {
		t.Error(b)
	}
	gefragt = ""
	setze(`{"art":"hand","adresse":"10.1.1.1:8080"}`, 200)
	if setze(`{"art":"direkt"}`, 200); gefragt != "" {
		t.Error("fragt ohne Grund", gefragt)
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

func TestLuantiFreigeben(t *testing.T) {
	h := frisch(t)
	gefragt, ja := "", false
	h.frage = func(_ context.Context, x string) (bool, error) { gefragt = x; return ja, nil }
	tu := func(pfad, d string, code int) string {
		t.Helper()
		c, b := ruf(h, "POST", pfad, seite, "application/json", d)
		if c != code {
			t.Fatal(pfad, c, b)
		}
		return b
	}
	neu := `{"name":"Bauwelt\nmit <b>","adresse":"luanti.example.org"}`
	if c, _ := ruf(h, "POST", "/luanti/frei", seite, "text/plain", neu); c != 405 || gefragt != "" {
		t.Error("ohne Vorabfrage")
	}
	tu("/luanti/frei", `{"adresse":"http://x/"}`, 400)
	if tu("/luanti/frei", neu, 400); !strings.Contains(gefragt, "Name: Bauweltmit b\nAdresse: luanti.example.org:30000") {
		t.Error(gefragt)
	}
	if b := tu("/luanti/liste", "{}", 200); strings.TrimSpace(b) != "[]" {
		t.Error("ohne Ja freigegeben", b)
	}
	ja = true
	if b := tu("/luanti/frei", neu, 200); !strings.Contains(b, "Bauwelt") || strings.Contains(b, "example.org") {
		t.Error(b)
	}
	z := neuLokal(h.ordner, "0").luanti.Ziele()
	if len(z) != 1 || z[0].Adresse != "luanti.example.org:30000" || !z[0].Intern {
		t.Fatal("nach dem Neustart", z)
	}
	if b := tu("/luanti/weg", `{"id":"`+z[0].Id+`"}`, 200); strings.TrimSpace(b) != "[]" {
		t.Error(b)
	}
}
