// Package sammlung liest die Materialsammlung material.json aus blattwerk-inhalt (werkzeuge/material/sammeln.py). Server und
// Pflegeprogramm benutzen dasselbe.
package sammlung

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

const (
	Format    = 1
	MaxAngabe = 64 << 20  // alle Angaben ohne die PDFs
	MaxDatei  = 500 << 20 // ein PDF
	MaxAlles  = 20 << 30  // alle zusammen
	MaxPaket  = 64 << 10  // ein Quiz, es muss in einen Link passen
)

type Eintrag struct {
	Pfad    string `json:"pfad"`
	Fach    string `json:"fach"`
	Klasse  string `json:"klasse"`
	Einheit string `json:"einheit"`
	Blatt   string `json:"blatt"`
	Art     string `json:"art"`
	Titel   string `json:"titel"`
	Groesse int64  `json:"groesse"`
	Summe   string `json:"summe"` // Prüfsumme des PDFs: Bleibt sie gleich, wird es nicht noch einmal übertragen
	PDF     string `json:"pdf,omitempty"`
}

// Quiz ist eine Quizrunde für Drehmoment zu einem Blatt oder, ohne Blatt, zu einer ganzen Einheit. Im Katalog steht statt des Pakets nur
// dessen Prüfsumme, den Inhalt holt Blattwerk erst beim Öffnen.
type Quiz struct {
	ID      string `json:"id"`
	Fach    string `json:"fach"`
	Klasse  string `json:"klasse"`
	Einheit string `json:"einheit"`
	Blatt   string `json:"blatt"`
	Runde   string `json:"runde"`
	Name    string `json:"name"`
	Titel   string `json:"titel"`
	Fragen  int    `json:"fragen"`
	Paket   string `json:"paket,omitempty"` // base64url, der Teil des Links hinter z=
	Summe   string `json:"summe,omitempty"`
}

// Inhalt ist die Sammlung ohne die PDFs selbst.
type Inhalt struct {
	Format  int                        `json:"format"`
	Stand   string                     `json:"stand"`
	Arten   json.RawMessage            `json:"arten,omitempty"` // Namen und Reihenfolge, versteht nur Blattwerk
	Dateien []Eintrag                  `json:"dateien"`
	Codes   map[string]json.RawMessage `json:"codes,omitempty"`
	Quizze  []Quiz                     `json:"quizze,omitempty"` // fehlt in älteren Sammlungen
}

// Stelle sagt, wo in der Datei ein PDF (base64) steht.
type Stelle struct{ ab, laenge, Groesse int64 }

func (s Stelle) PDF(f io.ReaderAt) io.Reader {
	return base64.NewDecoder(base64.StdEncoding, io.NewSectionReader(f, s.ab, s.laenge))
}

// Lies geht die Datei einmal durch und merkt sich je Pfad, wo das PDF steht. Sie ist über 1 GB groß, die PDFs bleiben auf der Platte.
func Lies(f *os.File) (*Inhalt, map[string]Stelle, error) {
	rest, stellen, err := ohnePDFs(bufio.NewReaderSize(f, 1<<20))
	if err != nil {
		return nil, nil, err
	}
	x, err := deute(rest)
	if err != nil {
		return nil, nil, err
	}
	wo := map[string]Stelle{}
	for i := range x.Dateien {
		e := &x.Dateien[i]
		n, err := strconv.Atoi(e.PDF)
		if err != nil || n < 0 || n >= len(stellen) {
			return nil, nil, fmt.Errorf("%q hat kein PDF", e.Pfad)
		}
		s, err := stellen[n].pruefe(f)
		if err != nil || s.Groesse != e.Groesse {
			return nil, nil, fmt.Errorf("%q ist beschädigt", e.Pfad)
		}
		if e.PDF = ""; e.Summe == "" {
			h := sha256.New()
			if _, err := io.Copy(h, s.PDF(f)); err != nil {
				return nil, nil, fmt.Errorf("%q ist beschädigt", e.Pfad)
			}
			e.Summe = hex.EncodeToString(h.Sum(nil))
		}
		wo[e.Pfad] = s
	}
	return x, wo, x.pruefe()
}

// LiesAngaben liest eine Sammlung ohne PDFs, wie sie das Pflegeprogramm schickt und der Server ablegt.
func LiesAngaben(b []byte) (*Inhalt, error) {
	x, err := deute(b)
	if err != nil {
		return nil, err
	}
	for i := range x.Dateien {
		x.Dateien[i].PDF = ""
	}
	return x, x.pruefe()
}

func deute(b []byte) (*Inhalt, error) {
	x := &Inhalt{}
	if err := json.Unmarshal(b, x); err != nil {
		return nil, fmt.Errorf("das ist keine Materialsammlung: %w", err)
	}
	if x.Format != Format {
		return nil, fmt.Errorf("die Sammlung hat Format %d, dieses Programm versteht %d", x.Format, Format)
	}
	return x, nil
}

func (x *Inhalt) pruefe() error {
	pfade, summen, alles := map[string]bool{}, map[string]int64{}, int64(0)
	for _, e := range x.Dateien {
		if pfade[e.Pfad] || !fs.ValidPath(e.Pfad) || e.Pfad == "." || strings.ContainsAny(e.Pfad, "\\\x00") {
			return fmt.Errorf("%q: Der Name ist doppelt oder ungültig", e.Pfad)
		}
		pfade[e.Pfad] = true
		g, da := summen[e.Summe]
		if !IstSumme(e.Summe) || e.Groesse < 5 || e.Groesse > MaxDatei || da && g != e.Groesse {
			return fmt.Errorf("%q ist beschädigt", e.Pfad)
		}
		if summen[e.Summe] = e.Groesse; !da {
			alles += e.Groesse
		}
	}
	quizze := map[string]bool{}
	for _, q := range x.Quizze {
		if q.ID == "" || quizze[q.ID] {
			return fmt.Errorf("Quiz %q: Der Name ist doppelt oder leer", q.ID)
		}
		quizze[q.ID] = true
		if _, err := base64.RawURLEncoding.DecodeString(q.Paket); err != nil || q.Paket == "" || len(q.Paket) > MaxPaket || strings.ContainsAny(q.Paket, "\r\n") {
			return fmt.Errorf("Quiz %q ist beschädigt", q.ID)
		}
	}
	if alles > MaxAlles {
		return errors.New("die Sammlung ist zu groß")
	}
	return nil
}

// IstSumme: SHA-256 in kleinen Hexziffern. Daraus wird ein Dateiname, deshalb genau.
func IstSumme(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

// ohnePDFs geht einmal schnell durch das JSON und lässt die Werte aller Felder „pdf“ aus. An ihrer Stelle steht dann eine Nummer:
// der Platz in der Liste der Fundstellen. So liegen die PDFs nie im Arbeitsspeicher.
func ohnePDFs(r *bufio.Reader) (rest []byte, stellen []Stelle, err error) {
	var pos int64
	lies := func(behalte bool) (n int64, ungerade bool, err error) { // bis zum nächsten Anführungszeichen, auch über den Puffer hinaus
		for {
			b, err := r.ReadSlice('"')
			n += int64(len(b))
			if behalte {
				rest = append(rest, b...)
			}
			if len(rest) > MaxAngabe {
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
			stellen = append(stellen, Stelle{ab: anfang, laenge: laenge - 1})
		} else if laenge == 4 {
			vorher = string(rest[start : len(rest)-1])
		}
	}
}

// pruefe bestimmt die Größe und sieht nach, ob dort wirklich ein PDF steht.
func (s Stelle) pruefe(f io.ReaderAt) (Stelle, error) {
	if s.laenge < 8 || s.laenge%4 != 0 {
		return s, errors.New("kein base64")
	}
	b := make([]byte, 12)
	if _, err := f.ReadAt(b[:8], s.ab); err != nil {
		return s, err
	}
	if _, err := f.ReadAt(b[8:], s.ab+s.laenge-4); err != nil {
		return s, err
	}
	s.Groesse = s.laenge/4*3 - int64(bytes.Count(b[8:], []byte("=")))
	if k, err := base64.StdEncoding.DecodeString(string(b[:8])); err != nil || !bytes.HasPrefix(k, []byte("%PDF-")) {
		return s, errors.New("kein PDF")
	}
	return s, nil
}
