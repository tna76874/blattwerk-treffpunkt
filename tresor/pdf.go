package tresor

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // das Docker-Image bringt keine Zeitzonen mit
	"unicode/utf16"
)

var (
	startRe  = regexp.MustCompile(`startxref\s+(\d+)\s+%%EOF\s*$`)
	objektRe = regexp.MustCompile(`^\s*\d+\s+\d+\s+obj\s*`)
	groesse  = regexp.MustCompile(`/Size\s+(\d+)`)
	wurzel   = regexp.MustCompile(`/Root\s+(\d+\s+\d+\s+R)`)
	kennung  = regexp.MustCompile(`/ID\s*(\[\s*<[0-9A-Fa-f\s]*>\s*<[0-9A-Fa-f\s]*>\s*\])`)
)

func pdfText(s string) string {
	b := []byte{0xfe, 0xff}
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.BigEndian.AppendUint16(b, u)
	}
	return "<" + hex.EncodeToString(b) + ">"
}

// Ausgabe sagt, für welche Schule ein PDF ausgestellt ist und wer es wann geladen hat. Was leer ist, fehlt im PDF.
type Ausgabe struct {
	Schule, ID string
	Lehrkraft  string
	Zeit       time.Time
}

// Ort ist die Zeitzone der Angaben im PDF.
var Ort = func() *time.Location {
	o, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		return time.UTC
	}
	return o
}()

// angaben schreibt die Ausgabe als Satz und als eigene Felder.
func (a Ausgabe) angaben() (satz, felder string) {
	var teile []string
	if a.Schule != "" {
		teile = append(teile, "Ausgestellt für "+a.Schule)
		felder += " /AusgestelltFuer " + pdfText(a.Schule) + " /AusgestelltID (" + a.ID + ")"
	}
	if a.Lehrkraft != "" {
		n := []rune(strings.Join(strings.Fields(a.Lehrkraft), " "))
		name, z := string(n[:min(len(n), 120)]), a.Zeit.In(Ort)
		teile = append(teile, fmt.Sprintf("Heruntergeladen von %s am %s Uhr", name, z.Format("02.01.2006 um 15:04:05")))
		o := z.Format("-0700")
		felder += " /HeruntergeladenVon " + pdfText(name) + " /HeruntergeladenAm (D:" + z.Format("20060102150405") + o[:3] + "'" + o[3:] + "')"
	}
	return strings.Join(teile, ". "), felder
}

// Kennzeichne trägt in die Metadaten eines PDFs ein, für wen es ausgestellt ist und wer es geladen hat. Das Vorhandene bleibt Byte für Byte stehen, die neuen
// Angaben kommen ans Ende, wie es das Format für Änderungen vorsieht.
func Kennzeichne(pdf []byte, titel string, a Ausgabe) ([]byte, error) {
	fehler := func(was string) error { return errors.New("in dieses PDF lässt sich nichts eintragen: " + was) }
	ende := pdf[max(0, len(pdf)-200):]
	m := startRe.FindSubmatch(ende)
	if m == nil {
		return nil, fehler("es hat kein Ende")
	}
	ort, err := strconv.Atoi(string(m[1]))
	if err != nil || ort <= 0 || ort >= len(pdf) {
		return nil, fehler("die Tabelle fehlt")
	}
	t := pdf[ort:]
	tabelle := bytes.HasPrefix(t, []byte("xref"))
	if tabelle {
		i := bytes.Index(t, []byte("trailer"))
		if i < 0 {
			return nil, fehler("der Schluss fehlt")
		}
		t = t[i+len("trailer"):]
	} else if k := objektRe.Find(t); k != nil {
		t = t[len(k):]
		i := bytes.Index(t, []byte("stream"))
		if i < 0 {
			return nil, fehler("die Tabelle ist beschädigt")
		}
		t = t[:i]
	} else {
		return nil, fehler("die Tabelle ist beschädigt")
	}
	g, w := groesse.FindSubmatch(t), wurzel.FindSubmatch(t)
	if g == nil || w == nil {
		return nil, fehler("Angaben fehlen")
	}
	if bytes.Contains(t, []byte("/Encrypt")) {
		return nil, fehler("es ist verschlüsselt")
	}
	n, err := strconv.Atoi(string(g[1]))
	if err != nil || n < 1 || n > 8_000_000 {
		return nil, fehler("die Größe stimmt nicht")
	}
	aus := bytes.NewBuffer(make([]byte, 0, len(pdf)+2048))
	aus.Write(pdf)
	if pdf[len(pdf)-1] != '\n' {
		aus.WriteByte('\n')
	}
	info := aus.Len()
	satz, felder := a.angaben()
	worte := satz
	if a.ID != "" {
		worte += ", " + a.ID
	}
	fmt.Fprintf(aus, "%d 0 obj\n<< /Title %s /Subject %s /Keywords %s /Creator (Blattwerk)%s >>\nendobj\n",
		n, pdfText(titel), pdfText(satz), pdfText(worte), felder)
	neu := aus.Len()
	rest := fmt.Sprintf("/Root %s /Info %d 0 R /Prev %d", w[1], n, ort)
	if k := kennung.FindSubmatch(t); k != nil {
		rest += " /ID " + string(k[1])
	}
	if tabelle {
		fmt.Fprintf(aus, "xref\n%d 1\n%010d 00000 n \ntrailer\n<< /Size %d %s >>\n", n, info, n+1, rest)
	} else {
		var b []byte
		for _, o := range []int{info, neu} {
			b = append(b, 1)
			b = binary.BigEndian.AppendUint64(b, uint64(o))
			b = append(b, 0)
		}
		fmt.Fprintf(aus, "%d 0 obj\n<< /Type /XRef /Size %d /Index [%d 2] /W [1 8 1] /Length %d %s >>\nstream\n", n+1, n+2, n, len(b), rest)
		aus.Write(b)
		aus.WriteString("\nendstream\nendobj\n")
	}
	fmt.Fprintf(aus, "startxref\n%d\n%%%%EOF\n", neu)
	return aus.Bytes(), nil
}
