package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
)

func legeAn(t *testing.T, inhalt string) string {
	ort := filepath.Join(t.TempDir(), "material.json")
	if err := os.WriteFile(ort, []byte(inhalt), 0o600); err != nil {
		t.Fatal(err)
	}
	return ort
}

func blattJSON(pfad, pdf string) string {
	b, _ := json.Marshal(sammlung.Eintrag{Pfad: pfad, Groesse: int64(len(pdf)), PDF: base64.StdEncoding.EncodeToString([]byte(pdf))})
	return string(b)
}

const blattA, blattB = "Deutsch/Klasse 9/Blätter/A 1.pdf", "Deutsch/Klasse 9/B.pdf"

func TestMaterial(t *testing.T) {
	s, h, d := aufbau(t)
	m, err := oeffneMaterial(legeAn(t, `{"format":1, "stand":"2026-12-26", "neu":{"a":[1]}, "arten":[{"id":"x","name":"mit \"pdf\": darin"}], "dateien":[`+blattJSON(blattA, "%PDF-A")+",\n"+blattJSON(blattB, "%PDF-B")+
		`], "codes":{"M7-1.1a":{"alles":"AAAA-AAAA","aufgaben":["CCCC-CCCC"]}},"quizze":[{"id":"M/7/LE1/1.1a/einstieg","blatt":"1.1a","runde":"einstieg","name":"Einstieg","fragen":3,"paket":"GEHEIM-_"}]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.datei.Close()
	s.material.Store(m)
	s.leser = []string{"lehrkraft@schule.example"}
	ruf := func(weg, token, herkunft string, koerper any) (int, []byte, http.Header) {
		methode, b := "GET", io.Reader(nil)
		if koerper != nil {
			j, _ := json.Marshal(koerper)
			methode, b = "POST", bytes.NewReader(j)
		}
		q, _ := http.NewRequest(methode, h.URL+weg, b)
		q.Header.Set("Origin", herkunft)
		q.Header.Set("Content-Type", "application/json")
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		a, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		x, _ := io.ReadAll(a.Body)
		return a.StatusCode, x, a.Header
	}
	anmelden := func(mail string) (string, bool) {
		d.mail = mail
		g := geheim()
		_, ziel := meldeAn(t, h, seite+"/", hash(g))
		u, _ := url.Parse(ziel)
		_, k, _ := strings.Cut(u.Fragment, "schein=")
		code, b, _ := ruf("/schein", "", seite, map[string]string{"schein": k, "geheim": g})
		var x struct {
			Token    string
			Material bool
		}
		if json.Unmarshal(b, &x) != nil || code != 200 {
			t.Fatal(code, string(b), ziel)
		}
		return x.Token, x.Material
	}
	wege := []string{"/material", "/material/datei?pfad=" + url.QueryEscape(blattA), "/material/codes?blatt=M7-1.1a", "/material/stand", "/material/quiz?id=" + url.QueryEscape("M/7/LE1/1.1a/einstieg")}
	for _, w := range wege { // ohne Anmeldung gibt es nichts
		if c, _, _ := ruf(w, "", seite, nil); c != 401 {
			t.Error(w, c)
		}
	}
	if c, _, _ := ruf("/material/paket", "", seite, map[string]any{"pfade": []string{blattA}}); c != 401 {
		t.Error("Paket ohne Anmeldung", c)
	}
	andere, darf := anmelden("kind@schule.example") // darf Gruppen öffnen, steht aber nicht auf der Liste
	if darf {
		t.Error("falsches Recht")
	}
	for _, w := range wege {
		if c, _, _ := ruf(w, andere, seite, nil); c != 403 {
			t.Error(w, c)
		}
	}
	token, darf := anmelden("Lehrkraft@Schule.example")
	if !darf {
		t.Fatal("kein Material")
	}
	if c, b, _ := ruf("/material", token, seite, nil); c != 200 || !json.Valid(b) || strings.Contains(string(b), `"pdf":`) || !strings.Contains(string(b), blattB) ||
		!strings.Contains(string(b), `"runde":"einstieg"`) || strings.Contains(string(b), "GEHEIM") { // Quizze stehen im Katalog, ihr Inhalt nicht
		t.Error(c, string(b))
	}
	if c, b, k := ruf(wege[1], token, seite, nil); c != 200 || string(b) != "%PDF-A" || k.Get("Cache-Control") != "no-store" {
		t.Error(c, string(b), k)
	}
	if c, b, _ := ruf(wege[2], token, seite, nil); c != 200 || !strings.Contains(string(b), "CCCC-CCCC") {
		t.Error("Codes", c, string(b))
	}
	if c, b, _ := ruf(wege[4], token, seite, nil); c != 200 || string(bytes.TrimSpace(b)) != `{"paket":"GEHEIM-_"}` {
		t.Error("Quiz", c, string(b))
	}
	if c, _, _ := ruf("/material/quiz?id=x", token, seite, nil); c != 404 {
		t.Error("unbekanntes Quiz", c)
	}
	if c, _, _ := ruf("/material/codes?blatt=M7-9.9a", token, seite, nil); c != 404 {
		t.Error("Codes zu unbekanntem Blatt", c)
	}
	if c, _, _ := ruf("/material", token, "https://fremd.example", nil); c != 403 {
		t.Error("fremde Webseite", c)
	}
	for _, p := range []string{"geheim.txt", "katalog.json", "codes.json", "../material_test.go", "", "/etc/passwd"} {
		if c, _, _ := ruf("/material/datei?pfad="+url.QueryEscape(p), token, seite, nil); c != 404 {
			t.Error(p, c)
		}
		if c, _, _ := ruf("/material/paket", token, seite, map[string]any{"pfade": []string{blattA, p}}); c != 404 {
			t.Error("Paket", p, c)
		}
	}
	c, b, _ := ruf("/material/paket", token, seite, map[string]any{"pfade": []string{blattB, blattA, blattA}})
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if c != 200 || err != nil || len(z.File) != 2 {
		t.Fatal(c, err)
	}
	r, _ := z.File[1].Open()
	if x, _ := io.ReadAll(r); z.File[1].Name != blattA || string(x) != "%PDF-A" {
		t.Error(z.File[1].Name, string(x))
	}
	echt, err := oeffneMaterial(legeAn(t, `{"format":1,"dateien":[`+blattJSON("a.pdf", pdfMit("A"))+`]}`), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer echt.datei.Close() // Windows löscht keine offenen Dateien
	s.material.Store(echt)
	c, b, k := ruf("/material/datei?pfad=a.pdf", token, seite, nil) // Name und Zeit stehen drin, das Blatt bleibt unverändert
	if c != 200 || !strings.HasPrefix(string(b), pdfMit("A")) || !strings.Contains(string(b), "/HeruntergeladenVon <feff") || !strings.Contains(string(b), "/HeruntergeladenAm (D:20") || k.Get("Content-Length") != itoa(len(b)) {
		t.Error(c, k, string(b))
	}
	if x, y := echt.person(abruf{id: "1", name: "A"}), echt.person(abruf{id: "2", name: "A"}); x == y || len(x) != 24 {
		t.Error("Personen nicht getrennt", x, y)
	}
	s.material.Store(nil) // Server ohne Material, Anmeldung noch gültig
	if c, _, _ := ruf("/material", token, seite, nil); c != 403 {
		t.Error(c)
	}
}

func TestMaterialKaputt(t *testing.T) {
	gut := blattJSON("a.pdf", "%PDF-A")
	for n, ort := range map[string]string{
		"abgebrochen":   legeAn(t, `{"format":1,"dateien":[`+gut),
		"neues Format":  legeAn(t, `{"format":2,"dateien":[]}`),
		"kein JSON":     legeAn(t, "PK"),
		"kein PDF":      legeAn(t, `{"format":1,"dateien":[`+blattJSON("a.pdf", "Hallo Welt")+`]}`),
		"Weg hinaus":    legeAn(t, `{"format":1,"dateien":[`+blattJSON("../a.pdf", "%PDF-A")+`]}`),
		"doppelt":       legeAn(t, `{"format":1,"dateien":[`+gut+","+gut+`]}`),
		"falsche Größe": legeAn(t, `{"format":1,"dateien":[{"pdf":"JVBERi1B","pfad":"a.pdf","groesse":7}]}`),
		"ohne PDF":      legeAn(t, `{"format":1,"dateien":[{"pfad":"a.pdf"}]}`),
		"gibt es nicht": filepath.Join(t.TempDir(), "nichts"),
	} {
		if m, err := oeffneMaterial(ort, t.TempDir()); err == nil {
			m.datei.Close()
			t.Error(n)
		}
	}
}

func TestMaterialSchluessel(t *testing.T) {
	ort := filepath.Join(t.TempDir(), "k")
	a, err := materialSchluessel(ort)
	b, _ := materialSchluessel(ort)
	if err != nil || len(a) != 32 || !bytes.Equal(a, b) {
		t.Error("der Schlüssel muss über Neustarts gleich bleiben", err)
	}
}
