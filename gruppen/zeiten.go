package gruppen

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"
	_ "time/tzdata" // der Container kennt sonst keine Zeitzonen
)

// Spielzeiten auf dem Luanti-Server: Zeitfenster je Wochentag, Minuten am Tag und Spielzeit gegen gelöste Aufgaben. Die Leitung legt sie fest, gezählt und
// durchgesetzt wird hier, denn der Browser eines Kindes lässt sich verändern. Für die Leitung selbst gilt nichts davon.
// Welche Aufgaben jemand gelöst hat, weiß der Server nicht. Er bekommt nur eine Zahl gemeldet und lässt sie höchstens so schnell wachsen, wie ein Mensch rechnen
// kann. Die Belege liegen verschlüsselt in der Gruppe, nachgerechnet werden sie im Browser der Leitung (blattwerk/src/luanti/fleiss.ts).

type zeiten struct {
	Zone     string         `json:"zone"`               // etwa Europe/Berlin
	Fenster  []zeitfenster  `json:"fenster,omitempty"`  // keine: immer
	Minuten  int            `json:"minuten,omitempty"`  // am Tag, 0: so lange man will
	Person   map[string]int `json:"person,omitempty"`   // Kennung → Minuten am Tag statt Minuten, 0: so lange man will
	Aufgaben int            `json:"aufgaben,omitempty"` // so viele kosten Je Minuten Spielzeit, 0: keine
	Je       int            `json:"je,omitempty"`
	Zuerst   bool           `json:"zuerst,omitempty"` // schon vor dem ersten Spielen am Tag
}
type zeitfenster struct {
	Tag int `json:"tag"` // 0 Sonntag bis 6 Samstag
	Von int `json:"von"` // Minuten seit Mitternacht
	Bis int `json:"bis"`
}

// heute ist, was eine Person am laufenden Tag gespielt und geschafft hat.
type heute struct {
	Tag      string    `json:"tag"`
	Sekunden int       `json:"s,omitempty"`
	Aufgaben int       `json:"a,omitempty"`
	seit     time.Time // ab wann neue Aufgaben zählen
}

const (
	spieltakt     = 5 * time.Second
	jeAufgabe     = 6 * time.Second // schneller löst sie niemand
	maxAufVorrat  = 60              // so viele Aufgaben dürfen auf einmal gemeldet werden, wenn jemand ohne Netz geübt hat
	maxAufgaben   = 500
	bald          = 5 * 60 // Sekunden vor Schluss kommt der Hinweis
	keineSpielend = "Diese Spielzeiten kann ich nicht einhalten"
)

func (z *zeiten) ok() error {
	if z == nil {
		return nil
	}
	if _, err := time.LoadLocation(z.Zone); err != nil || z.Zone == "" || z.Zone == "Local" {
		return errors.New(keineSpielend + ": Die Zeitzone ist unbekannt")
	}
	falsch := z.Minuten < 0 || z.Minuten > 1440 || len(z.Fenster) > 50 || len(z.Person) > maxGesperrt || z.Aufgaben < 0 || z.Aufgaben > 100 || z.Aufgaben > 0 && (z.Je < 1 || z.Je > 1440)
	for _, f := range z.Fenster {
		falsch = falsch || f.Tag < 0 || f.Tag > 6 || f.Von < 0 || f.Bis > 1440 || f.Von >= f.Bis
	}
	for id, m := range z.Person {
		falsch = falsch || len(id) > 40 || m < 0 || m > 1440
	}
	if falsch {
		return errors.New(keineSpielend)
	}
	return nil
}

func (z *zeiten) gleich(b *zeiten) bool {
	return z == nil && b == nil || z != nil && b != nil && z.Zone == b.Zone && slices.Equal(z.Fenster, b.Fenster) && z.Minuten == b.Minuten && maps.Equal(z.Person, b.Person) && z.Aufgaben == b.Aufgaben && z.Je == b.Je && z.Zuerst == b.Zuerst
}

// auskunft sagt einer Person, wie es bei ihr steht. Rest: noch so viele Sekunden, -1: kein Ende. Grund: warum es nicht oder bald nicht mehr weitergeht.
type auskunft struct {
	Rest     int    `json:"rest"`
	Grund    string `json:"grund,omitempty"` // fenster, tag oder aufgaben
	Gespielt int    `json:"gespielt"`
	Aufgaben int    `json:"aufgaben"`
	Fehlen   int    `json:"fehlen,omitempty"` // Aufgaben bis zur nächsten Spielzeit
	Wieder   int64  `json:"wieder,omitempty"` // wann das nächste Fenster aufgeht, in Millisekunden
}

func (z *zeiten) steht(id string, h heute, jetzt time.Time) auskunft {
	a := auskunft{Rest: -1, Gespielt: h.Sekunden, Aufgaben: h.Aufgaben}
	if z == nil {
		return a
	}
	ort, err := time.LoadLocation(z.Zone)
	if err != nil {
		return auskunft{Grund: "fenster"}
	}
	enger := func(rest int, grund string) {
		if rest = max(rest, 0); a.Rest < 0 || rest < a.Rest {
			a.Rest, a.Grund = rest, grund
		}
	}
	if z.Aufgaben > 0 {
		bloecke := h.Aufgaben / z.Aufgaben
		if !z.Zuerst {
			bloecke++
		}
		enger(bloecke*z.Je*60-h.Sekunden, "aufgaben")
		a.Fehlen = z.Aufgaben - h.Aufgaben%z.Aufgaben
		if noch := h.Sekunden - (bloecke+1)*z.Je*60; noch >= 0 { // etwa wenn die Regel erst später am Tag strenger wurde
			a.Fehlen += (noch/(z.Je*60) + 1) * z.Aufgaben
		}
	}
	m, eigen := z.Person[id]
	if !eigen {
		m = z.Minuten
	}
	if m > 0 {
		enger(m*60-h.Sekunden, "tag")
	}
	if len(z.Fenster) > 0 {
		o := jetzt.In(ort)
		wand := func(tage, minuten int) time.Time { // mit Sommerzeit gerechnet
			return time.Date(o.Year(), o.Month(), o.Day()+tage, minuten/60, minuten%60, 0, 0, ort)
		}
		ende := time.Time{}
		for schritt := true; schritt; { // Fenster, die aneinanderstoßen, gelten als eines
			schritt = false
			ab := jetzt
			if !ende.IsZero() {
				ab = ende
			}
			for _, f := range z.Fenster {
				for tage := 0; tage < 8; tage++ {
					if int(o.Weekday()+time.Weekday(tage))%7 != f.Tag {
						continue
					}
					if bis := wand(tage, f.Bis); !wand(tage, f.Von).After(ab) && bis.After(ab) && bis.Sub(jetzt) < 7*24*time.Hour {
						ende, schritt = bis, true
						ab = bis
					}
				}
			}
		}
		if ende.IsZero() {
			enger(0, "fenster")
			a.Grund = "fenster"
			for _, f := range z.Fenster {
				for tage := 0; tage < 8; tage++ {
					if int(o.Weekday()+time.Weekday(tage))%7 == f.Tag {
						if v := wand(tage, f.Von); v.After(jetzt) && (a.Wieder == 0 || v.UnixMilli() < a.Wieder) {
							a.Wieder = v.UnixMilli()
						}
					}
				}
			}
		} else {
			enger(int(ende.Sub(jetzt)/time.Second), "fenster")
		}
	}
	return a
}

// tag holt den Zähler einer Person. Ein neuer Tag beginnt um Mitternacht in der Zeitzone der Leitung.
func (g *gruppe) tag(id string, jetzt time.Time) *heute {
	ort := time.UTC
	if g.Spiel != nil && g.Spiel.Zeiten != nil {
		if o, err := time.LoadLocation(g.Spiel.Zeiten.Zone); err == nil {
			ort = o
		}
	}
	d := jetzt.In(ort).Format(time.DateOnly)
	h := g.Heute[id]
	if h == nil || h.Tag != d {
		if g.Heute == nil {
			g.Heute = map[string]*heute{}
		}
		for x, y := range g.Heute { // Gestern geht niemanden mehr etwas an
			if y.Tag != d {
				delete(g.Heute, x)
			}
		}
		h = &heute{Tag: d}
		g.Heute[id] = h
	}
	return h
}

// melde nimmt eine Zahl gelöster Aufgaben an. Sie kann am selben Tag nur wachsen, und nicht schneller, als man rechnen kann.
func (h *heute) melde(n int, jetzt time.Time) {
	if h.seit.IsZero() {
		h.seit = jetzt.Add(-maxAufVorrat * jeAufgabe)
	}
	if spaetestens := jetzt.Add(-maxAufVorrat * jeAufgabe); h.seit.Before(spaetestens) {
		h.seit = spaetestens
	}
	if neu := min(n, maxAufgaben) - h.Aufgaben; neu > 0 {
		neu = min(neu, int(jetzt.Sub(h.seit)/jeAufgabe))
		h.Aufgaben += neu
		h.seit = h.seit.Add(time.Duration(neu) * jeAufgabe)
	}
}

// Zeittakt zählt die Spielzeit und trennt, wessen Zeit um ist. Läuft, solange der Server läuft.
func (s *Server) Zeittakt(ende <-chan struct{}) {
	t := time.NewTicker(spieltakt)
	defer t.Stop()
	alt, sichern := s.Jetzt(), 0
	for {
		select {
		case <-ende:
			s.SichereZeiten()
			return
		case <-t.C:
			jetzt := s.Jetzt()
			s.zaehleZeit(min(max(jetzt.Sub(alt), 0), 4*spieltakt))
			alt = jetzt
			if sichern++; sichern%12 == 0 {
				s.SichereZeiten()
			}
		}
	}
}

func (s *Server) zaehleZeit(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jetzt := s.Jetzt()
	for _, g := range s.alle {
		if g.Spiel == nil || g.Spiel.Zeiten == nil {
			continue
		}
		for id, p := range g.spieler {
			if p.chef || p.sitzung == nil {
				continue
			}
			h := g.tag(id, jetzt)
			p.bruch += d
			h.Sekunden += int(p.bruch / time.Second)
			p.bruch %= time.Second
			s.zeitNeu = true
			a := g.Spiel.Zeiten.steht(id, *h, jetzt)
			if a.Rest == 0 {
				s.schickeZeit(p.l, "zeit", a)
				s.trenneSpieler(g, func(x *spieler) bool { return x == p })
			} else if stufe := warnstufe(a.Rest); stufe != p.stufe {
				if p.stufe = stufe; stufe > 0 {
					s.schickeZeit(p.l, "zeit", a)
				}
			}
		}
	}
}

// warnstufe: 1 in den letzten fünf Minuten, 2 in der letzten.
func warnstufe(rest int) int {
	switch {
	case rest < 0 || rest > bald:
		return 0
	case rest > 60:
		return 1
	}
	return 2
}

func (s *Server) schickeZeit(l *leitung, was string, a auskunft) {
	d, _ := json.Marshal(a)
	l.sag(meldung{T: "luanti", Was: was, D: d})
}

// SichereZeiten schreibt die Zähler in die Datei, damit ein Neustart niemandem neue Spielzeit schenkt.
func (s *Server) SichereZeiten() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.zeitNeu && (ablage{s.salz, s.alle}).schreib(s.datei) == nil {
		s.zeitNeu = false
	}
}
