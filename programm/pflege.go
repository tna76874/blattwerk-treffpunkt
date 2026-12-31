package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
)

// Pflege: das Material im Betrieb erneuern, mit dem Programm blattwerk-pflege (Ordner pflege/).
//
//  1. Anmelden mit OIDC, nur wer in TREFF_PFLEGE steht. Das ergibt ein Token, das nur für die nächsten beiden Schritte taugt.
//  2. /pflege/beginn: Der Server schreibt einen Einmalschlüssel in sein Protokoll. Wer ihn abtippt, kommt also an den Server heran.
//  3. /pflege/schluessel: tauscht ihn gegen das Token für einen einzigen Durchlauf. Anmeldung und Schlüssel sind damit verbraucht.
//  4. /pflege/plan: alle Angaben mit Prüfsummen. Der Server antwortet, welche PDFs ihm fehlen.
//  5. /pflege/datei: nur diese PDFs. Was angekommen ist, gilt alle paar Sekunden, ohne Neustart, und bleibt auch nach einem Abbruch.
//  6. /pflege/fertig: Alles ist da. Erst jetzt fällt weg, was in der neuen Sammlung nicht mehr steht.
//
// Man darf das beliebig oft wiederholen: Es geht dort weiter, wo es aufgehört hat, und am Ende steht genau die neue Sammlung da.
//
// Die Ablage ist der Ordner material/: jedes PDF unter seiner Prüfsumme, dazu katalog.json.
const (
	pflegeAnmeldung   = 15 * time.Minute
	pflegeSchluessel  = 10 * time.Minute
	pflegeRuhe        = 30 * time.Minute // so lange darf ein Durchlauf stillstehen
	pflegeVersuche    = 5
	pflegeAnfragen    = 10 // Schlüssel je Anmeldung
	pflegeStillstand  = 30 * time.Second
	schluesselZeichen = "23456789CFHJKMPRTVWXY" // ohne Selbstlaute und Verwechselbares
)

type pflege struct {
	wer      []string // einzelne Adressen, der Anmeldedienst muss sie als geprüft melden
	ordner   string
	log      io.Writer
	jetzt    func() time.Time
	takt     time.Duration // so oft gilt Angekommenes
	nachlauf time.Duration // so lange bleiben ersetzte PDFs noch liegen

	schreibt sync.Mutex // Es übernimmt immer nur einer

	mu       sync.Mutex
	zugaenge map[string]*pflegezugang // Hash des Tokens
	lauf     *pflegelauf              // höchstens einer
}

type pflegezugang struct {
	bis, schluesselBis time.Time
	schluessel         string // Hash, leer: keiner offen
	nummer             string
	versuche, anfragen int
}

type pflegelauf struct {
	token  string // Hash
	bis    time.Time
	inhalt *sammlung.Inhalt
	fehlt  map[string]int64 // Prüfsumme und Größe
	stand  string           // "", "arbeitet", "fertig"
	fehler error

	arbeiter bool
	etwas    bool // seit der letzten Übernahme ist etwas dazugekommen
	weck     chan struct{}
}

func neuePflege(ordner string, wer []string) *pflege {
	return &pflege{wer: wer, ordner: ordner, log: os.Stdout, jetzt: time.Now, takt: 10 * time.Second, nachlauf: 10 * time.Minute, zugaenge: map[string]*pflegezugang{}}
}

func ablageIn(ordner string) string { return filepath.Join(ordner, "material") }

func zufall(n int) string {
	b, aus := make([]byte, 1), make([]byte, 0, n)
	for len(aus) < n {
		rand.Read(b)
		if int(b[0]) < 256/len(schluesselZeichen)*len(schluesselZeichen) { // jedes Zeichen gleich oft
			aus = append(aus, schluesselZeichen[int(b[0])%len(schluesselZeichen)])
		}
	}
	return string(aus)
}

// blank: Bindestriche, Leerzeichen und Großschreibung sind beim Abtippen egal.
func blank(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, strings.ToUpper(s))
}

func gleich(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *oeffentlich) bedienePflege(r http.ResponseWriter, q *http.Request) {
	r.Header().Set("Cache-Control", "no-store")
	p := s.pflege
	if p == nil {
		sag(r, 404, "Auf diesem Server ist die Pflege des Materials nicht eingeschaltet (TREFF_PFLEGE)")
		return
	}
	if q.Header.Get("Origin") != "" {
		sag(r, 403, "Webseiten dürfen das nicht, nimm das Programm blattwerk-pflege")
		return
	}
	if q.URL.Path == "/pflege/anmelden" {
		n, err := strconv.Atoi(q.URL.Query().Get("anschluss"))
		pruef := q.URL.Query().Get("pruef")
		if q.Method != http.MethodGet || err != nil || n < 1024 || n > 65535 || len(pruef) != 43 {
			sag(r, 400, "Das habe ich nicht verstanden")
			return
		}
		s.zumDienst(r, q, lauf{Pruef: pruef, Anschluss: n})
		return
	}
	if q.Method != http.MethodPost {
		sag(r, 405, "Nur mit POST")
		return
	}
	token := hash(strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer "))
	switch q.URL.Path {
	case "/pflege/schein":
		if w, ok := s.loeseEin(r, q, true); ok {
			t := geheim()
			p.mu.Lock()
			p.raeumeAuf()
			p.zugaenge[hash(t)] = &pflegezugang{bis: p.jetzt().Add(pflegeAnmeldung)}
			p.mu.Unlock()
			gib(r, map[string]any{"token": t, "wer": w.name})
		}
	case "/pflege/beginn":
		p.beginn(r, token)
	case "/pflege/schluessel":
		p.oeffne(r, q, token)
	case "/pflege/plan", "/pflege/datei", "/pflege/fertig":
		p.mu.Lock()
		l := p.lauf
		ok := l != nil && gleich(l.token, token) && p.jetzt().Before(l.bis)
		if ok {
			l.bis = p.jetzt().Add(pflegeRuhe)
		}
		p.mu.Unlock()
		if !ok {
			sag(r, 401, "Dieser Durchlauf gilt nicht mehr. Fang neu an, was schon übertragen ist, bleibt")
			return
		}
		switch q.URL.Path {
		case "/pflege/plan":
			p.plane(r, q, l, s)
		case "/pflege/datei":
			p.nimm(r, q, l)
		default:
			p.schliesseAb(r, l)
		}
	default:
		sag(r, 404, "Das gibt es hier nicht")
	}
}

// raeumeAuf entfernt Abgelaufenes, das Schloss muss zu sein.
func (p *pflege) raeumeAuf() {
	for k, z := range p.zugaenge {
		if p.jetzt().After(z.bis) {
			delete(p.zugaenge, k)
		}
	}
}

func (p *pflege) beginn(r http.ResponseWriter, token string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.raeumeAuf()
	z := p.zugaenge[token]
	if z == nil {
		sag(r, 401, "Bitte melde dich an")
		return
	}
	if z.anfragen++; z.anfragen > pflegeAnfragen {
		delete(p.zugaenge, token)
		sag(r, 429, "Zu viele Schlüssel angefragt. Melde dich neu an")
		return
	}
	k := zufall(12)
	z.schluessel, z.schluesselBis, z.versuche, z.nummer = hash(k), p.jetzt().Add(pflegeSchluessel), 0, zufall(4)
	z.bis = p.jetzt().Add(pflegeAnmeldung)
	fmt.Fprintf(p.log, "Material aktualisieren, Vorgang %s: Einmalschlüssel %s-%s-%s (gilt einmal, %d Minuten)\n", z.nummer, k[:4], k[4:8], k[8:], int(pflegeSchluessel.Minutes()))
	gib(r, map[string]any{"vorgang": z.nummer, "minuten": int(pflegeSchluessel.Minutes())})
}

func (p *pflege) oeffne(r http.ResponseWriter, q *http.Request, token string) {
	var x struct {
		Schluessel string `json:"schluessel"`
	}
	if !nurJSON(r, q) || !liesJSON(r, q, &x) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.raeumeAuf()
	z := p.zugaenge[token]
	switch {
	case z == nil:
		sag(r, 401, "Bitte melde dich an")
	case z.schluessel == "" || p.jetzt().After(z.schluesselBis):
		z.schluessel = ""
		sag(r, 410, "Der Schlüssel gilt nicht mehr, frag einen neuen an")
	case !gleich(z.schluessel, hash(blank(x.Schluessel))):
		if z.versuche++; z.versuche >= pflegeVersuche {
			z.schluessel = ""
			fmt.Fprintf(p.log, "Material aktualisieren, Vorgang %s: %d falsche Eingaben, der Schlüssel ist ungültig\n", z.nummer, z.versuche)
			sag(r, 410, "Zu oft falsch. Der Schlüssel gilt nicht mehr, frag einen neuen an")
			return
		}
		sag(r, 403, "Der Schlüssel stimmt nicht")
	case p.lauf != nil && p.lauf.stand == "arbeitet":
		sag(r, 409, "Gerade wird eine andere Aktualisierung abgeschlossen. Versuch es gleich noch einmal")
	default:
		delete(p.zugaenge, token) // Schlüssel und Anmeldung sind verbraucht
		t := geheim()
		p.lauf = &pflegelauf{token: hash(t), bis: p.jetzt().Add(pflegeRuhe), weck: make(chan struct{}, 1)}
		fmt.Fprintf(p.log, "Material aktualisieren, Vorgang %s: freigegeben\n", z.nummer)
		gib(r, map[string]any{"token": t})
	}
}

// zuegig lässt große Sendungen zu, solange etwas ankommt.
type zuegig struct {
	io.Reader
	c *http.ResponseController
}

func (z zuegig) Read(b []byte) (int, error) {
	z.c.SetReadDeadline(time.Now().Add(pflegeStillstand))
	return z.Reader.Read(b)
}

func rumpf(r http.ResponseWriter, q *http.Request, hoechstens int64) io.Reader {
	return zuegig{http.MaxBytesReader(r, q.Body, hoechstens), http.NewResponseController(r)}
}

func (p *pflege) plane(r http.ResponseWriter, q *http.Request, l *pflegelauf, s *oeffentlich) {
	b, err := io.ReadAll(rumpf(r, q, sammlung.MaxAngabe))
	if err != nil {
		sag(r, 400, "Die Angaben sind nicht ganz angekommen")
		return
	}
	x, err := sammlung.LiesAngaben(b)
	if err == nil && len(x.Dateien) == 0 {
		err = errors.New("die Sammlung ist leer")
	}
	if err != nil {
		sag(r, 400, "So geht es nicht: "+err.Error())
		return
	}
	if err := os.MkdirAll(ablageIn(p.ordner), 0o700); err != nil {
		p.platte(r, err)
		return
	}
	alt := s.material.Load()
	da := alt.summen()
	fehlt, neu, anders, weg := map[string]int64{}, 0, 0, []string{}
	bleibt := map[string]bool{}
	for _, e := range x.Dateien {
		if _, in := da[e.Summe]; !in && !p.liegt(e) {
			fehlt[e.Summe] = e.Groesse
		}
		bleibt[e.Pfad] = true
		if alt == nil {
			neu++
		} else if v, gab := alt.dateien[e.Pfad]; !gab {
			neu++
		} else if v.Summe != e.Summe {
			anders++
		}
	}
	if alt != nil {
		for _, e := range alt.reihe() {
			if !bleibt[e] {
				weg = append(weg, e)
			}
		}
	}
	summen := make([]string, 0, len(fehlt))
	for k := range fehlt {
		summen = append(summen, k)
	}
	p.mu.Lock()
	ok := p.lauf == l && l.stand == ""
	if ok {
		l.inhalt, l.fehlt = x, fehlt
		l.etwas = true // auch ohne neue PDFs: Titel, Codes und Quizze
		if !l.arbeiter {
			l.arbeiter = true
			go p.arbeite(l, s)
		}
	}
	p.mu.Unlock()
	if !ok {
		sag(r, 409, "Dieser Durchlauf ist schon abgeschlossen")
		return
	}
	gib(r, map[string]any{"fehlt": summen, "neu": neu, "geaendert": anders, "weg": weg})
}

// summen: was die laufende Sammlung schon enthält, je Prüfsumme ein Eintrag.
func (m *material) summen() map[string]sammlung.Eintrag {
	aus := map[string]sammlung.Eintrag{}
	if m != nil {
		for _, e := range m.dateien {
			if m.datei == nil { // in der Ablage nur, was dort wirklich liegt
				if i, err := os.Stat(filepath.Join(m.ablage, e.Summe+".pdf")); err != nil || i.Size() != e.Groesse {
					continue
				}
			}
			aus[e.Summe] = e
		}
	}
	return aus
}

func (m *material) reihe() (l []string) {
	var x struct {
		Dateien []struct {
			Pfad string `json:"pfad"`
		} `json:"dateien"`
	}
	json.Unmarshal(m.katalog, &x)
	for _, e := range x.Dateien {
		l = append(l, e.Pfad)
	}
	return
}

func (p *pflege) liegt(e sammlung.Eintrag) bool {
	i, err := os.Stat(filepath.Join(ablageIn(p.ordner), e.Summe+".pdf"))
	return err == nil && i.Mode().IsRegular() && i.Size() == e.Groesse
}

func (p *pflege) platte(r http.ResponseWriter, err error) {
	fmt.Fprintln(p.log, "Material aktualisieren:", err)
	sag(r, 507, "Der Server konnte nicht speichern. Vielleicht ist die Platte voll, Näheres steht im Protokoll")
}

func (p *pflege) nimm(r http.ResponseWriter, q *http.Request, l *pflegelauf) {
	summe := q.URL.Query().Get("summe")
	p.mu.Lock()
	groesse, erwartet := l.fehlt[summe]
	geplant := l.inhalt != nil
	p.mu.Unlock()
	if !erwartet { // schon da oder nie angekündigt
		if geplant && sammlung.IstSumme(summe) && p.liegt(sammlung.Eintrag{Summe: summe, Groesse: q.ContentLength}) {
			gib(r, true)
			return
		}
		sag(r, 409, "Diese Datei hat niemand angekündigt")
		return
	}
	if err := p.lege(rumpf(r, q, groesse+1), summe, groesse); err != nil {
		var f *fs.PathError
		if errors.As(err, &f) {
			p.platte(r, err)
		} else {
			sag(r, 400, "Die Datei kam nicht richtig an")
		}
		return
	}
	p.mu.Lock()
	delete(l.fehlt, summe)
	l.etwas = true
	l.bis = p.jetzt().Add(pflegeRuhe)
	p.mu.Unlock()
	gib(r, true)
}

// lege schreibt ein PDF in die Ablage. Unter seinem Namen steht es erst, wenn Größe, Prüfsumme und Anfang stimmen.
func (p *pflege) lege(aus io.Reader, summe string, groesse int64) error {
	f, err := os.CreateTemp(ablageIn(p.ordner), "teil-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	k := bufio.NewReader(aus)
	if a, _ := k.Peek(5); !bytes.Equal(a, []byte("%PDF-")) {
		return errors.New("kein PDF")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), k)
	if err != nil {
		return err
	}
	if n != groesse || !gleich(hex.EncodeToString(h.Sum(nil)), summe) {
		return errors.New("Größe oder Prüfsumme stimmt nicht")
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(ablageIn(p.ordner), summe+".pdf"))
}

// schliesseAb: Das Programm hat alles geschickt. Den Rest macht der Arbeiter, das Programm fragt so lange nach.
func (p *pflege) schliesseAb(r http.ResponseWriter, l *pflegelauf) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.lauf != l:
		sag(r, 409, "Dieser Durchlauf ist abgelöst worden")
	case l.fehler != nil:
		sag(r, 500, "Das hat nicht geklappt, Näheres steht im Protokoll des Servers. Was schon übernommen ist, gilt")
	case l.stand == "fertig": // verbraucht: plan und datei nehmen nichts mehr an. Die Antwort darf man noch einmal abholen
		gib(r, map[string]any{"stand": "fertig", "dateien": len(l.inhalt.Dateien)})
	case l.stand == "arbeitet":
		gib(r, map[string]any{"stand": "arbeitet"})
	case l.inhalt == nil || len(l.fehlt) > 0:
		sag(r, 409, fmt.Sprintf("Es fehlen noch %d Dateien", len(l.fehlt)))
	default:
		l.stand = "arbeitet"
		l.wecke()
		gib(r, map[string]any{"stand": "arbeitet"})
	}
}

func (l *pflegelauf) wecke() {
	select {
	case l.weck <- struct{}{}:
	default:
	}
}

// arbeite übernimmt während der Übertragung alle paar Sekunden, was angekommen ist. So gilt es sofort und bleibt auch, wenn die Verbindung
// abbricht. Je Durchlauf gibt es einen Arbeiter. Er endet, wenn alles da ist, sich etwas nicht speichern lässt oder niemand mehr etwas schickt.
func (p *pflege) arbeite(l *pflegelauf, s *oeffentlich) {
	takt := time.NewTicker(p.takt)
	defer takt.Stop()
	for {
		p.mu.Lock()
		x, offen, zuletzt := l.inhalt, l.etwas, l.stand == "arbeitet"
		vorbei := p.lauf != l || p.jetzt().After(l.bis)
		l.etwas = false
		p.mu.Unlock()
		var err error
		if (offen || zuletzt) && !(vorbei && p.abgeloest(l)) { // nach einem neuen Durchlauf gilt nur noch dessen Plan
			err = p.uebernimm(x, zuletzt, s)
		}
		if err != nil {
			fmt.Fprintln(p.log, "Material aktualisieren:", err)
		}
		if err != nil || zuletzt || vorbei {
			p.mu.Lock()
			if l.fehler = err; zuletzt || err != nil {
				l.stand = "fertig"
			}
			p.mu.Unlock()
			return
		}
		select {
		case <-takt.C:
		case <-l.weck:
		}
	}
}

func (p *pflege) abgeloest(l *pflegelauf) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lauf != l
}

// uebernimm schaltet auf einen neuen Stand um. Mit alles gilt genau der Plan x. Sonst gilt aus x, was schon da ist, und dazu alles
// Bisherige. Zweimal dasselbe ändert nichts.
func (p *pflege) uebernimm(x *sammlung.Inhalt, alles bool, s *oeffentlich) error {
	p.schreibt.Lock()
	defer p.schreibt.Unlock()
	alt := s.material.Load()
	if alt != nil && alt.datei != nil { // beim ersten Mal: aus material.json in die Ablage
		for k, e := range alt.summen() {
			if p.liegt(e) {
				continue
			}
			f, _, err := alt.pdf(context.Background(), e)
			if err == nil {
				err = p.lege(f, k, e.Groesse)
				f.Close()
			}
			if err != nil {
				return fmt.Errorf("%q: %w", e.Pfad, err)
			}
		}
	}
	neu := *x
	neu.Dateien = nil
	gilt := map[string]bool{}
	nimm := func(e sammlung.Eintrag) {
		neu.Dateien = append(neu.Dateien, e)
		gilt[e.Pfad] = true
	}
	for _, e := range x.Dateien {
		if p.liegt(e) {
			nimm(e)
		} else if alles {
			return fmt.Errorf("%q fehlt", e.Pfad)
		} else if alt != nil {
			if v, gab := alt.dateien[e.Pfad]; gab {
				nimm(v)
			}
		}
	}
	if !alles && alt != nil {
		for _, w := range alt.reihe() {
			if !gilt[w] {
				nimm(alt.dateien[w])
			}
		}
		neu.Codes = map[string]json.RawMessage{}
		maps.Copy(neu.Codes, alt.codes)
		maps.Copy(neu.Codes, x.Codes)
		neu.Quizze = slices.Clone(x.Quizze)
		for _, q := range alt.quizze { // wie bei den Dateien: Weggefallenes erst am Ende
			if !slices.ContainsFunc(x.Quizze, func(z sammlung.Quiz) bool { return z.ID == q.ID }) {
				neu.Quizze = append(neu.Quizze, q)
			}
		}
	}
	if len(neu.Dateien) == 0 { // erste Füllung, noch nichts angekommen
		return nil
	}
	if err := p.schreibe(&neu); err != nil {
		return err
	}
	m, err := oeffneAblage(p.ordner)
	if err != nil {
		return err
	}
	if alt == nil || alt.kennung != m.kennung || alles {
		s.material.Store(m)
	}
	if alles { // Ersetztes und Weggefallenes löschen, aber niemandem ein laufendes Herunterladen abbrechen
		time.AfterFunc(p.nachlauf, func() { p.loescheAltes(s) })
		fmt.Fprintln(p.log, "Materialsammlung aktualisiert, jetzt", len(m.dateien), "Dateien")
	}
	return nil
}

// loescheAltes entfernt alle PDFs, die in der geltenden Sammlung nicht mehr stehen. Läuft gerade der nächste Durchlauf, räumt der auf.
func (p *pflege) loescheAltes(s *oeffentlich) {
	p.schreibt.Lock()
	defer p.schreibt.Unlock()
	p.mu.Lock()
	laeuft := p.lauf != nil && p.lauf.stand != "fertig" && p.jetzt().Before(p.lauf.bis)
	p.mu.Unlock()
	m := s.material.Load()
	if laeuft || m == nil || m.datei != nil {
		return
	}
	brauche := map[string]bool{}
	for _, e := range m.dateien {
		brauche[e.Summe] = true
	}
	if n := raeumeAblage(p.ordner, brauche); n > 0 {
		fmt.Fprintln(p.log, "Material:", n, "alte PDFs gelöscht")
	}
}

// schreibe legt den Katalog ab. Unter seinem Namen steht nie ein halber.
func (p *pflege) schreibe(x *sammlung.Inhalt) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	ort := filepath.Join(ablageIn(p.ordner), "katalog.json")
	f, err := os.OpenFile(ort+".neu", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(ort+".neu", ort)
	}
	return err
}

func oeffneAblage(ordner string) (*material, error) {
	b, err := os.ReadFile(filepath.Join(ablageIn(ordner), "katalog.json"))
	if err != nil {
		return nil, err
	}
	x, err := sammlung.LiesAngaben(b)
	if err != nil {
		return nil, err
	}
	m, err := neuesMaterial(x, ordner)
	if err != nil {
		return nil, err
	}
	m.ablage = ablageIn(ordner)
	if n := len(m.dateien); n > 0 {
		da := m.summen()
		for _, e := range m.dateien {
			if _, in := da[e.Summe]; !in {
				return nil, fmt.Errorf("%q fehlt in der Ablage", e.Pfad)
			}
		}
	}
	return m, nil
}

// raeumeAblage löscht PDFs, die niemand mehr braucht, und Reste abgebrochener Übertragungen.
func raeumeAblage(ordner string, brauche map[string]bool) (n int) {
	l, _ := os.ReadDir(ablageIn(ordner))
	for _, d := range l {
		k, pdf := strings.CutSuffix(d.Name(), ".pdf")
		if pdf && sammlung.IstSumme(k) && !brauche[k] || strings.HasPrefix(d.Name(), "teil-") && alt(d) {
			if os.Remove(filepath.Join(ablageIn(ordner), d.Name())) == nil {
				n++
			}
		}
	}
	return
}

func alt(d os.DirEntry) bool {
	i, err := d.Info()
	return err == nil && time.Since(i.ModTime()) > time.Hour
}

// waehleMaterial nimmt beim Start die jüngere Sammlung: die Datei aus TREFF_MATERIAL oder die Ablage der Pflege. nil heißt: noch keine da.
func waehleMaterial(ort, ordner string) (*material, error) {
	i, err := os.Stat(filepath.Join(ablageIn(ordner), "katalog.json"))
	if err == nil {
		if d, f := os.Stat(ort); ort == "" || f != nil || !d.ModTime().After(i.ModTime()) {
			m, err := oeffneAblage(ordner)
			if err == nil {
				return m, nil
			}
			fmt.Println("Das gepflegte Material ist unvollständig, bitte neu übertragen:", err)
		} else {
			fmt.Println("TREFF_MATERIAL ist neuer als das gepflegte Material und gilt")
		}
	}
	if ort == "" {
		return nil, nil
	}
	return oeffneMaterial(ort, ordner)
}
