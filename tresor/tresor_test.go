package tresor

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
)

func TestObjekte(t *testing.T) {
	h := NeuerHerausgeber()
	o, b := h.Verschliesse([]byte("%PDF-A"))
	o2, b2 := h.Verschliesse([]byte("%PDF-A"))
	x, _ := h.Verschliesse([]byte("%PDF-B"))
	if o.Name != o2.Name || !bytes.Equal(b, b2) || o.Name == x.Name || bytes.Equal(o.Schluessel, x.Schluessel) {
		t.Error("gleiche Datei, gleiches Objekt")
	}
	if a, _ := NeuerHerausgeber().Verschliesse([]byte("%PDF-A")); a.Name == o.Name {
		t.Error("ein Fremder darf nicht nachprüfen können, ob eine bekannte Datei dabei ist")
	}
	if k, err := o.Oeffne(b); err != nil || string(k) != "%PDF-A" {
		t.Error(err)
	}
	b[0] ^= 1
	if _, err := o.Oeffne(b); err == nil {
		t.Error("beschädigt")
	}
	g, err := LiesHerausgeber(h.String() + "\n")
	if err != nil || !bytes.Equal(g.geheim, h.geheim) {
		t.Error(err)
	}
}

func TestZugangUndSchein(t *testing.T) {
	h, fremd := NeuerHerausgeber(), NeuerHerausgeber()
	z, pub := h.NeuerZugang()
	z2, _ := h.NeuerZugang()
	l, err := LiesZugang(" " + z.String() + "\n")
	if err != nil || l.ID() != z.ID() || z.ID() != ID(pub) {
		t.Fatal(err)
	}
	s, err := h.SchreibSchein(pub, Schein{Name: "Übungsschule", Verzeichnisse: map[string][]byte{"a": {1}}})
	if err != nil || strings.Contains(string(s), "schule") {
		t.Fatal("der Name darf nicht offen dastehen", err)
	}
	if x, err := l.LiesSchein(s); err != nil || x.Name != "Übungsschule" || x.Verzeichnisse["a"][0] != 1 {
		t.Error(x, err)
	}
	if _, err := z2.LiesSchein(s); err == nil {
		t.Error("fremder Zugang")
	}
	if f, _ := fremd.SchreibSchein(pub, Schein{Name: "x"}); f != nil {
		if _, err := l.LiesSchein(f); err == nil {
			t.Error("fremder Herausgeber")
		}
	}
	k := z.String()
	for _, x := range []string{"", "bwm1_", k[:len(k)-1], k[:20] + "x" + k[21:], strings.TrimPrefix(k, "bwm1_")} {
		if _, err := LiesZugang(x); err == nil && x != k {
			t.Error(x)
		}
	}
}

func TestStaendeUndVerzeichnis(t *testing.T) {
	h := NeuerHerausgeber()
	o, _ := h.Verschliesse([]byte("%PDF-A"))
	v := Verzeichnis{&sammlung.Inhalt{Format: 1, Dateien: []sammlung.Eintrag{{Pfad: "a.pdf", Groesse: 6, Summe: summe([]byte("%PDF-A"))}}, Codes: map[string]json.RawMessage{"M7-1.1a": json.RawMessage(`{"alles":"X"}`)}}, map[string]Objekt{summe([]byte("%PDF-A")): o}}
	vo, b, err := h.VerschliesseVerzeichnis(v)
	if err != nil {
		t.Fatal(err)
	}
	if x, err := vo.OeffneVerzeichnis(b); err != nil || x.Objekte[x.Dateien[0].Summe].Name != o.Name || len(x.Codes) != 1 {
		t.Error(err)
	}
	v.Objekte = nil
	vo2, b2, _ := h.VerschliesseVerzeichnis(v)
	if _, err := vo2.OeffneVerzeichnis(b2); err == nil {
		t.Error("Datei ohne Objekt")
	}
	s := h.SchreibStaende(Staende{Format, []Stand{{Nr: 2, Blattwerk: "abc", Verzeichnis: vo.Name}}})
	if x, err := LiesStaende(h.Wer(), s); err != nil || x.Staende[0].Blattwerk != "abc" {
		t.Error(err)
	}
	if _, err := LiesStaende(NeuerHerausgeber().Wer(), s); err == nil {
		t.Error("fremde Unterschrift")
	}
	if z, pub := h.NeuerZugang(); true { // eine Unterschrift gilt nur für ihren Zweck
		f, _ := h.SchreibSchein(pub, Schein{Name: "x"})
		if _, err := LiesStaende(z.Wer, f); err == nil {
			t.Error("Schein als Stand")
		}
	}
}

const altesPDF = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 99 99] >>\nendobj\nxref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000058 00000 n \n0000000115 00000 n \ntrailer\n<< /Size 4 /Root 1 0 R >>\nstartxref\n184\n%%EOF"

func TestKennzeichne(t *testing.T) {
	zeit := time.Date(2027, 7, 1, 22, 30, 5, 0, time.UTC)
	b, err := Kennzeichne([]byte(altesPDF), "Größe (1)", Ausgabe{"Schule „Süd“", "abc123", "Jörg (Test)  Muster", zeit})
	if err != nil || !bytes.HasPrefix(b, []byte(altesPDF)) {
		t.Fatal(err)
	}
	liesInfo(t, b, "Größe (1)", "Ausgestellt für Schule „Süd“. Heruntergeladen von Jörg (Test) Muster am 02.07.2027 um 00:30:05 Uhr")
	if !bytes.Contains(b, []byte("/HeruntergeladenAm (D:20270702003005+02'00')")) {
		t.Error("Zeit fehlt")
	}
	if c, err := Kennzeichne([]byte(altesPDF), "ohne Schule", Ausgabe{Lehrkraft: "A. Muster", Zeit: zeit}); err != nil || bytes.Contains(c, []byte("/Ausgestellt")) {
		t.Error(err)
	} else {
		liesInfo(t, c, "ohne Schule", "Heruntergeladen von A. Muster am")
	}
	if c, err := Kennzeichne(b, "zwei", Ausgabe{Schule: "Andere", ID: "x"}); err != nil { // auch ein zweites Mal
		t.Error(err)
	} else {
		liesInfo(t, c, "zwei", "Ausgestellt für Andere")
	}
	for _, x := range []string{"", "%PDF-", "%PDF-1.4\nstartxref\n999999\n%%EOF", "%PDF-1.4\nstartxref\n3\n%%EOF"} {
		if _, err := Kennzeichne([]byte(x), "", Ausgabe{}); err == nil {
			t.Error(x)
		}
	}
	// echte Blätter, wenn sie daneben liegen (TRESOR_PDFS="datei datei …")
	for _, p := range strings.Fields(os.Getenv("TRESOR_PDFS")) {
		r, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if b, err = Kennzeichne(r, "Titel", Ausgabe{"Schule", "id", "Lehrkraft", zeit}); err != nil {
			t.Error(p, err)
			continue
		}
		liesInfo(t, b, "Titel", "Ausgestellt für Schule. Heruntergeladen von Lehrkraft am")
	}
}

func liesInfo(t *testing.T, b []byte, titel, satz string) {
	t.Helper()
	if _, err := exec.LookPath("pdfinfo"); err != nil {
		return
	}
	p := filepath.Join(t.TempDir(), "a.pdf")
	os.WriteFile(p, b, 0o600)
	a, err := exec.Command("pdfinfo", p).CombinedOutput()
	if s := string(a); err != nil || strings.Contains(s, "Error") || strings.Contains(s, "Warning") || !strings.Contains(s, titel) || !strings.Contains(s, satz) {
		t.Error(err, s)
	}
}
