package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
	"github.com/tna76874/blattwerk-treffpunkt/tresor"
)

// repo spielt blattwerk-material nach.
type repo struct {
	*httptest.Server
	mu       sync.Mutex
	dateien  map[string][]byte
	gefragt  map[string]int
	h        *tresor.Herausgeber
	staende  []tresor.Stand
	oeffnen  map[string][]byte
	zugaenge map[string][]byte // Name und öffentlicher Teil
}

func neuesRepo(t *testing.T) *repo {
	r := &repo{dateien: map[string][]byte{}, gefragt: map[string]int{}, h: tresor.NeuerHerausgeber(), oeffnen: map[string][]byte{}, zugaenge: map[string][]byte{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		p := strings.TrimPrefix(q.URL.Path, "/")
		r.gefragt[p]++
		if b, da := r.dateien[p]; da {
			w.Write(b)
			return
		}
		w.WriteHeader(404)
	}))
	t.Cleanup(r.Close)
	return r
}

func pdfMit(text string) string {
	kopf := "%PDF-1.4\n%" + text + "\n1 0 obj\n<< /Type /Catalog >>\nendobj\n"
	return kopf + "xref\n0 1\n0000000000 65535 f \ntrailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n" + itoa(len(kopf)) + "\n%%EOF\n"
}
func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (r *repo) stand(nr int, commit string, pdfs map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v := tresor.Verzeichnis{Inhalt: &sammlung.Inhalt{Format: 1, Stand: itoa(nr), Codes: map[string]json.RawMessage{"M7-1.1a": json.RawMessage(`{"alles":"` + commit + `"}`)}}, Objekte: map[string]tresor.Objekt{}}
	for p, inhalt := range pdfs {
		s := sha256.Sum256([]byte(inhalt))
		o, b := r.h.Verschliesse([]byte(inhalt))
		r.dateien[o.Pfad()] = b
		v.Objekte[hex.EncodeToString(s[:])] = o
		v.Dateien = append(v.Dateien, sammlung.Eintrag{Pfad: p, Titel: "Titel " + p, Groesse: int64(len(inhalt)), Summe: hex.EncodeToString(s[:])})
	}
	o, b, _ := r.h.VerschliesseVerzeichnis(v)
	r.dateien[o.Pfad()] = b
	r.oeffnen[o.Name] = o.Schluessel
	r.staende = append([]tresor.Stand{{Nr: nr, Blattwerk: commit, Verzeichnis: o.Name}}, r.staende...)
	r.schreib()
}

func (r *repo) schreib() {
	r.dateien["stand.json"] = r.h.SchreibStaende(tresor.Staende{Format: tresor.Format, Staende: r.staende})
	for n, pub := range r.zugaenge {
		r.dateien["schluessel/"+tresor.ID(pub)+".json"], _ = r.h.SchreibSchein(pub, tresor.Schein{Name: n, Verzeichnisse: r.oeffnen})
	}
}

func (r *repo) zaehle(teil string) (n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for p, x := range r.gefragt {
		if strings.HasPrefix(p, teil) {
			n += x
		}
	}
	return
}

func TestQuelle(t *testing.T) {
	r, ctx, ordner := neuesRepo(t), context.Background(), t.TempDir()
	z, pub := r.h.NeuerZugang()
	r.zugaenge["Schule am See"] = pub
	r.stand(1, "alt", map[string]string{"a.pdf": pdfMit("A"), "b.pdf": pdfMit("B")})
	q, err := neueQuelle(r.URL, ordner, z.String())
	if err != nil {
		t.Fatal(err)
	}
	if q.fuer(ctx, "") != nil {
		t.Error("vor dem ersten Laden gibt es nichts")
	}
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	if r.zaehle("objekte/") != 1 {
		t.Error("beim Start kommt nur das Verzeichnis")
	}
	ruf := func(weg string) (int, string) {
		a := httptest.NewRecorder()
		w := httptest.NewRequest("GET", weg, nil)
		q.fuer(ctx, w.URL.Query().Get("seite")).bediene(a, w, abruf{"1", "A. Muster", time.Now()})
		b, _ := io.ReadAll(a.Body)
		if l := a.Header().Get("Content-Length"); l != "" && l != itoa(len(b)) {
			t.Error("Länge", l, len(b))
		}
		return a.Code, string(b)
	}
	var wg sync.WaitGroup
	for range 8 { // alle wollen dasselbe: geladen wird es einmal
		wg.Go(func() {
			if c, b := ruf("/material/datei?pfad=a.pdf"); c != 200 || !strings.HasPrefix(b, pdfMit("A")) || !strings.Contains(b, "/AusgestelltFuer <feff") || !strings.Contains(b, "/HeruntergeladenVon <feff") || !strings.Contains(b, z.ID()) {
				t.Error(c, b)
			}
		})
	}
	wg.Wait()
	if r.zaehle("objekte/") != 2 {
		t.Error("Abrufe", r.gefragt)
	}
	l, _ := os.ReadDir(q.ordner)
	for _, d := range l { // auf der Platte liegt nichts lesbar
		if b, _ := os.ReadFile(filepath.Join(q.ordner, d.Name())); bytes.Contains(b, []byte("%PDF")) || bytes.Contains(b, []byte("See")) {
			t.Error(d.Name(), "ist nicht verschlüsselt")
		}
	}
	if len(l) != 4 { // Verzeichnis, a.pdf, stand, schein
		t.Error("aufgehoben", len(l))
	}

	r.stand(2, "neu", map[string]string{"a.pdf": pdfMit("A"), "b.pdf": pdfMit("B2")})
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	for seite, soll := range map[string]string{"alt": "alt", "neu": "neu", "": "neu", "unbekannt": "neu"} { // jede Website bekommt ihren Stand
		if _, b := ruf("/material/codes?blatt=M7-1.1a&seite=" + seite); !strings.Contains(b, soll) {
			t.Error(seite, b)
		}
	}
	if _, b := ruf("/material/datei?pfad=b.pdf&seite=alt"); !strings.HasPrefix(b, pdfMit("B")) {
		t.Error("alter Stand", b)
	}
	if _, b := ruf("/material/datei?pfad=b.pdf&seite=neu"); !strings.HasPrefix(b, pdfMit("B2")) {
		t.Error("neuer Stand", b)
	}
	n := r.zaehle("objekte/")
	ruf("/material/datei?pfad=a.pdf&seite=neu")
	if r.zaehle("objekte/") != n {
		t.Error("Unverändertes noch einmal geladen")
	}

	r.mu.Lock() // Beschädigtes kommt nicht heraus
	for p := range r.dateien {
		if strings.HasPrefix(p, "objekte/") {
			r.dateien[p] = append([]byte("x"), r.dateien[p]...)
		}
	}
	r.mu.Unlock()
	os.RemoveAll(q.ordner)
	os.MkdirAll(q.ordner, 0o700)
	if c, b := ruf("/material/datei?pfad=a.pdf"); c != 502 || strings.Contains(b, "127.0.0.1") {
		t.Error("beschädigt", c, b)
	}
}

func TestQuelleOhneNetzUndGesperrt(t *testing.T) {
	r, ctx, ordner := neuesRepo(t), context.Background(), t.TempDir()
	z, pub := r.h.NeuerZugang()
	r.zugaenge["S"] = pub
	r.stand(1, "x", map[string]string{"a.pdf": pdfMit("A")})
	q, _ := neueQuelle(r.URL, ordner, z.String())
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	ohne, _ := neueQuelle("http://127.0.0.1:1", ordner, z.String()) // Neustart ohne Netz: Das Aufgehobene genügt
	if err := ohne.frische(ctx); err != nil || ohne.fuer(ctx, "") == nil {
		t.Error("ohne Netz", err)
	}
	fremd, _ := r.h.NeuerZugang() // ausgestellt, aber nicht im Repo
	f, _ := neueQuelle(r.URL, t.TempDir(), fremd.String())
	if err := f.frische(ctx); err == nil || f.fuer(ctx, "") != nil {
		t.Error("Zugang ohne Schein")
	}
	alt := r.dateien["stand.json"]
	r.stand(2, "y", map[string]string{"a.pdf": pdfMit("A2")})
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	neu := r.dateien["stand.json"]
	r.dateien["stand.json"] = alt // ein Zwischenspeicher liefert noch den alten Stand
	q.frische(ctx)
	if q.staende[0].Nr != 2 {
		t.Error("zurück auf den alten Stand")
	}
	r.dateien["stand.json"] = tresor.NeuerHerausgeber().SchreibStaende(tresor.Staende{Format: 1, Staende: r.staende})
	if q.frische(ctx) == nil {
		t.Error("fremde Unterschrift")
	}
	r.dateien["stand.json"] = neu
	delete(r.dateien, "schluessel/"+z.ID()+".json") // gesperrt
	if q.frische(ctx) == nil || q.fuer(ctx, "") != nil {
		t.Error("gesperrt")
	}
	if wieder, _ := neueQuelle("http://127.0.0.1:1", ordner, z.String()); wieder.frische(ctx) == nil {
		t.Error("nach dem Sperren darf das Aufgehobene nicht genügen")
	}
}

func TestQuelleRaeumt(t *testing.T) {
	r, ctx := neuesRepo(t), context.Background()
	z, pub := r.h.NeuerZugang()
	r.zugaenge["S"] = pub
	r.stand(1, "x", map[string]string{"a.pdf": pdfMit("A")})
	q, _ := neueQuelle(r.URL, t.TempDir(), z.String())
	q.frische(ctx)
	m := q.fuer(ctx, "")
	if _, err := q.pdf(ctx, m, m.dateien["a.pdf"], abruf{}); err != nil {
		t.Fatal(err)
	}
	l, _ := os.ReadDir(q.ordner)
	for _, d := range l {
		os.Chtimes(filepath.Join(q.ordner, d.Name()), time.Now(), time.Now().Add(-2*time.Hour))
	}
	r.staende = nil // der alte Stand ist aus dem Repo verschwunden
	r.stand(2, "y", map[string]string{"a.pdf": pdfMit("NEU")})
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	if l, _ = os.ReadDir(q.ordner); len(l) != 3 { // Verzeichnis, stand, schein
		t.Error("übrig", len(l))
	}
}

func TestQuelleEinstellung(t *testing.T) {
	z, _ := tresor.NeuerHerausgeber().NeuerZugang()
	for _, o := range []string{"http://example.org/", "ftp://x/", "x", "file:///etc"} {
		if _, err := neueQuelle(o, t.TempDir(), z.String()); err == nil {
			t.Error(o)
		}
	}
	if q, err := neueQuelle("", t.TempDir(), z.String()); err != nil || q.ort != materialOrt {
		t.Error(err)
	}
	if _, err := neueQuelle("", t.TempDir(), "bwm1_falsch"); err == nil {
		t.Error("falscher Schlüssel")
	}
}

// Nur der Server kennt den Schlüssel: In keiner Antwort steht er, ein Schlüssel daraus, der Name eines Objekts oder die Adresse des Repos.
func TestQuelleVerraetNichts(t *testing.T) {
	r, ctx := neuesRepo(t), context.Background()
	z, pub := r.h.NeuerZugang()
	r.zugaenge["S"] = pub
	r.stand(1, "x", map[string]string{"a.pdf": pdfMit("A"), "b.pdf": pdfMit("B")})
	q, _ := neueQuelle(r.URL, t.TempDir(), z.String())
	if err := q.frische(ctx); err != nil {
		t.Fatal(err)
	}
	m := q.fuer(ctx, "")
	geheimes := []string{z.String(), z.String()[5:], strings.TrimPrefix(r.URL, "http://")}
	dazu := func(k []byte) {
		geheimes = append(geheimes, string(k), hex.EncodeToString(k), base64.StdEncoding.EncodeToString(k), base64.RawURLEncoding.EncodeToString(k))
	}
	roh, _ := base64.RawURLEncoding.DecodeString(z.String()[5:])
	dazu(roh[32:64])
	for n, k := range r.oeffnen {
		geheimes = append(geheimes, n)
		dazu(k)
	}
	for _, o := range m.objekte {
		geheimes = append(geheimes, o.Name)
		dazu(o.Schluessel)
	}
	r.mu.Lock()
	for p := range r.dateien { // b.pdf fehlt: auch die Fehlermeldung verrät nichts
		if strings.HasSuffix(p, m.objekte[m.dateien["b.pdf"].Summe].Name) {
			delete(r.dateien, p)
		}
	}
	r.mu.Unlock()
	for _, w := range []string{"/material", "/material/stand", "/material/datei?pfad=a.pdf", "/material/datei?pfad=b.pdf", "/material/codes?blatt=M7-1.1a", "/material/quiz?id=x", "/material/nichts"} {
		a := httptest.NewRecorder()
		m.bediene(a, httptest.NewRequest("GET", w, nil), abruf{})
		var kopf bytes.Buffer
		a.Header().Write(&kopf)
		for _, g := range geheimes {
			if strings.Contains(a.Body.String()+kopf.String(), g) {
				t.Errorf("%s verrät %q", w, g)
			}
		}
	}
}
