package main

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
	"github.com/tna76874/blattwerk-treffpunkt/tresor"
)

// material ist die Sammlung für Lehrkräfte: was es gibt, wie es heißt, die PDFs und die Lösungscodes. Blattwerk zeigt genau das.
// Sie kommt aus dem verschlüsselten Material-Repo (quelle.go), aus einer Datei material.json, die man beim Start mitgibt, oder aus der
// Ablage, in die das Pflegeprogramm schreibt (pflege.go). Sie ist über 1 GB groß, deshalb bleiben die PDFs auf der Platte. Heraus gibt der Server sie nur an Angemeldete.
type material struct {
	katalog    []byte // alle Angaben ohne die PDFs
	kennung    string // ändert sich mit dem Katalog
	schluessel []byte // damit verschlüsselt der Browser, was er aufhebt
	dateien    map[string]sammlung.Eintrag
	codes      map[string]json.RawMessage // Lösungscodes je Blatt
	quizze     []sammlung.Quiz            // Quizrunden mit Inhalt

	datei  *os.File // material.json, sonst nil
	stelle map[string]sammlung.Stelle
	ablage string // Ordner mit <Prüfsumme>.pdf

	quelle  *quelle                  // Material-Repo, sonst nil
	objekte map[string]tresor.Objekt // je Prüfsumme
	fuer    string                   // für wen der Schlüssel ausgestellt ist
}

// oeffneMaterial liest material.json. Im Ordner liegt der Schlüssel für das, was Browser aufheben. Er bleibt über Neustarts gleich.
func oeffneMaterial(ort, ordner string) (*material, error) {
	f, err := os.Open(ort)
	if err != nil {
		return nil, err
	}
	x, wo, err := sammlung.Lies(f)
	var m *material
	if err == nil {
		m, err = neuesMaterial(x, ordner)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	m.datei, m.stelle = f, wo
	return m, nil
}

func neuesMaterial(x *sammlung.Inhalt, ordner string) (*material, error) {
	m := &material{dateien: map[string]sammlung.Eintrag{}, codes: x.Codes, quizze: x.Quizze}
	for _, e := range x.Dateien {
		m.dateien[e.Pfad] = e
	}
	ohne := *x
	ohne.Codes = nil
	ohne.Quizze = nil
	for _, q := range x.Quizze { // die Prüfsumme ändert die Kennung, wenn sich nur der Inhalt eines Quiz ändert
		s := sha256.Sum256([]byte(q.Paket))
		q.Paket, q.Summe = "", hex.EncodeToString(s[:8])
		ohne.Quizze = append(ohne.Quizze, q)
	}
	var err error
	if m.katalog, err = json.Marshal(ohne); err != nil {
		return nil, err
	}
	k := sha256.Sum256(m.katalog)
	m.kennung = hex.EncodeToString(k[:])
	m.schluessel, err = materialSchluessel(filepath.Join(ordner, "material.schluessel"))
	return m, err
}

// abruf ist die angemeldete Lehrkraft, die gerade etwas holt. Name und Zeit stehen danach im PDF.
type abruf struct {
	id, name string
	zeit     time.Time
}

// person trennt im Browser, was verschiedene Personen geladen haben. Aus ihr lässt sich niemand erraten.
func (m *material) person(a abruf) string {
	h := hmac.New(sha256.New, m.schluessel)
	h.Write([]byte("person|" + a.id + "|" + a.name))
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func pdfTitel(e sammlung.Eintrag) string {
	if e.Blatt != "" {
		return e.Blatt + " " + e.Titel
	}
	return e.Titel
}

// roh öffnet ein PDF aus material.json oder der Ablage, wie es dort liegt: ohne Namen und passend zu seiner Prüfsumme.
func (m *material) roh(e sammlung.Eintrag) (io.ReadCloser, error) {
	if m.datei != nil {
		return io.NopCloser(m.stelle[e.Pfad].PDF(m.datei)), nil
	}
	return os.Open(filepath.Join(m.ablage, e.Summe+".pdf"))
}

// pdf öffnet ein PDF der Sammlung, trägt ein, wer es lädt, und nennt seine Länge.
func (m *material) pdf(ctx context.Context, e sammlung.Eintrag, wer abruf) (io.ReadCloser, int64, error) {
	if m.quelle != nil {
		b, err := m.quelle.pdf(ctx, m, e, wer)
		return leser(b), int64(len(b)), err
	}
	f, err := m.roh(e)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, 0, err
	}
	if k, err := tresor.Kennzeichne(b, pdfTitel(e), tresor.Ausgabe{Lehrkraft: wer.name, Zeit: wer.zeit}); err == nil {
		b = k
	} else { // eine selbst zusammengestellte Sammlung darf ungewöhnliche PDFs enthalten, die Lehrkraft bekommt sie trotzdem
		fmt.Println("Material:", e.Pfad, err)
	}
	return leser(b), int64(len(b)), nil
}

func materialSchluessel(ort string) ([]byte, error) {
	b, err := os.ReadFile(ort)
	if errors.Is(err, fs.ErrNotExist) {
		b = make([]byte, 32)
		rand.Read(b)
		err = os.WriteFile(ort, b, 0o600)
	}
	if err == nil && len(b) != 32 {
		err = fmt.Errorf("%s ist beschädigt. Lösche die Datei, der Server legt sie neu an", ort)
	}
	return b, err
}

// bediene liefert /material/stand (Kennung des Katalogs und Schlüssel für das, was der Browser aufhebt), /material (Katalog), /material/datei?pfad=… (eine Datei), /material/paket (mehrere als ZIP)
// /material/quiz?id=… (Inhalt einer Quizrunde für Drehmoment) und /material/codes?blatt=M7-2.3a (Lösungscodes eines Blatts, damit die Lehrkraft Aufgaben auf der Website öffnen kann).
func (m *material) bediene(r http.ResponseWriter, q *http.Request, wer abruf) {
	switch q.URL.Path {
	case "/material/stand":
		gib(r, map[string]any{"kennung": m.kennung, "schluessel": m.schluessel, "fuer": m.fuer, "person": m.person(wer)})
	case "/material":
		r.Header().Set("Content-Type", "application/json")
		r.Write(m.katalog)
	case "/material/codes":
		c := m.codes[q.URL.Query().Get("blatt")]
		if c == nil {
			sag(r, 404, "Zu diesem Blatt kennt der Server keine Codes")
			return
		}
		r.Header().Set("Content-Type", "application/json")
		r.Write(c)
	case "/material/quiz":
		id := q.URL.Query().Get("id")
		i := slices.IndexFunc(m.quizze, func(z sammlung.Quiz) bool { return z.ID == id })
		if i < 0 {
			sag(r, 404, "Dieses Quiz gibt es nicht mehr. Lade die Seite neu")
			return
		}
		gib(r, map[string]any{"paket": m.quizze[i].Paket})
	case "/material/datei":
		p := q.URL.Query().Get("pfad")
		e, da := m.dateien[p]
		if !da {
			sag(r, 404, "Diese Datei gibt es hier nicht")
			return
		}
		http.NewResponseController(r).SetWriteDeadline(time.Time{}) // beim ersten Mal kommt die Datei erst aus dem Material-Repo
		f, n, err := m.pdf(q.Context(), e, wer)
		if err != nil && m.quelle != nil {
			fmt.Println("Material:", p, err)
			sag(r, 502, "Diese Datei lässt sich gerade nicht holen. Versuche es in ein paar Minuten noch einmal")
			return
		}
		if err != nil {
			sag(r, 404, "Diese Datei gibt es nicht mehr. Lade die Seite neu")
			return
		}
		defer f.Close()
		h := r.Header()
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(path.Base(p)))
		h.Set("Content-Length", strconv.FormatInt(n, 10))
		io.Copy(r, f)
	case "/material/paket":
		if !nurJSON(r, q) {
			return
		}
		var x struct {
			Pfade []string `json:"pfade"`
		}
		if json.NewDecoder(http.MaxBytesReader(r, q.Body, 2<<20)).Decode(&x) != nil || len(x.Pfade) == 0 {
			sag(r, 400, "Das habe ich nicht verstanden")
			return
		}
		http.NewResponseController(r).SetReadDeadline(time.Time{}) // der Rumpf ist da, das Herunterladen darf dauern
		slices.Sort(x.Pfade)
		x.Pfade = slices.Compact(x.Pfade)
		for _, p := range x.Pfade {
			if _, da := m.dateien[p]; !da {
				sag(r, 404, "Eine der Dateien gibt es hier nicht. Lade die Seite neu")
				return
			}
		}
		r.Header().Set("Content-Type", "application/zip")
		z := zip.NewWriter(r)
		for _, p := range x.Pfade {
			// Verkleinern lohnt bei PDFs nicht
			w, err := z.CreateHeader(&zip.FileHeader{Name: p, Method: zip.Store, Modified: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
			if err == nil {
				var f io.ReadCloser
				if f, _, err = m.pdf(q.Context(), m.dateien[p], wer); err == nil {
					_, err = io.Copy(w, f)
					f.Close()
				}
			}
			if err != nil {
				panic(http.ErrAbortHandler) // bricht ab, damit niemand eine halbe ZIP-Datei für vollständig hält
			}
		}
		z.Close()
	default:
		sag(r, 404, "Das gibt es hier nicht")
	}
}
