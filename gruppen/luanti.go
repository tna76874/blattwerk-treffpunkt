package gruppen

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

// Eine Gruppe kann statt der eigenen Welt einen gewöhnlichen Luanti-Server benutzen (Paket luanti). Ein- und ausschalten, trennen und Konten zuteilen darf
// nur, wer mit dem Schlüssel der Gruppe unterschreibt. Der Server merkt sich je Gruppe, was gilt, und hält sich auch gegen veränderte Browser daran.
// Benutzernamen stehen nur als Hash in der Datei. Klar liest er sie erst, wenn sich jemand damit anmeldet, denn so verlangt es Luanti.

type spiel struct {
	Server string           `json:"server"`
	An     bool             `json:"an"`
	Weg    map[string]int64 `json:"weg,omitempty"` // Kennung → gesperrt bis, 0: bis auf Weiteres
	Konten map[string]konto `json:"konten,omitempty"`
	Zeiten *zeiten          `json:"zeiten,omitempty"` // siehe zeiten.go
}
type konto struct {
	Name string `json:"name"` // in der Datei ein Hash
	Neu  bool   `json:"neu,omitempty"`
}

// spieler ist eine laufende oder gerade beginnende Sitzung.
type spieler struct {
	nr      int64
	l       *leitung
	server  string
	konto   konto
	sitzung *luanti.Sitzung
	zu      bool
	chef    bool
	bruch   time.Duration // gespielt, aber noch keine ganze Sekunde
	stufe   int           // welchen Hinweis auf das Ende es schon gab
}

const (
	maxSpieler    = 60 // je Gruppe
	maxAnlaeufe   = 12 // je Person und Minute
	maxStueck     = 1500
	maxStuecke    = 400
	freierStau    = 1_500_000
	maxInhalt     = 400_000
	fuerLeitung   = "Leitung-" // so beginnen die Konten der Leitung; auf eigenen Luanti-Servern hängen daran Rechte
	keinLuanti    = "Dieser Treffpunkt kennt keinen Luanti-Server"
	nurLeitung    = "Das darf nur die Leitung"
	ausgeschaltet = "Der Luanti-Server ist gerade nicht eingeschaltet"
)

// Spiele sagt, welche Luanti-Server es gibt. nil: keine.
func (s *Server) Spiele(v *luanti.Vermittler) { s.mu.Lock(); s.luanti = v; s.mu.Unlock() }

func (s *Server) kontoHash(g *gruppe, server, name string) string {
	h := hmac.New(sha256.New, s.salz)
	h.Write(Satz([]byte("luanti"), []byte(g.Id), []byte(server), []byte(name)))
	return b64.EncodeToString(h.Sum(nil)[:16])
}

// spielt bearbeitet alles rund um den Luanti-Server. Das Schloss ist zu.
func (s *Server) spielt(l *leitung, nonce string, e eingang) error {
	g, v := l.gruppe, s.luanti
	if e.Was == "p" { // Spielpakete, am häufigsten
		if p := g.spieler[l.id]; p != nil && p.l == l && p.nr == e.Nr && p.sitzung != nil && len(e.P) <= maxStuecke {
			for _, b := range e.P {
				if len(b) > maxStueck {
					return nil
				}
			}
			p.sitzung.Herein(e.P)
		}
		return nil
	}
	if len(e.Frage) > 20 {
		return errors.New("Unbrauchbare Frage")
	}
	nein := func(t string) error {
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, F: t})
		return nil
	}
	if v == nil {
		return nein(keinLuanti)
	}
	chef := func(teile ...string) bool {
		return s.stimmt(g.Pub, e.Zeichen, "luanti", append([]string{s.name, nonce, g.Id, e.Was}, teile...)...)
	}
	switch e.Was {
	case "liste": // welche Server gerade antworten, und wer spielt
		if !chef() {
			return nein(nurLeitung)
		}
		ids := g.spielende()
		go func() { // dauert, wenn einer nicht antwortet
			d, _ := json.Marshal(map[string]any{"server": v.Erreichbar(), "spielt": ids})
			l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true, D: d})
		}()
	case "spielt": // wer gerade spielt, ohne die Server zu fragen
		if !chef() {
			return nein(nurLeitung)
		}
		d, _ := json.Marshal(map[string]any{"spielt": g.spielende()})
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true, D: d})
	case "setze":
		if len(e.Inhalt) > maxInhalt || !chef(e.Inhalt) {
			return nein(nurLeitung)
		}
		var neu spiel
		if json.Unmarshal([]byte(e.Inhalt), &neu) != nil || len(neu.Weg) > maxGesperrt || len(neu.Konten) > maxGesperrt {
			return nein("Das habe ich nicht verstanden")
		}
		if neu.An && !v.Kennt(neu.Server) {
			return nein(luanti.ErrUnbekannt.Error())
		}
		if err := neu.Zeiten.ok(); err != nil {
			return nein(err.Error())
		}
		for id, k := range neu.Konten {
			if !luanti.Name(k.Name) || len(id) > 40 {
				return nein("Ein Benutzername ist unbrauchbar")
			}
			k.Name = s.kontoHash(g, neu.Server, k.Name)
			neu.Konten[id] = k
		}
		if !g.Spiel.gleich(&neu) {
			alt := g.Spiel
			g.Spiel = &neu
			if s.sichere(g) != nil {
				g.Spiel = alt
				return nein("Das hat nicht geklappt")
			}
		}
		s.trenneSpieler(g, func(p *spieler) bool {
			return !neu.An || p.server != neu.Server || neu.gesperrt(p.l.id, s.Jetzt()) || neu.Konten[p.l.id] != p.konto
		})
		d, _ := json.Marshal(map[string]any{"zeiten": true}) // ältere Server können das nicht und schweigen dazu
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true, D: d})
	case "zeit": // Wie steht es bei mir? Nr: so viele Aufgaben habe ich heute gelöst
		if g.Spiel == nil {
			return nein(ausgeschaltet)
		}
		h := g.tag(l.id, s.Jetzt())
		if n := int(min(max(e.Nr, 0), maxAufgaben)); n > h.Aufgaben {
			h.melde(n, s.Jetzt())
			s.zeitNeu = true
		}
		d, _ := json.Marshal(g.Spiel.Zeiten.steht(l.id, *h, s.Jetzt()))
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true, D: d})
	case "zeiten": // für die Leitung: alle, die heute gespielt oder geübt haben
		if !chef() {
			return nein(nurLeitung)
		}
		wer := map[string]auskunft{}
		if g.Spiel != nil {
			for id := range g.Heute {
				if h := g.tag(id, s.Jetzt()); h.Sekunden > 0 || h.Aufgaben > 0 {
					wer[id] = g.Spiel.Zeiten.steht(id, *h, s.Jetzt())
				}
			}
		}
		d, _ := json.Marshal(wer)
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true, D: d})
	case "raus": // einmal trennen, niemand genannt heißt alle
		if len(e.Ids) > maxGesperrt || !chef(e.Ids...) {
			return nein(nurLeitung)
		}
		s.trenneSpieler(g, func(p *spieler) bool { return len(e.Ids) == 0 || slices.Contains(e.Ids, p.l.id) })
		l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, Ok: true})
	case "auf":
		return s.oeffneSpiel(l, e, len(e.Zeichen) > 0 && chef(), nein)
	case "zu":
		s.trenneSpieler(g, func(p *spieler) bool { return p.l == l && p.nr == e.Nr })
	default:
		return nein("Das kennt dieser Server nicht")
	}
	return nil
}

func (g *gruppe) spielende() []string {
	l := make([]string, 0, len(g.spieler))
	for id := range g.spieler {
		l = append(l, id)
	}
	slices.Sort(l)
	return l
}

func (a *spiel) gleich(b *spiel) bool {
	return a != nil && a.Server == b.Server && a.An == b.An && maps.Equal(a.Weg, b.Weg) && maps.Equal(a.Konten, b.Konten) && a.Zeiten.gleich(b.Zeiten)
}

func (a *spiel) gesperrt(id string, jetzt time.Time) bool {
	bis, da := a.Weg[id]
	return da && (bis == 0 || jetzt.UnixMilli() < bis)
}

func (s *Server) oeffneSpiel(l *leitung, e eingang, chef bool, nein func(string) error) error {
	g, id := l.gruppe, l.id
	sp := g.Spiel
	switch {
	case sp == nil || !sp.An:
		return nein(ausgeschaltet)
	case sp.gesperrt(id, s.Jetzt()):
		return nein("Du bist hier gerade gesperrt")
	}
	j := s.Jetzt()
	if sp.Zeiten != nil && !chef {
		if a := sp.Zeiten.steht(id, *g.tag(id, j), j); a.Rest == 0 {
			d, _ := json.Marshal(a)
			l.sag(meldung{T: "luanti", Was: e.Was, Frage: e.Frage, F: "Gerade ist keine Spielzeit", D: d})
			return nil
		}
	}
	if g.anlaeufe == nil {
		g.anlaeufe = map[string][]time.Time{}
	}
	g.anlaeufe[id] = slices.DeleteFunc(g.anlaeufe[id], func(t time.Time) bool { return j.Sub(t) > time.Minute })
	if len(g.anlaeufe[id]) >= maxAnlaeufe {
		return nein("Das waren viele Versuche. Warte eine Minute")
	}
	g.anlaeufe[id] = append(g.anlaeufe[id], j)
	if g.spieler[id] == nil && len(g.spieler) >= maxSpieler {
		return nein(luanti.ErrVoll.Error())
	}
	s.trenneSpieler(g, func(p *spieler) bool { return p.l.id == id }) // ein Gerät je Person, das neueste zählt
	s.nr++
	p := &spieler{nr: s.nr, l: l, server: sp.Server, konto: sp.Konten[id], chef: chef}
	if g.spieler == nil {
		g.spieler = map[string]*spieler{}
	}
	g.spieler[id] = p
	andere := map[string]bool{} // Namen, die jemand anderem gehören
	for x, k := range sp.Konten {
		if x != id {
			andere[k.Name] = true
		}
	}
	a := luanti.Auftrag{
		Befehle: chef,
		Konto: func(name string) (bool, bool) { // selbst eingetippte Namen gehen auch, aber nur zum Anmelden
			h := s.kontoHash(g, p.server, name)
			return !andere[h] && darfHeissen(name, chef), h == p.konto.Name && p.konto.Neu
		},
		Frei: func() bool { return l.stau.Load() < freierStau },
		Raus: func(b [][]byte) {
			t := make([]string, len(b))
			for i := range b {
				t[i] = base64.StdEncoding.EncodeToString(b[i])
			}
			l.sag(meldung{T: "luanti", Was: "p", Nr: p.nr, P: t})
		},
		Ende: func(e luanti.Ende) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if g.spieler[id] == p {
				delete(g.spieler, id)
			}
			m := meldung{T: "luanti", Was: "zu", Nr: p.nr, F: e.Grund}
			if e.Nein != nil {
				m.D, _ = json.Marshal(e.Nein)
			}
			l.sag(m)
		},
	}
	go func(v *luanti.Vermittler) { // Nachsehen, ob er da ist, dauert
		var si *luanti.Sitzung
		err := luanti.ErrStumm
		if v.Antwortet(p.server) {
			si, err = v.Oeffne(context.Background(), p.server, a)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err != nil {
			if g.spieler[id] == p {
				delete(g.spieler, id)
			}
			nein(err.Error())
			return
		}
		if p.sitzung = si; p.zu { // inzwischen getrennt
			si.Schluss()
			return
		}
		l.sag(meldung{T: "luanti", Was: "auf", Frage: e.Frage, Ok: true, Nr: p.nr})
	}(s.luanti)
	return nil
}

func darfHeissen(name string, chef bool) bool {
	return chef || len(name) < len(fuerLeitung) || !strings.EqualFold(name[:len(fuerLeitung)], fuerLeitung)
}

// trenneSpieler beendet Sitzungen. Das Schloss ist zu.
func (s *Server) trenneSpieler(g *gruppe, wen func(*spieler) bool) {
	for id, p := range g.spieler {
		if wen(p) {
			p.zu = true
			delete(g.spieler, id)
			if p.sitzung != nil {
				p.sitzung.Schluss()
			}
		}
	}
}

// PruefeSpiele trennt alle, deren Server nicht mehr freigegeben ist.
func (s *Server) PruefeSpiele() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.alle {
		s.trenneSpieler(g, func(p *spieler) bool { return s.luanti == nil || !s.luanti.Kennt(p.server) })
	}
}
