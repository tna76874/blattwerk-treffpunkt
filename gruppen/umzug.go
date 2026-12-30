package gruppen

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"time"
)

// Umzug: Jemand nimmt seine Sitzung auf ein anderes eigenes Gerät mit. Das alte Gerät öffnet eine Tür und zeigt sie als QR-Code
// oder als Einmalcode, das neue nennt sie. Dann reicht der Server zwischen genau diesen beiden Paketen hin und her. Einen Ausweis
// braucht dafür niemand: Beide beweisen einander das Geheimnis aus dem Code (PAKE), der Server kennt nur die vier Zeichen der Tür.
// Er hebt nichts auf, schreibt nichts mit, und nach wenigen Minuten ist die Tür zu. Gegenstück: blattwerk/src/treff/umzug.ts.
const (
	maxUmzuege      = 2000
	umzugGaeste     = 5                // so viele dürfen es je Tür nacheinander versuchen
	umzugWartet     = 6 * time.Minute  // bis das andere Gerät da ist
	umzugDauer      = 15 * time.Minute // insgesamt
	umzugMenge      = 60_000_000       // Bytes je Richtung
	umzugZeichen    = "ACDEFHJKLMNPQRTUVWXY34679"
	umzugTuerlaenge = 4
)

type umzug struct {
	id       string
	alt, neu *leitung
	gaeste   int
}

func (s *Server) umzugTuer() string {
	for {
		b := make([]byte, umzugTuerlaenge)
		for i := range b {
			b[i] = umzugZeichen[rand.IntN(len(umzugZeichen))]
		}
		if s.umzuege[string(b)] == nil {
			return string(b)
		}
	}
}

func post(was string) meldung { return meldung{T: "umzug", Was: was} }

// ziehtUm bedient eine Leitung ohne Ausweis, die umziehen will.
func (s *Server) ziehtUm(l *leitung, e eingang) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := l.umzug
	switch e.Was {
	case "auf":
		if u != nil {
			return errors.New("schon offen")
		}
		if len(s.umzuege) >= maxUmzuege {
			return Nein("Gerade ziehen zu viele um, versuch es gleich noch einmal")
		}
		u = &umzug{id: s.umzugTuer(), alt: l}
		s.umzuege[u.id], l.umzug = u, u
		l.nach(umzugWartet, func() {
			s.mu.Lock()
			allein := u.neu == nil
			s.mu.Unlock()
			if allein {
				l.schluss()
			}
		})
		l.nach(umzugDauer, l.schluss)
		m := post("tuer")
		m.Id = u.id
		l.sag(m)
	case "an":
		if u != nil {
			return errors.New("schon da")
		}
		u = s.umzuege[e.Id]
		if u == nil {
			return Nein("Diesen Code gibt es nicht mehr. Lass dir auf dem anderen Gerät einen neuen zeigen")
		}
		if u.neu != nil {
			return Nein("Mit diesem Code ist schon ein Gerät verbunden")
		}
		if u.gaeste++; u.gaeste > umzugGaeste {
			return Nein("Dieser Code gilt nicht mehr. Lass dir einen neuen zeigen")
		}
		u.neu, l.umzug = l, u
		l.nach(umzugDauer, l.schluss)
		u.alt.sag(post("da"))
		l.sag(post("da"))
	case "p":
		x := u.anderer(l)
		if l.menge += len(e.D); x == nil || l.menge > umzugMenge {
			return errors.New("niemand da oder zu viel")
		}
		if s.umzugStau() > fremdGesamt {
			return Nein("Gerade ziehen zu viele um, versuch es gleich noch einmal")
		}
		m := post("p")
		m.D = json.RawMessage(e.D)
		x.sag(m)
	case "raus": // das alte Gerät weist jemanden ab, der den Code nicht kennt oder nicht gemeint ist
		if u == nil || u.alt != l {
			return errors.New("das geht nicht")
		}
		if g := u.neu; g != nil {
			u.neu, g.umzug = nil, nil
			g.sag(meldung{T: "nein", F: "Das andere Gerät hat abgelehnt"})
			g.schluss()
		}
	default:
		return errors.New("unbekannt")
	}
	return nil
}

// umzugStau zählt, was bei allen Umzügen zusammen gerade auf langsame Geräte wartet.
func (s *Server) umzugStau() (n int64) {
	for _, u := range s.umzuege {
		n += u.alt.stau.Load()
		if u.neu != nil {
			n += u.neu.stau.Load()
		}
	}
	return
}

func (u *umzug) anderer(l *leitung) *leitung {
	if u == nil {
		return nil
	}
	if u.alt == l {
		return u.neu
	}
	return u.alt
}

// umzugWeg räumt auf, wenn eine der beiden Leitungen endet. Das Schloss ist zu.
func (s *Server) umzugWeg(l *leitung) {
	u := l.umzug
	if u == nil {
		return
	}
	l.umzug = nil
	if x := u.anderer(l); x != nil {
		x.sag(post("weg"))
	}
	if u.neu == l {
		u.neu = nil
		return
	}
	delete(s.umzuege, u.id)
	if u.neu != nil {
		u.neu.umzug = nil
		u.neu.schluss()
	}
}
