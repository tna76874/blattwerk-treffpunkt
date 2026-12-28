package luanti

import (
	"net"
	"sync"
	"time"
)

// Grenzen je Sitzung. Der Rest steht bei Vermittler.
const (
	paketeJeS, paketeStoss = 2000, 4000 // vom Browser; das meiste sind Bestätigungen
	bytesJeS, bytesStoss   = 300e3, 2e6
	saetzeJeS, saetzeStoss = 150, 500 // ganze Nachrichten an den Luanti-Server
	hereinJeS, hereinStoss = 4e6, 12e6

	stauBrowser = 4 << 20   // so viel darf auf einen langsamen Browser warten
	stauServer  = 512 << 10 // und so viel auf den Luanti-Server
	erstesWort  = 10 * time.Second
	anmeldezeit = 60 * time.Second
	buendel     = 48 << 10
)

// Auftrag beschreibt, wer spielen will und wohin die Pakete gehen.
type Auftrag struct {
	Konto   func(name string) (darf, neu bool)
	Befehle bool             // Leitung
	Raus    func(p [][]byte) // an den Browser
	Frei    func() bool      // Nimmt die Verbindung zum Browser gerade mehr an?
	Ende    func(e Ende)     // genau einmal, wenn es aus ist
}

// Ende sagt, warum eine Sitzung vorbei ist.
type Ende struct {
	Grund string     // siehe unten
	Nein  *Ablehnung // was der Luanti-Server gesagt hat
}

const (
	GrundGegangen  = "gegangen"  // der Browser hat aufgehört
	GrundGetrennt  = "getrennt"  // Leitung oder Treffpunkt
	GrundAbgelehnt = "abgelehnt" // der Luanti-Server wollte nicht
	GrundFremd     = "fremd"     // Benutzername gehört nicht dazu
	GrundStumm     = "stumm"     // der Luanti-Server antwortet nicht
	GrundAusfall   = "ausfall"   // er hat mittendrin aufgehört
	GrundZeit      = "zeit"      // Höchstdauer
)

// Sitzung verbindet einen Browser mit einem Luanti-Server. Alles läuft in einer einzigen Goroutine.
type Sitzung struct {
	a       Auftrag
	c       *net.UDPConn
	rein    chan [][]byte
	netz    chan []byte
	tot     chan struct{}
	schluss chan string
	einm    sync.Once

	browser, server *strang
	f               *filter
	stapel          [][]byte
	stapelB         int
}

// Herein nimmt Pakete vom Browser. Ist gerade kein Platz, fallen sie weg: Wichtiges schickt Luanti noch einmal.
func (s *Sitzung) Herein(p [][]byte) {
	select {
	case s.rein <- p:
	default:
	}
}

// Schluss beendet die Sitzung von außen.
func (s *Sitzung) Schluss() { s.einm.Do(func() { s.schluss <- GrundGetrennt }) }

// eimer lässt im Mittel je Sekunden durch und dazwischen einen Stoß.
type eimer struct {
	je, voll, da float64
	zuletzt      time.Time
}

func (e *eimer) fuelle(jetzt time.Time) {
	if !e.zuletzt.IsZero() {
		e.da += e.je * jetzt.Sub(e.zuletzt).Seconds()
	} else {
		e.da = e.voll
	}
	e.da, e.zuletzt = min(e.da, e.voll), jetzt
}

func neueSitzung(z net.UDPAddr, r Regel, a Auftrag) (*Sitzung, error) {
	c, err := net.DialUDP("udp", nil, &z) // eigener Anschluss, verbunden: Das System verwirft alles, was nicht vom Ziel kommt
	if err != nil {
		return nil, err
	}
	c.SetReadBuffer(1 << 20)
	return &Sitzung{a: a, c: c, rein: make(chan [][]byte, 256), netz: make(chan []byte, 1024), tot: make(chan struct{}), schluss: make(chan string, 1), f: neuerFilter(r, a.Konto, a.Befehle)}, nil
}

func (s *Sitzung) lausche() {
	defer close(s.tot)
	b := make([]byte, 65536)
	for {
		n, err := s.c.Read(b)
		if err != nil {
			return // geschlossen oder „hier lauscht niemand“
		}
		select {
		case s.netz <- append([]byte{}, b[:n]...):
		default:
		}
	}
}

func (s *Sitzung) laufe(dauer time.Duration) {
	e := Ende{Grund: GrundAusfall}
	defer func() {
		if recover() != nil { // ein Fehler hier darf nie den ganzen Treffpunkt treffen
			e = Ende{Grund: GrundAusfall}
		}
		s.c.Close()
		s.a.Ende(e)
	}()
	go s.lausche()
	e = s.schleife(dauer)
	j := time.Now()
	s.browser.ade(j)
	s.server.ade(j)
	s.leere()
}

func (s *Sitzung) leere() {
	if len(s.stapel) > 0 {
		s.a.Raus(s.stapel)
		s.stapel, s.stapelB = nil, 0
	}
}

func (s *Sitzung) schleife(dauer time.Duration) Ende {
	start := time.Now()
	jetzt := start
	pakete, bytes := &eimer{je: paketeJeS, voll: paketeStoss}, &eimer{je: bytesJeS, voll: bytesStoss}
	saetze, herein := &eimer{je: saetzeJeS, voll: saetzeStoss}, &eimer{je: hereinJeS, voll: hereinStoss}
	fuelle := func() {
		jetzt = time.Now()
		for _, x := range []*eimer{pakete, bytes, saetze, herein} {
			x.fuelle(jetzt)
		}
	}
	fuelle()

	s.server = neuerStrang(false, 512, 128, maxHerein, start, func(p []byte) { s.c.Write(p) })
	s.browser = neuerStrang(true, 1400, 256, maxHinaus+2, start, func(p []byte) {
		s.stapel = append(s.stapel, p)
		if s.stapelB += len(p); s.stapelB > buendel {
			s.leere()
		}
	})
	s.browser.frei = s.a.Frei
	s.browser.annahme = func(int) bool { return s.server.wartend < stauServer && saetze.da >= 1 }
	s.server.annahme = func(n int) bool {
		if herein.da < 0 || s.browser.wartend > stauBrowser {
			return false
		}
		herein.da -= float64(n)
		return true
	}
	s.server.melde(jetzt)

	takt := time.NewTicker(50 * time.Millisecond)
	defer takt.Stop()
	schub := time.NewTimer(time.Hour)
	defer schub.Stop()
	begruesst, gestellt := false, false
	var bis time.Time // nach einer Ablehnung: noch kurz warten, damit sie ankommt
	for {
		select {
		case g := <-s.schluss:
			return Ende{Grund: g}
		case l := <-s.rein:
			fuelle()
			for _, p := range l {
				if pakete.da < 1 || bytes.da < float64(len(p)) {
					break
				}
				pakete.da--
				bytes.da -= float64(len(p))
				for _, n := range s.browser.nimm(p, jetzt) {
					saetze.da--
					if n, ok := s.f.hinaus(n, jetzt); ok {
						s.server.sende(n, jetzt)
					}
				}
			}
			if s.f.fremd {
				return Ende{Grund: GrundFremd}
			}
		case p := <-s.netz:
			fuelle()
			for i := 0; ; i++ {
				for _, n := range s.server.nimm(p, jetzt) {
					if n, ok := s.f.herein(n, jetzt); ok {
						s.browser.sende(n, jetzt)
					}
				}
				if i > 100 || len(s.netz) == 0 {
					break
				}
				p = <-s.netz
			}
			if !begruesst && s.server.ich != 0 { // erst jetzt erfährt der Browser, dass er verbunden ist
				begruesst = true
				s.browser.melde(jetzt)
			}
		case <-s.tot:
			if len(s.netz) > 0 { // erst noch hören, was er zuletzt gesagt hat
				continue
			}
			if s.f.nein != nil {
				return Ende{GrundAbgelehnt, s.f.nein}
			}
			if !begruesst {
				return Ende{Grund: GrundStumm}
			}
			return Ende{Grund: GrundAusfall}
		case <-schub.C:
			gestellt = false
			s.leere()
		case <-takt.C:
			fuelle()
			if s.browser.takt(jetzt) != nil {
				return Ende{Grund: GrundGegangen}
			}
			if s.server.takt(jetzt) != nil {
				return Ende{Grund: GrundAusfall}
			}
			switch {
			case !begruesst && jetzt.Sub(start) > erstesWort:
				return Ende{Grund: GrundStumm}
			case s.f.stand == anmelden && jetzt.Sub(start) > anmeldezeit:
				return Ende{Grund: GrundGegangen}
			case jetzt.Sub(start) > dauer:
				return Ende{Grund: GrundZeit}
			case !bis.IsZero() && jetzt.After(bis):
				return Ende{GrundAbgelehnt, s.f.nein}
			}
		}
		if s.f.nein != nil && bis.IsZero() {
			bis = jetzt.Add(700 * time.Millisecond)
		}
		if s.server.zu {
			if s.f.nein != nil {
				return Ende{GrundAbgelehnt, s.f.nein}
			}
			return Ende{Grund: GrundAusfall}
		}
		if s.browser.zu {
			return Ende{Grund: GrundGegangen}
		}
		if s.browser.unsinn > 1000 || s.server.unsinn > 10000 {
			return Ende{Grund: GrundGetrennt}
		}
		if len(s.stapel) > 0 && !gestellt {
			gestellt = true
			schub.Reset(8 * time.Millisecond)
		}
	}
}
