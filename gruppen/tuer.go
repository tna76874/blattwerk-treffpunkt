package gruppen

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strconv"
	"time"
)

// Einwahl mit PIN: Die Leitung öffnet eine Tür und bekommt dafür eine Nummer. Wer die Nummer nennt, darf mit genau ihrem
// Browser ein paar kurze Pakete wechseln. Beide beweisen einander die PIN (PAKE), dann schickt die Leitung eine persönliche
// Einladung. Der Server reicht nur durch: Er erfährt weder die PIN noch die Einladung.
const (
	maxTueren    = 5000
	maxKlopfende = 80 // je Tür
	klopfzeit    = 90 * time.Second
	klopfpakete  = 6
	klopfgroesse = 4000
)

func (s *Server) oeffneTuer(l *leitung, nonce string, e eingang) error {
	if !s.stimmt(l.gruppe.Pub, e.Zeichen, "tuer", s.name, nonce, l.gruppe.Id) {
		return errors.New("Das darf nur die Leitung")
	}
	s.schliesseTuer(l)
	if e.Id == "zu" {
		return nil
	}
	nr := e.Id
	if n, err := strconv.Atoi(nr); err != nil || n < 10 || n > 99999 || strconv.Itoa(n) != nr || s.tueren[nr] != nil {
		if len(s.tueren) >= maxTueren {
			return errors.New("Gerade sind zu viele Türen offen")
		}
		for bis := 10_000; ; bis = min(bis*2, 100_000) { // vierstellig, solange es geht: Kürzere fände ein Fremder schnell und könnte sie blockieren
			if nr = strconv.Itoa(1000 + rand.IntN(bis-1000)); s.tueren[nr] == nil {
				break
			}
		}
	}
	s.tueren[nr], l.tuer = l, nr
	l.sag(meldung{T: "tuer", Id: nr})
	return nil
}

func (s *Server) schliesseTuer(l *leitung) {
	if l.tuer != "" {
		delete(s.tueren, l.tuer)
		l.tuer = ""
	}
	for nr, k := range l.klopfende {
		delete(l.klopfende, nr)
		k.sag(meldung{T: "nein", F: "Die Einwahl mit PIN ist beendet"})
		k.schluss()
	}
}

// klopfe verbindet einen Gast ohne Ausweis mit der Leitung hinter der Tür.
func (s *Server) klopfe(l *leitung, e eingang) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.bei == nil {
		h := s.tueren[e.Id]
		if h == nil {
			return Nein("Diese PIN gilt hier nicht. Ist die Adresse richtig, und hat deine Lehrkraft Blattwerk gerade offen?")
		}
		if len(h.klopfende) >= maxKlopfende {
			return Nein("Gerade wählen sich zu viele ein, versuch es gleich noch einmal")
		}
		s.nr++
		l.nr, l.bei = s.nr, h
		h.klopfende[l.nr] = l
		l.nach(klopfzeit, l.schluss)
	}
	if l.pakete++; l.pakete > klopfpakete || len(e.D) > klopfgroesse || l.bei.klopfende[l.nr] != l {
		return errors.New("zu viel")
	}
	l.bei.sag(meldung{T: "klopf", Nr: l.nr, D: json.RawMessage(e.D)})
	return nil
}
