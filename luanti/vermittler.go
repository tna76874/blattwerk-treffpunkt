// Package luanti leitet Browser einer Gruppe auf einen gewöhnlichen Luanti-Server weiter. Der Browser kann kein UDP, deshalb
// schickt er seine Spielpakete an den Treffpunkt. Der nimmt sie auseinander, prüft jede Nachricht gegen eine Erlaubnisliste (regel.go)
// und schickt sie neu verpackt weiter (strang.go). Es gibt nur Ziele, die der Betreiber freigegeben hat. Kein Browser nennt je eine Adresse.
package luanti

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Ziel ist ein freigegebener Luanti-Server.
type Ziel struct {
	Id      string `json:"id"`
	Name    string `json:"name"`
	Adresse string `json:"adresse"` // Rechner:Port
	Intern  bool   `json:"intern"`  // darf im eigenen Netz oder auf diesem Rechner liegen
	Regel   Regel  `json:"-"`
}

const (
	MaxZiele        = 50
	maxSitzungen    = 600
	hoechstdauer    = 6 * time.Hour
	frische         = 20 * time.Second // so lange gilt eine Antwort auf „Bist du da?“
	probezeit       = 3 * time.Second
	maxGleichzeitig = 8
)

var (
	ErrUnbekannt = errors.New("Dieser Luanti-Server ist hier nicht freigegeben")
	ErrVoll      = errors.New("Gerade spielen zu viele. Versuch es später noch einmal")
	ErrAdresse   = errors.New("Der Luanti-Server ist gerade nicht erreichbar")
	ErrStumm     = errors.New("Der Luanti-Server antwortet gerade nicht")
)

// Vermittler kennt die freigegebenen Server und alle Sitzungen.
type Vermittler struct {
	mu     sync.Mutex
	ziele  []Ziel
	anzahl int
	probe  map[string]*probe
	platz  chan struct{}
	loese  func(ctx context.Context, name string) ([]netip.Addr, error)
}

func Neu(z []Ziel) *Vermittler {
	return &Vermittler{ziele: z, probe: map[string]*probe{}, platz: make(chan struct{}, maxGleichzeitig), loese: func(ctx context.Context, n string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", n)
	}}
}

// Setze tauscht die Freigaben aus. Laufende Sitzungen zu einem gestrichenen Server beendet der Aufrufer.
func (v *Vermittler) Setze(z []Ziel) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ziele, v.probe = z, map[string]*probe{}
}

func (v *Vermittler) Ziele() []Ziel {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.ziele)
}

func (v *Vermittler) ziel(id string) (Ziel, bool) {
	for _, z := range v.Ziele() {
		if z.Id == id {
			return z, true
		}
	}
	return Ziel{}, false
}

func (v *Vermittler) Kennt(id string) bool { _, da := v.ziel(id); return da }

// adresse löst den Namen auf und prüft, wohin er wirklich zeigt. Genau diese Adresse wird dann benutzt, ein zweites Nachsehen gibt es nicht.
func (v *Vermittler) adresse(ctx context.Context, z Ziel) (a net.UDPAddr, err error) {
	rechner, p, err := net.SplitHostPort(z.Adresse)
	if err != nil {
		return a, err
	}
	port, err := strconv.Atoi(p)
	if err != nil {
		return a, err
	}
	l := []netip.Addr{}
	if ip, e := netip.ParseAddr(rechner); e == nil {
		l = append(l, ip)
	} else if l, err = v.loese(ctx, rechner); err != nil {
		return a, err
	}
	slices.SortStableFunc(l, func(x, y netip.Addr) int { return x.Unmap().BitLen() - y.Unmap().BitLen() })
	for _, ip := range l {
		if ip = ip.Unmap(); erlaubt(ip, z.Intern) {
			return net.UDPAddr{IP: ip.AsSlice(), Port: port, Zone: ip.Zone()}, nil
		}
	}
	return a, ErrAdresse
}

var gesperrteNetze = func() (l []netip.Prefix) {
	for _, n := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16", "2001::/32", "2001:db8::/32"} {
		l = append(l, netip.MustParsePrefix(n))
	}
	return
}()

// erlaubt: Das eigene Netz geht nur, wenn es ausdrücklich dabeisteht. An viele zugleich geht nie etwas.
func erlaubt(ip netip.Addr, intern bool) bool {
	if !ip.IsValid() || ip.IsMulticast() || ip.IsUnspecified() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return false
	}
	if intern {
		return true
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	return !slices.ContainsFunc(gesperrteNetze, func(n netip.Prefix) bool { return n.Contains(ip) })
}

// Oeffne beginnt eine Sitzung. Kommt ein Fehler, wird a.Ende nicht gerufen.
func (v *Vermittler) Oeffne(ctx context.Context, id string, a Auftrag) (*Sitzung, error) {
	z, da := v.ziel(id)
	if !da {
		return nil, ErrUnbekannt
	}
	v.mu.Lock()
	if v.anzahl >= maxSitzungen {
		v.mu.Unlock()
		return nil, ErrVoll
	}
	v.anzahl++
	v.mu.Unlock()
	weg := func() { v.mu.Lock(); v.anzahl--; v.mu.Unlock() }
	ctx, halt := context.WithTimeout(ctx, 5*time.Second)
	defer halt()
	ziel, err := v.adresse(ctx, z)
	if err != nil {
		weg()
		return nil, ErrAdresse
	}
	ende := a.Ende
	a.Ende = func(e Ende) {
		weg()
		if e.Grund == GrundAusfall || e.Grund == GrundStumm || e.Nein != nil && (e.Nein.Code == 11 || e.Nein.Code == 12) { // Die Antwort von vorhin gilt nicht mehr
			v.mu.Lock()
			delete(v.probe, id)
			v.mu.Unlock()
		}
		ende(e)
	}
	s, err := neueSitzung(ziel, z.Regel, a)
	if err != nil {
		weg()
		return nil, ErrAdresse
	}
	go s.laufe(hoechstdauer)
	return s, nil
}

// ---- Wer ist gerade da?

// Lage ist, was die Leitung zur Auswahl sieht. Eine Adresse steht nicht dabei.
type Lage struct {
	Id    string `json:"id"`
	Name  string `json:"name"`
	Offen bool   `json:"offen"` // Neue dürfen sich selbst ein Konto anlegen
	Voll  bool   `json:"voll"`
}

type probe struct {
	fertig chan struct{}
	seit   time.Time
	da     bool
	lage   Lage
}

// Erreichbar fragt alle freigegebenen Server und nennt nur, wer wie ein Luanti-Server antwortet. Wer oft fragt, bekommt die letzte Antwort.
func (v *Vermittler) Erreichbar() []Lage {
	l := []Lage{}
	var alle []*probe
	for _, z := range v.Ziele() {
		alle = append(alle, v.probiere(z))
	}
	for _, p := range alle {
		<-p.fertig
		if p.da {
			l = append(l, p.lage)
		}
	}
	return l
}

// Antwortet sagt dasselbe für einen einzelnen Server.
func (v *Vermittler) Antwortet(id string) bool {
	z, da := v.ziel(id)
	if !da {
		return false
	}
	p := v.probiere(z)
	<-p.fertig
	return p.da
}

func (v *Vermittler) probiere(z Ziel) *probe {
	v.mu.Lock()
	defer v.mu.Unlock()
	if p := v.probe[z.Id]; p != nil {
		alter := time.Since(p.seit)
		select {
		case <-p.fertig:
			if alter < frische && (p.da || alter < probezeit+time.Second) { // Wer wiederkommt, soll nicht lange warten
				return p
			}
		default:
			return p
		}
	}
	p := &probe{fertig: make(chan struct{}), seit: time.Now(), lage: Lage{Id: z.Id, Name: z.Name}}
	v.probe[z.Id] = p
	go func() {
		defer close(p.fertig)
		v.platz <- struct{}{}
		defer func() { <-v.platz }()
		p.da, p.lage.Offen, p.lage.Voll = v.frage(z)
	}()
	return p
}

// frage führt das Gespräch so weit, bis der Server sagt, wie man sich anmeldet, und verabschiedet sich dann.
func (v *Vermittler) frage(z Ziel) (da, offen, voll bool) {
	ctx, halt := context.WithTimeout(context.Background(), probezeit)
	defer halt()
	a, err := v.adresse(ctx, z)
	if err != nil {
		return
	}
	c, err := net.DialUDP("udp", nil, &a)
	if err != nil {
		return
	}
	defer c.Close()
	name := []byte("gast-" + strings.ToLower(rand.Text()[:10]))
	f := neuerFilter(z.Regel, func(string) (bool, bool) { return true, true }, false)
	jetzt := time.Now()
	s := neuerStrang(false, 512, 16, 4096, jetzt, func(p []byte) { c.Write(p) })
	s.melde(jetzt)
	defer func() { s.ade(time.Now()) }()
	b, init := make([]byte, 2048), time.Time{}
	for ende := jetzt.Add(probezeit); jetzt.Before(ende); jetzt = time.Now() {
		if s.ich != 0 && jetzt.Sub(init) > 700*time.Millisecond {
			init = jetzt
			if n, ok := f.hinaus(nachricht{1, false, append([]byte{0, tsInit, 29, 0, 0, 0, 37, 0, 54, 0, byte(len(name))}, name...)}, jetzt); ok {
				s.sende(n, jetzt)
			}
		}
		c.SetReadDeadline(jetzt.Add(50 * time.Millisecond))
		n, err := c.Read(b)
		if err != nil {
			if e := net.Error(nil); !errors.As(err, &e) || !e.Timeout() {
				return
			}
			s.takt(time.Now())
			continue
		}
		for _, n := range s.nimm(b[:n], time.Now()) {
			f.herein(n, jetzt)
		}
		if f.hallo {
			return true, f.neu, false
		}
		if f.nein != nil {
			return true, false, f.nein.Code == 6
		}
		if s.zu {
			return
		}
	}
	return
}

// ---- Freigaben lesen

var kennungMuster = regexp.MustCompile(`^[a-z0-9-]{1,30}$`)

// LiesZiele versteht „kennung | Name | rechner:port | Zusätze“, mehrere durch Semikolon oder Zeilenumbruch getrennt.
// Zusätze: ohne-registrierung, intern, sperre-hinaus=0x3c+0x3b, sperre-herein=0x2c. Unbekanntes ist ein Fehler und wird nicht übergangen.
func LiesZiele(t string) (l []Ziel, err error) {
	for _, zeile := range strings.FieldsFunc(t, func(r rune) bool { return r == ';' || r == '\n' }) {
		if zeile = strings.TrimSpace(zeile); zeile == "" || strings.HasPrefix(zeile, "#") {
			continue
		}
		f := strings.Split(zeile, "|")
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if len(f) < 3 || len(f) > 4 {
			return nil, fmt.Errorf("%q: Erwartet wird: kennung | Name | rechner:port", zeile)
		}
		z := Ziel{Id: f[0], Name: f[1], Adresse: f[2]}
		if len(f) == 4 {
			for _, x := range strings.Split(f[3], ",") {
				k, w, _ := strings.Cut(strings.TrimSpace(x), "=")
				switch k {
				case "":
				case "intern":
					z.Intern = true
				case "ohne-registrierung":
					z.Regel.OhneRegistrierung = true
				case "sperre-hinaus", "sperre-herein":
					ab := k == "sperre-hinaus"
					m, err := typen(w, ab)
					if err != nil {
						return nil, fmt.Errorf("%s: %w", z.Id, err)
					}
					if ab {
						z.Regel.SperreHinaus = m
					} else {
						z.Regel.SperreHerein = m
					}
				default:
					return nil, fmt.Errorf("%s: %q kenne ich nicht", z.Id, k)
				}
			}
		}
		if z.Adresse, err = Adresse(z.Adresse); err != nil {
			return nil, fmt.Errorf("%s: %w", z.Id, err)
		}
		if !kennungMuster.MatchString(z.Id) || z.Name == "" || len([]rune(z.Name)) > 60 {
			return nil, fmt.Errorf("%q: Die Kennung besteht aus kleinen Buchstaben, Ziffern und Strichen, der Name aus höchstens 60 Zeichen", zeile)
		}
		if slices.ContainsFunc(l, func(y Ziel) bool { return y.Id == z.Id }) {
			return nil, fmt.Errorf("%s: Diese Kennung gibt es doppelt", z.Id)
		}
		if l = append(l, z); len(l) > MaxZiele {
			return nil, fmt.Errorf("mehr als %d Luanti-Server gehen nicht", MaxZiele)
		}
	}
	return l, nil
}

func typen(t string, ab bool) (map[uint16]bool, error) {
	m := map[uint16]bool{}
	for _, x := range strings.Split(t, "+") {
		n, err := strconv.ParseUint(strings.TrimSpace(x), 0, 16)
		da := herein[uint16(n)] != 0
		if ab {
			_, da = hinaus[uint16(n)]
		}
		if err != nil || !da {
			return nil, fmt.Errorf("%q ist keine Nachricht, die sonst durchginge", x)
		}
		if slices.Contains(noetig[ab], uint16(n)) {
			return nil, fmt.Errorf("ohne %q kann sich niemand anmelden", x)
		}
		m[uint16(n)] = true
	}
	return m, nil
}

var rechnerMuster = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// Adresse bringt „rechner“, „rechner:port“ oder „[ipv6]:port“ in eine Form. Ohne Port gilt der übliche von Luanti.
func Adresse(t string) (string, error) {
	t = strings.TrimSpace(t)
	r, p, err := net.SplitHostPort(t)
	if err != nil {
		r, p = strings.Trim(t, "[]"), "30000"
	}
	n, err := strconv.Atoi(p)
	ip, e := netip.ParseAddr(r)
	if err != nil || n < 1 || n > 65535 || e != nil && !rechnerMuster.MatchString(r) || e == nil && ip.Zone() != "" {
		return "", errors.New("Das ist keine Adresse. Richtig ist zum Beispiel luanti.example.org:30000")
	}
	return net.JoinHostPort(strings.ToLower(r), strconv.Itoa(n)), nil
}
