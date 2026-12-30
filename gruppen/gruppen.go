// Package gruppen ist der ganze Server, gleich ob auf einem Rechner im Schulnetz oder im Internet. Er bringt Browser
// zusammen und kennt sonst nichts: keine Namen, keine Inhalte, keine Mitgliederliste. Die Daten einer Gruppe liegen verschlüsselt
// bei ihren Mitgliedern, die sie untereinander abgleichen (Gegenstück: blattwerk/src/treff/gruppe).
//
// Eine Gruppe gehört dem Schlüsselpaar, das im Browser der Lehrkraft entsteht; ihre Kennung ist der Hash des öffentlichen
// Teils. Wer hereinwill, zeigt einen Pass (Unterschrift der Lehrkraft unter Kennung und Schlüssel des Mitglieds) und beweist,
// dass er den Schlüssel hat. So muss der Server niemanden kennen, und die Lehrkraft muss dafür nicht verbunden sein.
// Auf der Platte steht je Gruppe nur: Kennung, öffentlicher Schlüssel, Hash der Lehrkraft, Zeit, gesperrte Kennungen,
// ein paar versiegelte Zettel mit Nummer (marke.go), welcher Luanti-Server gilt (luanti.go), und nach dem Löschen nur noch die Kennung mit dem Vermerk „gelöscht“, damit auch später Verbundene ihre Daten löschen.
package gruppen

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

const (
	maxGruppen      = 200 // je Lehrkraft
	maxVerbindungen = 400 // je Gruppe
	maxJeMitglied   = 6
	maxGesperrt     = 2000
	// MaxPaket ist die größte Nachricht, die weitergereicht wird.
	MaxPaket = 1_500_000
	wartend  = 512 // Pakete, die auf einen langsamen Browser warten dürfen
	maxStau  = 12_000_000
	// Ohne Ausweis gilt weniger: Wer nur anklopft oder umzieht, darf den Speicher nicht füllen.
	fremdStau   = 2_000_000
	fremdPaket  = 20_000     // vor dem Ausweis, außer beim Umzug
	fremdGesamt = 64_000_000 // alle Umzüge zusammen
)

type gruppe struct {
	Id        string            `json:"id"`
	Pub       []byte            `json:"pub,omitempty"`
	Wer       string            `json:"wer,omitempty"` // Hash der Lehrkraft
	Seit      int64             `json:"seit,omitempty"`
	Gesperrt  []string          `json:"gesperrt,omitempty"`
	Geloescht int64             `json:"geloescht,omitempty"`
	Quittung  []byte            `json:"quittung,omitempty"` // Schlüssel und Unterschrift der Leitung unter das Löschen, siehe loesche
	Marken    map[string]*marke `json:"marken,omitempty"`   // versiegelte Zettel, siehe marke.go
	Spiel     *spiel            `json:"spiel,omitempty"`    // Luanti-Server, siehe luanti.go
	Heute     map[string]*heute `json:"heute,omitempty"`    // Kennung → Spielzeit, siehe zeiten.go
	da        map[int64]*leitung
	spieler   map[string]*spieler
	anlaeufe  map[string][]time.Time
}

// Server hält alle Gruppen. Sein Name steht in jeder Unterschrift, mit der sich jemand ausweist oder etwas verlangt: Was für einen gilt,
// lässt sich bei keinem anderen einlösen. Ausnahmen sind der Pass, der allein nichts öffnet, und die Quittung über das Löschen.
// Im Internet ist er die Domain, im Schulnetz der Fingerabdruck des Ausweises (Paket direkt).
type Server struct {
	mu      sync.Mutex
	datei   string
	name    string
	salz    []byte
	alle    map[string]*gruppe
	tueren  map[string]*leitung
	umzuege map[string]*umzug // Tür → zwei Geräte derselben Person, siehe umzug.go
	nr      int64
	Jetzt   func() time.Time
	luanti  *luanti.Vermittler
	zeitNeu bool // Zähler, die noch nicht in der Datei stehen
}

func Oeffne(datei, name string) (*Server, error) {
	a, err := lies(datei)
	if err != nil {
		return nil, err
	}
	if a.Salz == nil {
		a.Salz = make([]byte, 16)
		rand.Read(a.Salz)
	}
	for _, g := range a.Gruppen {
		g.da = map[int64]*leitung{}
	}
	return &Server{datei: datei, name: name, salz: a.Salz, alle: a.Gruppen, tueren: map[string]*leitung{}, umzuege: map[string]*umzug{}, Jetzt: time.Now}, nil
}

func (s *Server) Name() string { return s.name }

// Offene zählt die Gruppen, die es gerade gibt.
func (s *Server) Offene() (n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.alle {
		if g.Geloescht == 0 {
			n++
		}
	}
	return
}

var b64 = base64.RawURLEncoding

// Kennung einer Gruppe: Niemand kann zu einer Kennung einen anderen Schlüssel unterschieben.
func Kennung(pub []byte) string {
	h := sha256.Sum256(append([]byte("blattwerk gruppe v1"), pub...))
	return b64.EncodeToString(h[:16])
}

// Satz ist, was unterschrieben wird: jedes Teil mit seiner Länge davor. Gegenstück: blattwerk/src/treff/gruppe/schluessel.ts.
func Satz(teile ...[]byte) (b []byte) {
	for _, t := range teile {
		b = binary.BigEndian.AppendUint32(b, uint32(len(t)))
		b = append(b, t...)
	}
	return
}

func (s *Server) stimmt(pub, zeichen []byte, zweck string, teile ...string) bool {
	l := [][]byte{[]byte("blattwerk server v1 " + zweck)}
	for _, t := range teile {
		l = append(l, []byte(t))
	}
	return len(pub) == ed25519.PublicKeySize && len(zeichen) == ed25519.SignatureSize && ed25519.Verify(pub, Satz(l...), zeichen)
}

func (s *Server) werHash(wer string) string {
	h := hmac.New(sha256.New, s.salz)
	h.Write([]byte("lehrkraft|" + wer))
	return b64.EncodeToString(h.Sum(nil)[:16])
}

// sichere schreibt die Datei mit g an seinem Platz. Erst wenn das ging, gilt es.
func (s *Server) sichere(g *gruppe) error {
	alt := s.alle[g.Id]
	s.alle[g.Id] = g
	err := ablage{s.salz, s.alle}.schreib(s.datei)
	if err != nil {
		if s.alle[g.Id] = alt; alt == nil {
			delete(s.alle, g.Id)
		}
	}
	return err
}

// ---- Verwaltung

// Auf öffnet eine Gruppe. Die Unterschrift zeigt, dass der Schlüssel wirklich dieser Lehrkraft gehört.
func (s *Server) Auf(wer string, pub, zeichen []byte) (string, error) {
	if !s.stimmt(pub, zeichen, "auf", s.name) {
		return "", Nein("Unbrauchbarer Schlüssel")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id, w := Kennung(pub), s.werHash(wer)
	if g := s.alle[id]; g != nil {
		if g.Geloescht > 0 && (g.Quittung != nil || g.Wer != w) {
			return "", Nein("Diese Gruppe wurde gelöscht. Leg eine neue an")
		}
		if g.Geloescht > 0 { // nur geschlossen, ohne Unterschrift: Wer das war, darf sie wieder öffnen, die Geräte haben noch alles
			g = nil
		}
		if g != nil && g.Wer != w {
			return "", Nein("Diese Gruppe hat schon jemand anderes geöffnet")
		}
		if g != nil {
			return id, nil
		}
	}
	n := 0
	for _, g := range s.alle {
		if g.Wer == w && g.Geloescht == 0 {
			n++
		}
	}
	if n >= maxGruppen {
		return "", Nein("Du hast schon sehr viele Gruppen offen. Lösche zuerst alte")
	}
	g := &gruppe{Id: id, Pub: slices.Clone(pub), Wer: w, Seit: s.Jetzt().UnixMilli(), da: map[int64]*leitung{}}
	return id, s.sichere(g)
}

type Uebersicht struct {
	Id     string `json:"id"`
	Seit   int64  `json:"seit"`
	Da     int    `json:"da"`
	Eigene bool   `json:"eigene"`
}

// Liste zeigt die eigenen Gruppen, der Aufsicht alle.
func (s *Server) Liste(wer string, aufsicht bool) []Uebersicht {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, w := []Uebersicht{}, s.werHash(wer)
	for _, g := range s.alle {
		if g.Geloescht == 0 && (aufsicht || g.Wer == w) {
			l = append(l, Uebersicht{g.Id, g.Seit, len(g.da), g.Wer == w})
		}
	}
	slices.SortFunc(l, func(a, b Uebersicht) int { return int(a.Seit - b.Seit) })
	return l
}

// Loesche beendet eine Gruppe an diesem Server. Mit Quittung löschen alle Geräte ihre Daten dazu, sonst behalten sie sie.
func (s *Server) Loesche(wer string, aufsicht bool, id string, quittung []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, w := s.alle[id], s.werHash(wer)
	if g == nil || g.Geloescht > 0 || !aufsicht && g.Wer != w {
		return Nein("Diese Gruppe gibt es hier nicht")
	}
	if len(quittung) > 0 && !s.quittiert(g, quittung) {
		return Nein("Diese Unterschrift gehört nicht zu der Gruppe")
	}
	oeffner := ""
	if g.Wer == w {
		oeffner = w
	}
	return s.loesche(g, quittung, oeffner)
}

// quittiert: Hat die Leitung das Löschen unterschrieben? Browser glauben dem Server allein nicht, dass eine Gruppe gelöscht ist. Sie prüfen
// dieselbe Quittung noch einmal: den Schlüssel gegen die Kennung der Gruppe, dann die Unterschrift.
func (s *Server) quittiert(g *gruppe, q []byte) bool {
	const n = ed25519.PublicKeySize
	return len(q) == n+ed25519.SignatureSize && bytes.Equal(q[:n], g.Pub) && s.stimmt(q[:n], q[n:], "geloescht", g.Id)
}

// loesche: Ohne Quittung darf oeffner die Gruppe wieder öffnen.
func (s *Server) loesche(g *gruppe, quittung []byte, oeffner string) error {
	if len(quittung) == 0 {
		quittung = nil
	} else {
		oeffner = "" // endgültig
	}
	neu := &gruppe{Id: g.Id, Geloescht: s.Jetzt().UnixMilli(), Quittung: quittung, Wer: oeffner, da: map[int64]*leitung{}}
	if err := s.sichere(neu); err != nil {
		return err
	}
	s.trenneSpieler(g, func(*spieler) bool { return true })
	for _, l := range g.da {
		l.gruppe = nil
		l.sag(meldung{T: "geloescht", Quittung: quittung})
		l.schluss()
	}
	return nil
}

// Stand sagt nur, ob es die Gruppe gibt. „weg“ heißt ausdrücklich gelöscht; Unbekanntes ist kein Grund, Daten zu löschen.
func (s *Server) Stand(id string) string { t, _ := s.stand(id); return t }

func (s *Server) stand(id string) (string, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch g := s.alle[id]; {
	case g == nil:
		return "unbekannt", nil
	case g.Geloescht > 0:
		return "weg", g.Quittung
	}
	return "da", nil
}

// ---- Verbindungen

// Kanal ist die Verbindung zu einem Browser, im Schulnetz über WebRTC, im Internet über WebSocket.
type Kanal interface {
	Lies() ([]byte, error) // eine ganze Nachricht
	Schreib([]byte) error
	Schliesse() error
	// Echt: Hat der Browser geprüft, dass er mit dem richtigen Server spricht? Sonst geht nur die Einwahl mit PIN.
	Echt() bool
}

type meldung struct {
	T     string          `json:"t"`
	Nonce string          `json:"nonce,omitempty"`
	Nr    int64           `json:"nr,omitempty"`
	Id    string          `json:"id,omitempty"`
	Wer   []wer           `json:"wer,omitempty"`
	Zeit  int64           `json:"zeit,omitempty"`
	D     json.RawMessage `json:"d,omitempty"`
	F     string          `json:"f,omitempty"`
	Name  string          `json:"name,omitempty"`
	Marke string          `json:"marke,omitempty"`
	Frage string          `json:"frage,omitempty"`
	Ok    bool            `json:"ok,omitempty"`
	Was   string          `json:"was,omitempty"`
	P     []string        `json:"p,omitempty"`

	Quittung []byte `json:"quittung,omitempty"`
}
type wer struct {
	Nr int64  `json:"nr"`
	Id string `json:"id"`
}
type eingang struct {
	T       string          `json:"t"`
	Gruppe  string          `json:"gruppe"`
	Id      string          `json:"id"`
	Pub     []byte          `json:"pub"`
	Pass    []byte          `json:"pass"`
	Zeichen []byte          `json:"zeichen"`
	An      int64           `json:"an"`
	Ids     []string        `json:"ids"`
	D       json.RawMessage `json:"d"`
	Name    string          `json:"name"`
	Nr      int64           `json:"nr"`
	Marke   string          `json:"marke"`
	Frage   string          `json:"frage"` // kommt in der Antwort zurück
	Halt    bool            `json:"halt"`
	Frei    bool            `json:"frei"`
	Was     string          `json:"was"`
	Inhalt  string          `json:"inhalt"`
	P       [][]byte        `json:"p"`

	Quittung []byte `json:"quittung"`
}

type leitung struct {
	nr     int64
	id     string
	gruppe *gruppe
	raus   chan []byte
	stau   atomic.Int64  // wartende Bytes
	grenze atomic.Int64  // so viele dürfen es sein
	uhren  []*time.Timer // werden angehalten, wenn die Leitung endet, sonst halten sie sie im Speicher fest
	zu     chan struct{}
	einm   sync.Once

	tuer      string             // Nummer der eigenen Tür, siehe tuer.go
	klopfende map[int64]*leitung // wer an dieser Tür steht
	bei       *leitung           // an wessen Tür man selbst steht
	pakete    int

	umzug *umzug // nur ohne Ausweis
	menge int    // weitergereichte Bytes beim Umzug
}

func neueLeitung() *leitung {
	l := &leitung{raus: make(chan []byte, wartend), zu: make(chan struct{}), klopfende: map[int64]*leitung{}}
	l.grenze.Store(fremdStau)
	return l
}

// nach ruft f, falls es die Leitung dann noch gibt. Das Schloss des Servers muss zu sein.
func (l *leitung) nach(d time.Duration, f func()) { l.uhren = append(l.uhren, time.AfterFunc(d, f)) }

func (l *leitung) schluss() { l.einm.Do(func() { close(l.zu) }) }
func (l *leitung) sag(m meldung) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	if l.stau.Add(int64(len(b))) > l.grenze.Load() {
		l.schluss() // liest nicht mehr mit
		return
	}
	select {
	case l.raus <- b:
	default:
		l.schluss()
	}
}

// Bediene kümmert sich um einen Browser, bis die Verbindung endet.
func (s *Server) Bediene(k Kanal) {
	l := neueLeitung()
	fertig := make(chan struct{})
	defer func() { // ein Fehler bei einer Verbindung darf nicht alle anderen mitreißen
		if x := recover(); x != nil {
			fmt.Println("Eine Verbindung brach mit einem Fehler ab:", x)
		}
	}()
	defer func() { // die letzte Meldung soll noch ankommen, bevor der Aufrufer schließt
		s.weg(l)
		select {
		case <-fertig:
		case <-time.After(5 * time.Second):
		}
	}()
	go func() {
		defer close(fertig)
		defer k.Schliesse()
		for {
			select {
			case b := <-l.raus:
				l.stau.Add(-int64(len(b)))
				if k.Schreib(b) != nil {
					l.schluss()
					return
				}
			case <-l.zu:
				for { // letzte Meldung noch ausliefern
					select {
					case b := <-l.raus:
						if k.Schreib(b) != nil {
							return
						}
					default:
						time.Sleep(200 * time.Millisecond)
						return
					}
				}
			}
		}
	}()
	n := make([]byte, 24)
	rand.Read(n)
	nonce := b64.EncodeToString(n)
	l.sag(meldung{T: "frage", Nonce: nonce})
	frist := time.AfterFunc(20*time.Second, l.schluss) // wer sich nicht ausweist, belegt keinen Platz
	defer frist.Stop()
	guthab, zuletzt := 400.0, time.Now()
	for drin := false; ; {
		b, err := k.Lies()
		if err != nil {
			return
		}
		select {
		case <-l.zu:
			return
		default:
		}
		j := time.Now()
		guthab = min(2000, guthab+300*j.Sub(zuletzt).Seconds())
		if zuletzt = j; guthab < 1 {
			time.Sleep(20 * time.Millisecond) // bremst, wirft aber niemanden hinaus
			guthab = 1
		}
		guthab--
		var e eingang
		if len(b) > MaxPaket || !drin && l.umzug == nil && len(b) > fremdPaket || json.Unmarshal(b, &e) != nil {
			return
		}
		if e.T == "marke" && e.Marke != "" { // schreibt auf die Platte, während alle warten: auf Dauer höchstens zehn je Sekunde
			if guthab -= 30; guthab < 0 {
				time.Sleep(time.Duration(-guthab / 300 * float64(time.Second)))
			}
		}
		if !drin && e.T == "stand" { // ohne Ausweis: Gibt es die Gruppe noch? Danach fragen Browser, die nur noch Geheimtext haben.
			t, q := s.stand(e.Gruppe)
			l.sag(meldung{T: "stand", F: t, Quittung: q})
			continue
		}
		if !drin && l.nr == 0 && e.T == "umzug" {
			if err = s.ziehtUm(l, e); err == nil {
				frist.Stop()
				continue
			}
			var n Nein
			if errors.As(err, &n) {
				time.Sleep(time.Second) // Durchprobieren soll dauern
				l.sag(meldung{T: "nein", F: string(n)})
			}
			return
		}
		if !drin && e.T == "klopf" {
			if err = s.klopfe(l, e); err == nil {
				frist.Stop()
				continue
			}
		} else if !drin && !k.Echt() {
			return
		}
		if !drin {
			if err == nil {
				err = s.herein(l, nonce, e)
			}
			if err != nil {
				var n Nein
				if errors.As(err, &n) {
					l.sag(meldung{T: "nein", F: string(n)})
				}
				return
			}
			drin = true
			frist.Stop()
			l.grenze.Store(maxStau)
			if x, ok := k.(interface{ Drin() }); ok {
				x.Drin()
			}
			continue
		}
		if err := s.nimm(l, nonce, e); err != nil {
			l.sag(meldung{T: "fehler", F: err.Error()})
		}
	}
}

func (s *Server) herein(l *leitung, nonce string, e eingang) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.alle[e.Gruppe]
	if g == nil {
		return Nein("Diese Gruppe kennt der Server nicht")
	}
	if g.Geloescht > 0 {
		l.sag(meldung{T: "geloescht", Quittung: g.Quittung})
		return errors.New("gelöscht")
	}
	if e.T != "hallo" || len(e.Id) < 16 || len(e.Id) > 40 ||
		!s.stimmt(g.Pub, e.Pass, "pass", g.Id, e.Id, string(e.Pub)) ||
		!s.stimmt(e.Pub, e.Zeichen, "beweis", s.name, nonce, g.Id, e.Id) {
		return Nein("Diese Einladung gilt hier nicht")
	}
	if slices.Contains(g.Gesperrt, e.Id) {
		return Nein("Diese Einladung gilt nicht mehr. Lass dir eine neue geben")
	}
	n := 0
	for _, x := range g.da {
		if x.id == e.Id {
			n++
		}
	}
	if len(g.da) >= maxVerbindungen || n >= maxJeMitglied {
		return Nein("Hier sind gerade zu viele Geräte verbunden")
	}
	s.nr++
	l.nr, l.id, l.gruppe = s.nr, e.Id, g
	m := meldung{T: "da", Nr: l.nr, Zeit: s.Jetzt().UnixMilli()}
	for _, x := range g.da {
		m.Wer = append(m.Wer, wer{x.nr, x.id})
		x.sag(meldung{T: "kommt", Nr: l.nr, Id: l.id})
	}
	g.da[l.nr] = l
	l.sag(m)
	return nil
}

func (s *Server) nimm(l *leitung, nonce string, e eingang) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := l.gruppe
	if g == nil {
		return errors.New("getrennt")
	}
	switch e.T {
	case "an":
		if x := g.da[e.An]; x != nil && x != l {
			x.sag(meldung{T: "von", Nr: l.nr, D: e.D})
		} else if x := l.klopfende[e.An]; x != nil {
			x.sag(meldung{T: "klopf", D: e.D})
		}
		return nil
	case "tuer":
		return s.oeffneTuer(l, nonce, e)
	case "marke":
		if len(e.Frage) > 20 {
			return errors.New("Unbrauchbare Marke")
		}
		return s.setzeMarke(l, nonce, e)
	case "luanti":
		return s.spielt(l, nonce, e)
	case "sperre": // die ganze Liste, unterschrieben mit dem Schlüssel der Gruppe
		if len(e.Ids) > maxGesperrt || !s.stimmt(g.Pub, e.Zeichen, "sperre", append([]string{s.name, nonce, g.Id}, e.Ids...)...) {
			return errors.New("Das darf nur die Leitung")
		}
		if slices.Equal(g.Gesperrt, e.Ids) {
			return nil
		}
		alt := g.Gesperrt
		g.Gesperrt = e.Ids
		if err := s.sichere(g); err != nil {
			g.Gesperrt = alt
			return errors.New("Das hat nicht geklappt")
		}
		g.loseMarken(e.Ids)
		for _, x := range g.da {
			if slices.Contains(e.Ids, x.id) {
				x.sag(meldung{T: "nein", F: "Diese Einladung gilt nicht mehr. Lass dir eine neue geben"})
				x.schluss()
			}
		}
		return nil
	case "loesche":
		if !s.stimmt(g.Pub, e.Zeichen, "loesche", s.name, nonce, g.Id) {
			return errors.New("Das darf nur die Leitung")
		}
		if len(e.Quittung) > 0 && !s.quittiert(g, e.Quittung) {
			return errors.New("Unbrauchbare Quittung")
		}
		if s.loesche(g, e.Quittung, g.Wer) != nil {
			return errors.New("Das hat nicht geklappt")
		}
		return nil
	}
	return errors.New("Das kennt dieser Server nicht")
}

func (s *Server) weg(l *leitung) {
	l.schluss()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range l.uhren {
		u.Stop()
	}
	l.uhren = nil
	s.umzugWeg(l)
	s.schliesseTuer(l)
	if l.bei != nil {
		delete(l.bei.klopfende, l.nr)
	}
	if g := l.gruppe; g != nil {
		delete(g.da, l.nr)
		s.trenneSpieler(g, func(p *spieler) bool { return p.l == l })
		for _, x := range g.da {
			x.sag(meldung{T: "geht", Nr: l.nr})
		}
	}
}

// Ende trennt alle.
func (s *Server) Ende() {
	s.SichereZeiten()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.umzuege {
		u.alt.schluss()
	}
	for _, g := range s.alle {
		s.trenneSpieler(g, func(*spieler) bool { return true })
		for _, l := range g.da {
			l.schluss()
		}
	}
}
