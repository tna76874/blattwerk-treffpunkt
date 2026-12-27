package gruppen

import (
	"encoding/base64"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// Eine Marke ist ein versiegelter Zettel mit fortlaufender Nummer. Der Server kann ihn nicht lesen. Er sorgt nur für eines: Ersetzen darf ihn, wer die
// jetzige Nummer nennt. Wollen zwei zugleich, gewinnt genau einer. Daran hängt, welcher Spielstand einer gemeinsamen Welt gilt (Gegenstück:
// blattwerk/src/luanti/welt). Der Spielstand selbst liegt bei den Mitgliedern, nie hier.
type marke struct {
	Nr int64  `json:"nr"`
	D  string `json:"d"`

	// Nur im Arbeitsspeicher, nach einem Neustart weiß der Server davon nichts mehr:
	halter string    // Kennung dessen, der sie gerade hält
	bis    time.Time // solange darf sie niemand anderes setzen
}

const (
	maxMarken = 4    // je Gruppe
	maxMarke  = 4000 // Zeichen
	haltezeit = 20 * time.Second
)

var markenname = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// setzeMarke liest (Nr < 0), hält (Halt) oder ersetzt eine Marke. Anlegen, vergessen und einer führenden Person wegnehmen darf sie nur die Leitung.
func (s *Server) setzeMarke(l *leitung, nonce string, e eingang) error {
	g := l.gruppe
	if !markenname.MatchString(e.Name) || len(e.Marke) > maxMarke {
		return errors.New("Unbrauchbare Marke")
	}
	m, j := g.Marken[e.Name], s.Jetzt()
	antwort := func(ok bool, f string) error {
		a := meldung{T: "marke", Name: e.Name, Frage: e.Frage, Ok: ok, F: f}
		if m != nil {
			a.Nr, a.Marke = m.Nr, m.D
		}
		l.sag(a)
		return nil
	}
	if e.Nr < 0 {
		return antwort(true, "")
	}
	chef := len(e.Zeichen) > 0
	if chef && !s.stimmt(g.Pub, e.Zeichen, "marke", s.name, nonce, g.Id, e.Name, strconv.FormatInt(e.Nr, 10), e.Marke) {
		return errors.New("Das darf nur die Leitung")
	}
	if e.Halt {
		if m == nil || m.Nr != e.Nr || m.halter != l.id {
			return antwort(false, "alt")
		}
		m.bis = j.Add(haltezeit)
		return antwort(true, "")
	}
	if chef && e.Marke == "" { // vergessen
		if m == nil {
			return antwort(true, "")
		}
		alt := g.Marken
		g.Marken = kopie(alt)
		delete(g.Marken, e.Name)
		if s.sichere(g) != nil {
			g.Marken = alt
			return errors.New("Das hat nicht geklappt")
		}
		m = nil
		return antwort(true, "")
	}
	if e.Marke == "" {
		return errors.New("Unbrauchbare Marke")
	}
	if _, err := base64.StdEncoding.DecodeString(e.Marke); err != nil {
		return errors.New("Unbrauchbare Marke")
	}
	switch {
	case m == nil && !chef:
		return antwort(false, "fehlt")
	case m == nil && len(g.Marken) >= maxMarken:
		return antwort(false, "voll")
	case m == nil && e.Nr != 0 && !chef, m != nil && m.Nr != e.Nr:
		return antwort(false, "alt")
	case m != nil && !chef && m.halter != "" && m.halter != l.id && j.Before(m.bis):
		return antwort(false, "gehalten")
	}
	neu := &marke{Nr: e.Nr + 1, D: e.Marke}
	if !e.Frei {
		neu.halter, neu.bis = l.id, j.Add(haltezeit)
	}
	alt := g.Marken
	g.Marken = kopie(alt)
	g.Marken[e.Name] = neu
	if s.sichere(g) != nil { // erst auf der Platte, dann gilt es
		g.Marken = alt
		return errors.New("Das hat nicht geklappt")
	}
	m = neu
	for _, x := range g.da {
		if x != l {
			x.sag(meldung{T: "marke", Name: e.Name, Nr: m.Nr, Marke: m.D})
		}
	}
	return antwort(true, "")
}

func kopie(a map[string]*marke) map[string]*marke {
	b := make(map[string]*marke, len(a)+1)
	for k, v := range a {
		b[k] = v
	}
	return b
}

// loseMarken gibt frei, was ein gesperrtes Mitglied gerade führt.
func (g *gruppe) loseMarken(gesperrt []string) {
	for _, m := range g.Marken {
		if slices.Contains(gesperrt, m.halter) {
			m.halter = ""
		}
	}
}
