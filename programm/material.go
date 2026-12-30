package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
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
	"strings"
	"time"
)

// material ist die Sammlung für Lehrkräfte: eine JSON-Datei aus blattwerk-inhalt (werkzeuge/material/sammeln.py), die man beim Start
// mitgibt. Darin steht alles: was es gibt, wie es heißt, die PDFs (base64) und die Lösungscodes. Blattwerk zeigt genau das. Sie ist
// mehrere hundert MB groß, deshalb merkt sich der Server beim Start nur, wo jedes PDF steht, und liest es bei Bedarf aus der Datei.
// Heraus gibt er sie nur an Angemeldete.
type material struct {
	datei      *os.File
	katalog    []byte // alle Angaben ohne die PDFs
	kennung    string // ändert sich mit dem Katalog
	schluessel []byte // damit verschlüsselt der Browser, was er aufhebt
	dateien    map[string]stelle
	codes      map[string]json.RawMessage // Lösungscodes je Blatt
}

type stelle struct{ ab, laenge, groesse int64 }

type eintrag struct {
	Pfad    string `json:"pfad"`
	Fach    string `json:"fach"`
	Klasse  string `json:"klasse"`
	Einheit string `json:"einheit"`
	Blatt   string `json:"blatt"`
	Art     string `json:"art"`
	Titel   string `json:"titel"`
	Groesse int64  `json:"groesse"`
	Summe   string `json:"summe"` // Prüfsumme des PDFs: Bleibt sie gleich, lädt der Browser es nicht noch einmal
	PDF     string `json:"pdf,omitempty"`
}

const materialFormat = 1

// oeffneMaterial liest die Sammlung. Im Ordner liegt der Schlüssel für das, was Browser aufheben. Er bleibt über Neustarts gleich.
func oeffneMaterial(ort, ordner string) (*material, error) {
	f, err := os.Open(ort)
	if err != nil {
		return nil, err
	}
	m := &material{datei: f, dateien: map[string]stelle{}}
	if err = m.lies(); err == nil {
		m.schluessel, err = materialSchluessel(filepath.Join(ordner, "material.schluessel"))
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return m, nil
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

func (m *material) lies() error {
	rest, stellen, err := ohnePDFs(bufio.NewReaderSize(m.datei, 1<<20))
	if err != nil {
		return err
	}
	var x struct {
		Format  int                        `json:"format"`
		Stand   string                     `json:"stand"`
		Arten   json.RawMessage            `json:"arten,omitempty"` // Namen und Reihenfolge, versteht nur Blattwerk
		Dateien []eintrag                  `json:"dateien"`
		Codes   map[string]json.RawMessage `json:"codes,omitempty"`
	}
	if err := json.Unmarshal(rest, &x); err != nil {
		return fmt.Errorf("das ist keine Materialsammlung: %w", err)
	}
	if x.Format != materialFormat {
		return fmt.Errorf("die Sammlung hat Format %d, dieser Server versteht %d", x.Format, materialFormat)
	}
	for i := range x.Dateien {
		e := &x.Dateien[i]
		n, err := strconv.Atoi(e.PDF)
		if err != nil || n >= len(stellen) {
			return fmt.Errorf("%q hat kein PDF", e.Pfad)
		}
		s := stellen[n]
		if s, err = m.pruefe(s); err != nil || s.groesse != e.Groesse {
			return fmt.Errorf("%q ist beschädigt", e.Pfad)
		}
		if _, da := m.dateien[e.Pfad]; da || !fs.ValidPath(e.Pfad) {
			return fmt.Errorf("%q: Der Name ist doppelt oder ungültig", e.Pfad)
		}
		if e.PDF = ""; e.Summe == "" {
			h := sha256.New()
			if _, err := io.Copy(h, m.pdf(s)); err != nil {
				return fmt.Errorf("%q ist beschädigt", e.Pfad)
			}
			e.Summe = hex.EncodeToString(h.Sum(nil))
		}
		m.dateien[e.Pfad] = s
	}
	m.codes, x.Codes = x.Codes, nil
	if m.katalog, err = json.Marshal(x); err != nil {
		return err
	}
	k := sha256.Sum256(m.katalog)
	m.kennung = hex.EncodeToString(k[:])
	return nil
}

// ohnePDFs geht einmal schnell durch das JSON und lässt die Werte aller Felder „pdf“ aus. An ihrer Stelle steht dann eine Nummer:
// der Platz in der Liste der Fundstellen. So liegen die PDFs nie im Arbeitsspeicher.
func ohnePDFs(r *bufio.Reader) (rest []byte, stellen []stelle, err error) {
	var pos int64
	lies := func(behalte bool) (n int64, ungerade bool, err error) { // bis zum nächsten Anführungszeichen, auch über den Puffer hinaus
		for {
			b, err := r.ReadSlice('"')
			n += int64(len(b))
			if behalte {
				rest = append(rest, b...)
			}
			if len(rest) > 100<<20 {
				return n, false, errors.New("die Datei ist zu groß oder keine Materialsammlung")
			}
			if err != bufio.ErrBufferFull {
				i := len(b) - 1
				for i > 0 && b[i-1] == '\\' {
					i--
				}
				return n, (len(b)-1-i)%2 == 1, err
			}
		}
	}
	vorher := "" // letzter Text, wenn er ein Feldname sein könnte
	for {
		ab := len(rest)
		n, _, err := lies(true)
		pos += n
		if err == io.EOF {
			return rest, stellen, nil
		}
		if err != nil {
			return nil, nil, err
		}
		pdf := vorher == "pdf" && strings.TrimSpace(string(rest[ab:len(rest)-1])) == ":"
		anfang, laenge, start := pos, int64(0), len(rest)
		for weiter := true; weiter; { // ein Text endet am ersten Anführungszeichen ohne \ davor
			var n int64
			if n, weiter, err = lies(!pdf); err != nil {
				return nil, nil, errors.New("die Datei bricht mitten im Text ab")
			}
			laenge += n
		}
		pos += laenge
		if vorher = ""; pdf {
			rest = append(strconv.AppendInt(rest, int64(len(stellen)), 10), '"')
			stellen = append(stellen, stelle{ab: anfang, laenge: laenge - 1})
		} else if laenge == 4 {
			vorher = string(rest[start : len(rest)-1])
		}
	}
}

// pruefe bestimmt die Größe und sieht nach, ob dort wirklich ein PDF steht.
func (m *material) pruefe(s stelle) (stelle, error) {
	if s.laenge < 8 || s.laenge%4 != 0 {
		return s, errors.New("kein base64")
	}
	b := make([]byte, 12)
	if _, err := m.datei.ReadAt(b[:8], s.ab); err != nil {
		return s, err
	}
	if _, err := m.datei.ReadAt(b[8:], s.ab+s.laenge-4); err != nil {
		return s, err
	}
	s.groesse = s.laenge/4*3 - int64(bytes.Count(b[8:], []byte("=")))
	if k, err := base64.StdEncoding.DecodeString(string(b[:8])); err != nil || !bytes.HasPrefix(k, []byte("%PDF-")) {
		return s, errors.New("kein PDF")
	}
	return s, nil
}

func (m *material) pdf(s stelle) io.Reader {
	return base64.NewDecoder(base64.StdEncoding, io.NewSectionReader(m.datei, s.ab, s.laenge))
}

// bediene liefert /material/stand (Kennung des Katalogs und Schlüssel für das, was der Browser aufhebt), /material (Katalog), /material/datei?pfad=… (eine Datei), /material/paket (mehrere als ZIP)
// und /material/codes?blatt=M7-2.3a (Lösungscodes eines Blatts, damit die Lehrkraft Aufgaben auf der Website öffnen kann).
func (m *material) bediene(r http.ResponseWriter, q *http.Request) {
	switch q.URL.Path {
	case "/material/stand":
		gib(r, map[string]any{"kennung": m.kennung, "schluessel": m.schluessel})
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
	case "/material/datei":
		p := q.URL.Query().Get("pfad")
		s, da := m.dateien[p]
		if !da {
			sag(r, 404, "Diese Datei gibt es hier nicht")
			return
		}
		h := r.Header()
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(path.Base(p)))
		h.Set("Content-Length", strconv.FormatInt(s.groesse, 10))
		io.Copy(r, m.pdf(s))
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
				_, err = io.Copy(w, m.pdf(m.dateien[p]))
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
