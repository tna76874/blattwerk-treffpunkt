package luanti

import (
	"encoding/binary"
	"errors"
	"time"
)

// strang ist ein Ende einer Luanti-Verbindung: Reihenfolge, Bestätigungen, Wiederholungen und Teilpakete. Der Treffpunkt hat zu jeder Sitzung zwei
// davon, eines zum Browser und eines zum Luanti-Server. Dazwischen gibt es nur ganze Nachrichten. Kein Byte der Verpackung wandert durch, also
// kann auch nichts Verbotenes in ihr stecken: weder auf Teilpakete verteilt noch in mehreren Lagen. Eine verworfene Nachricht ist trotzdem bestätigt,
// die Verbindung bleibt deshalb nie an ihr hängen.
//
// Die Schicht selbst beschreibt luanti/src/network/mtp. Der strang kennt weder Netz noch Uhr, das macht ihn prüfbar.
type strang struct {
	host    bool   // spricht als Server, also mit einem Browser
	ich     uint16 // eigene Nummer im Kopf jedes Pakets
	gast    uint16 // Nummer der Gegenseite, wenn sie ein Client ist
	groesse int    // Bytes je Paket
	fenster int    // unbestätigte Pakete je Kanal
	hoechst int    // Bytes je Nachricht, die hereinkommt
	k       [kanaele]kanal

	raus    func([]byte)   // ein fertiges Paket abschicken
	frei    func() bool    // Darf gerade Neues hinaus? Bestätigungen gehen immer.
	annahme func(int) bool // Darf gerade Neues herein? Sonst bleibt es unbestätigt und kommt später noch einmal.

	speicher  int // Bytes halber Nachrichten
	wartend   int // Bytes in Schlangen und unterwegs
	rtt       time.Duration
	gehoert   time.Time
	gesprochn time.Time
	zu        bool // die Gegenseite hat sich verabschiedet
	unsinn    int  // unlesbare Pakete
}

const (
	kennung  = 0x4f457403
	kanaele  = 3
	kopf     = 7
	anfang   = 65500 // erste Nummer
	hostNr   = 1
	gastNr   = 2
	maxLesen = 1500

	artSteuer, artGanz, artTeil, artSicher         = 0, 1, 2, 3
	steuerDa, steuerNummer, steuerPing, steuerEnde = 0, 1, 2, 3

	vorlauf       = 4096      // so viele Pakete dürfen der Reihe voraus sein
	maxVorlauf    = 6_000_000 // und so viele Bytes
	maxHalbe      = 8         // angefangene Nachrichten je Kanal
	halbeZeit     = 30 * time.Second
	pingzeit      = 5 * time.Second
	stillzeit     = 30 * time.Second
	unterwegszeit = 30 * time.Second
)

var errStill = errors.New("antwortet nicht mehr")

// nachricht ist, was Luanti wirklich sagt: zwei Bytes Art, dann der Inhalt.
type nachricht struct {
	kanal  byte
	sicher bool
	b      []byte
}

type kanal struct {
	erwartet uint16            // nächste Nummer der Gegenseite
	voraus   map[uint16][]byte // schon da, aber noch nicht dran
	vorausB  int
	halbe    map[uint16]*halb

	naechste uint16 // eigene Nummer
	teilnr   uint16
	schlange []*sendung
	weg      []*unterwegs // nach Nummer geordnet
}

type halb struct {
	teile  [][]byte
	da     int
	summe  int
	sicher bool
	seit   time.Time
}

type sendung struct {
	b     []byte
	teile int // 0: passt in ein Paket
	i     int
	nr    uint16
}

type unterwegs struct {
	nr    uint16
	b     []byte
	seit  time.Time // erstes Mal
	zul   time.Time
	oft   int
	zeigt bool
}

func neuerStrang(host bool, groesse, fenster, hoechst int, jetzt time.Time, raus func([]byte)) *strang {
	s := &strang{host: host, groesse: groesse, fenster: fenster, hoechst: hoechst, raus: raus, gehoert: jetzt, gesprochn: jetzt, frei: func() bool { return true }, annahme: func(int) bool { return true }}
	for i := range s.k {
		s.k[i] = kanal{erwartet: anfang, naechste: anfang, teilnr: anfang, voraus: map[uint16][]byte{}, halbe: map[uint16]*halb{}}
	}
	if host {
		s.ich, s.gast = hostNr, gastNr
	}
	return s
}

// melde beginnt das Gespräch. Der Server nennt dem Client dessen Nummer, der Client schickt nur etwas Leeres, damit er bemerkt wird.
func (s *strang) melde(jetzt time.Time) {
	b := []byte{artGanz, 0, 0}
	if s.host {
		b = []byte{artSteuer, steuerNummer, byte(s.gast >> 8), byte(s.gast)}
	}
	s.sicher(0, b, jetzt)
}

func (s *strang) pack(kanal byte, b ...[]byte) []byte {
	n := kopf
	for _, x := range b {
		n += len(x)
	}
	p := binary.BigEndian.AppendUint32(make([]byte, 0, n), kennung)
	p = binary.BigEndian.AppendUint16(p, s.ich)
	p = append(p, kanal)
	for _, x := range b {
		p = append(p, x...)
	}
	return p
}

func (s *strang) schick(p []byte, jetzt time.Time) { s.gesprochn = jetzt; s.raus(p) }

// sicher schickt ein Paket, das wiederholt wird, bis die Gegenseite es bestätigt.
func (s *strang) sicher(kanal byte, b []byte, jetzt time.Time) {
	k := &s.k[kanal]
	p := s.pack(kanal, []byte{artSicher, byte(k.naechste >> 8), byte(k.naechste)}, b)
	k.weg = append(k.weg, &unterwegs{nr: k.naechste, b: p, seit: jetzt, zul: jetzt})
	k.naechste++
	s.wartend += len(p)
	s.schick(p, jetzt)
}

// sende nimmt eine ganze Nachricht. Unsicheres geht sofort oder gar nicht.
func (s *strang) sende(n nachricht, jetzt time.Time) {
	k := &s.k[n.kanal]
	if n.sicher {
		x := &sendung{b: n.b}
		if platz := s.groesse - kopf - 3; len(n.b)+1 > platz {
			x.teile = (len(n.b) + platz - 8) / (platz - 7)
			x.nr = k.teilnr
			k.teilnr++
		}
		if x.teile <= 0xffff {
			k.schlange = append(k.schlange, x)
			s.wartend += len(n.b)
		}
		s.schiebe(jetzt)
		return
	}
	if !s.frei() {
		return
	}
	platz := s.groesse - kopf
	if len(n.b)+1 <= platz {
		s.schick(s.pack(n.kanal, []byte{artGanz}, n.b), jetzt)
		return
	}
	teile := (len(n.b) + platz - 8) / (platz - 7)
	if teile > 200 {
		return
	}
	for i := range teile {
		s.schick(s.pack(n.kanal, teilkopf(k.teilnr, teile, i), n.b[i*(platz-7):min(len(n.b), (i+1)*(platz-7))]), jetzt)
	}
	k.teilnr++
}

func teilkopf(nr uint16, teile, i int) []byte {
	return []byte{artTeil, byte(nr >> 8), byte(nr), byte(teile >> 8), byte(teile), byte(i >> 8), byte(i)}
}

// schiebe füllt das Fenster aus den Schlangen.
func (s *strang) schiebe(jetzt time.Time) {
	platz := s.groesse - kopf - 3 - 7
	for i := range s.k {
		k := &s.k[i]
		for len(k.schlange) > 0 && s.offen(k) && s.frei() {
			x := k.schlange[0]
			if x.teile == 0 {
				s.wartend -= len(x.b)
				s.sicher(byte(i), append([]byte{artGanz}, x.b...), jetzt)
				k.schlange = k.schlange[1:]
				continue
			}
			t := x.b[x.i*platz : min(len(x.b), (x.i+1)*platz)]
			s.wartend -= len(t)
			s.sicher(byte(i), append(teilkopf(x.nr, x.teile, x.i), t...), jetzt)
			if x.i++; x.i == x.teile {
				k.schlange = k.schlange[1:]
			}
		}
	}
}

// offen zählt vom ältesten Unbestätigten an, sonst liefe die Gegenseite aus ihrem Fenster.
func (s *strang) offen(k *kanal) bool {
	return len(k.weg) == 0 || int(k.naechste-k.weg[0].nr) < s.fenster
}

// nimm liest ein Paket und gibt die Nachrichten, die damit vollständig sind.
func (s *strang) nimm(p []byte, jetzt time.Time) (l []nachricht) {
	if len(p) <= kopf || len(p) > maxLesen || binary.BigEndian.Uint32(p) != kennung || p[6] >= kanaele {
		s.unsinn++
		return nil
	}
	von, nr := binary.BigEndian.Uint16(p[4:]), p[6]
	if s.host && von != 0 && von != s.gast || !s.host && von != hostNr {
		s.unsinn++
		return nil
	}
	s.gehoert = jetzt
	k, b := &s.k[nr], p[kopf:]
	if b[0] != artSicher {
		return s.innen(l, nr, b, false, jetzt)
	}
	if len(b) < 4 {
		s.unsinn++
		return nil
	}
	seq := binary.BigEndian.Uint16(b[1:])
	b = b[3:]
	switch vor := seq - k.erwartet; {
	case vor >= 0x8000: // schon gehabt, die Bestätigung ging verloren
		s.bestaetige(nr, seq, jetzt)
		return nil
	case vor >= vorlauf, !s.annahme(len(b)):
		return nil
	case vor > 0:
		if k.voraus[seq] == nil {
			if k.vorausB+len(b) > maxVorlauf {
				return nil
			}
			k.voraus[seq] = append([]byte{}, b...)
			k.vorausB += len(b)
		}
		s.bestaetige(nr, seq, jetzt)
		return nil
	}
	s.bestaetige(nr, seq, jetzt)
	for b != nil {
		k.erwartet++
		l = s.innen(l, nr, b, true, jetzt)
		b = k.voraus[k.erwartet]
		delete(k.voraus, k.erwartet)
		k.vorausB -= len(b)
	}
	return l
}

func (s *strang) bestaetige(kanal byte, seq uint16, jetzt time.Time) {
	s.schick(s.pack(kanal, []byte{artSteuer, steuerDa, byte(seq >> 8), byte(seq)}), jetzt)
}

func (s *strang) innen(l []nachricht, nr byte, b []byte, sicher bool, jetzt time.Time) []nachricht {
	k := &s.k[nr]
	switch {
	case b[0] == artGanz && len(b) >= 3:
		if b[1] == 0 && b[2] == 0 { // das leere Paket, mit dem sich jeder meldet
			return l
		}
		if len(b)-1 <= s.hoechst && (sicher || s.annahme(len(b))) {
			return append(l, nachricht{nr, sicher, append([]byte{}, b[1:]...)})
		}
	case b[0] == artTeil && len(b) > 7:
		if b = s.fuege(k, b, sicher, jetzt); len(b) >= 2 {
			return append(l, nachricht{nr, sicher, b})
		}
	case b[0] == artSteuer && len(b) >= 2:
		switch {
		case b[1] == steuerDa && len(b) >= 4:
			s.angekommen(k, binary.BigEndian.Uint16(b[2:]), jetzt)
		case b[1] == steuerNummer && len(b) >= 4 && !s.host && s.ich == 0:
			s.ich = binary.BigEndian.Uint16(b[2:])
			for i := range s.k { // auch was noch unterwegs ist, trägt jetzt die Nummer
				for _, u := range s.k[i].weg {
					binary.BigEndian.PutUint16(u.b[4:], s.ich)
				}
			}
		case b[1] == steuerEnde:
			s.zu = true
		}
	default: // auch: sicher in sicher
		s.unsinn++
	}
	return l
}

// fuege setzt eine Nachricht aus Teilen zusammen. Was nicht passt, fällt weg.
func (s *strang) fuege(k *kanal, b []byte, sicher bool, jetzt time.Time) []byte {
	nr, teile, i := binary.BigEndian.Uint16(b[1:]), int(binary.BigEndian.Uint16(b[3:])), int(binary.BigEndian.Uint16(b[5:]))
	b = b[7:]
	if i >= teile || teile > s.hoechst/64+2 {
		s.unsinn++
		return nil
	}
	h := k.halbe[nr]
	if h != nil && (len(h.teile) != teile || h.sicher != sicher) {
		s.wirfHalbe(k, nr)
		s.unsinn++
		return nil
	}
	if h == nil {
		if len(k.halbe) >= maxHalbe { // die älteste weicht
			alt, seit := uint16(0), jetzt.Add(time.Hour)
			for n, x := range k.halbe {
				if x.seit.Before(seit) {
					alt, seit = n, x.seit
				}
			}
			s.wirfHalbe(k, alt)
		}
		h = &halb{teile: make([][]byte, teile), sicher: sicher, seit: jetzt, summe: teile * 24}
		k.halbe[nr] = h
		s.speicher += h.summe
	}
	if h.teile[i] != nil {
		return nil
	}
	h.teile[i] = append([]byte{}, b...)
	h.da++
	h.summe += len(b)
	s.speicher += len(b)
	h.seit = jetzt
	if h.summe-teile*24 > s.hoechst {
		s.wirfHalbe(k, nr)
		s.unsinn++
		return nil
	}
	if h.da < teile {
		return nil
	}
	ganz := make([]byte, 0, h.summe-teile*24)
	for _, t := range h.teile {
		ganz = append(ganz, t...)
	}
	s.wirfHalbe(k, nr)
	return ganz
}

func (s *strang) wirfHalbe(k *kanal, nr uint16) {
	if h := k.halbe[nr]; h != nil {
		s.speicher -= h.summe
		delete(k.halbe, nr)
	}
}

func (s *strang) angekommen(k *kanal, seq uint16, jetzt time.Time) {
	for i, u := range k.weg {
		if u.nr != seq {
			continue
		}
		if u.oft == 0 {
			if r := jetzt.Sub(u.seit); s.rtt == 0 {
				s.rtt = r
			} else {
				s.rtt = (s.rtt*7 + r) / 8
			}
		}
		s.wartend -= len(u.b)
		k.weg = append(k.weg[:i], k.weg[i+1:]...)
		break
	}
	s.schiebe(jetzt)
}

// takt wiederholt Unbestätigtes und merkt, wenn die Gegenseite weg ist.
func (s *strang) takt(jetzt time.Time) error {
	warte, laenger := min(max(s.rtt*2, 150*time.Millisecond), 2*time.Second), 3
	if s.host { // Hinter dem Browser liegt eine sichere Verbindung, da geht fast nie etwas verloren.
		warte, laenger = max(warte, 1500*time.Millisecond), 1
	} else if s.rtt == 0 {
		warte = 500 * time.Millisecond
	}
	for i := range s.k {
		k := &s.k[i]
		for n, h := range k.halbe {
			if !h.sicher && jetzt.Sub(h.seit) > halbeZeit {
				s.wirfHalbe(k, n)
			}
		}
		for n, u := range k.weg {
			if jetzt.Sub(u.seit) > unterwegszeit {
				return errStill
			}
			if n >= 64 || !s.frei() {
				break
			}
			if w := warte << min(u.oft, laenger); jetzt.Sub(u.zul) > min(w, 4*time.Second) {
				u.oft++
				u.zul = jetzt
				s.schick(u.b, jetzt)
			}
		}
	}
	s.schiebe(jetzt)
	if jetzt.Sub(s.gehoert) > stillzeit {
		return errStill
	}
	if jetzt.Sub(s.gesprochn) > pingzeit && (s.host || s.ich != 0) {
		s.schick(s.pack(0, []byte{artSteuer, steuerPing}), jetzt)
	}
	return nil
}

// ade verabschiedet sich, damit die Gegenseite nicht erst warten muss.
func (s *strang) ade(jetzt time.Time) {
	for range 2 {
		s.schick(s.pack(0, []byte{artSteuer, steuerEnde}), jetzt)
	}
}
