package internet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// wege findet den Weg ins Internet: direkt oder über den Proxy, der im System, in der Umgebung oder von Hand gesetzt ist.
type Wege struct {
	Hole       func(*http.Request) (*http.Response, error) // für Tests austauschbar
	suche      func() fund
	suchMu     sync.Mutex
	fund       fund
	mu         sync.Mutex
	art        string   // auto, direkt oder hand
	hand       *url.URL // von Hand gesetzt
	merker     map[string]gemerkt
	datei      string // hier wird die Wahl gemerkt
	anmeldung  map[string]*url.Userinfo
	wartet     string // dieser Proxy verlangt eine Anmeldung
	falsch     bool
	system     func(*url.URL) (*url.URL, error)
	direkt     *http.Transport
	ueberProxy *http.Transport
}

type zielKey struct{}

var errAnmeldung = errors.New("Proxy verlangt Anmeldung")

// Neu merkt sich die Wahl in datei (leer: gar nicht).
func Neu(datei string) *Wege {
	g := neu()
	if g.datei = datei; datei != "" {
		g.lade()
	}
	return g
}

func neu() *Wege {
	g := &Wege{art: "auto", anmeldung: map[string]*url.Userinfo{}, merker: map[string]gemerkt{}, system: systemProxy, suche: suche}
	basis := func() *http.Transport {
		return &http.Transport{ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 60 * time.Second, IdleConnTimeout: 30 * time.Second}
	}
	g.direkt = basis()
	// Die Prüfung sitzt direkt am Verbindungsaufbau: So hilft es nicht, einen Namen auf eine interne Adresse zeigen zu lassen.
	g.direkt.DialContext = (&net.Dialer{Timeout: 15 * time.Second, Control: func(_, a string, _ syscall.RawConn) error {
		p, err := netip.ParseAddrPort(a)
		if err != nil || istIntern(p.Addr()) {
			return Nein{403, "Adressen im eigenen Netz sind nicht erlaubt"}
		}
		return nil
	}}).DialContext
	g.ueberProxy = basis()
	g.ueberProxy.DialContext = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	g.ueberProxy.Proxy = func(q *http.Request) (*url.URL, error) {
		p, _ := q.Context().Value(zielKey{}).(*url.URL)
		return p, nil
	}
	g.ueberProxy.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, a *http.Response) error {
		if a.StatusCode == http.StatusProxyAuthRequired {
			return errAnmeldung
		}
		if a.StatusCode != 200 {
			return Nein{502, fmt.Sprintf("Der Proxy lässt diesen Server nicht zu (Antwort %d)", a.StatusCode)}
		}
		return nil
	}
	g.Hole = g.hole
	return g
}

var netze = func() (l []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "::/96"} {
		l = append(l, netip.MustParsePrefix(s))
	}
	return
}()

func istIntern(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, n := range netze {
		if n.Contains(a) {
			return true
		}
	}
	return false
}

// leseProxy versteht „host:port“, „http://host:port“ und „socks5://host:port“, auch mit name:passwort@.
func leseProxy(t string) (*url.URL, error) {
	if !strings.Contains(t, "://") {
		t = "http://" + t
	}
	u, err := url.Parse(t)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5") {
		return nil, errors.New("Diese Proxy-Adresse verstehe ich nicht. Beispiel: 10.1.1.1:8080")
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host, User: u.User}, nil
}

// fuer nennt den Proxy für eine Adresse, nil heißt direkt. „auto“: Umgebung (HTTPS_PROXY), System, sonst selbst suchen (suche.go).
func (g *Wege) fuer(u *url.URL) *url.URL {
	g.mu.Lock()
	art, p := g.art, g.hand
	m, frisch := g.merker[u.Host]
	g.mu.Unlock()
	if art == "auto" {
		if p, _ = http.ProxyFromEnvironment(&http.Request{URL: u}); p == nil && !umgebungGesetzt() {
			if !frisch || time.Since(m.wann) > time.Minute { // die Suche nach einem Proxy-Skript kann dauern
				m = gemerkt{wann: time.Now()}
				m.proxy, _ = g.system(u)
				g.mu.Lock()
				g.merker[u.Host] = m
				g.mu.Unlock()
			}
			if p = m.proxy; p == nil {
				p = g.gesucht().proxy
			}
		}
	}
	if p == nil {
		return nil
	}
	k := *p
	g.mu.Lock()
	if a := g.anmeldung[k.Host]; a != nil {
		k.User = a
	}
	g.mu.Unlock()
	return &k
}

type gemerkt struct {
	proxy *url.URL
	wann  time.Time
}

func umgebungGesetzt() bool { return os.Getenv("HTTPS_PROXY")+os.Getenv("https_proxy") != "" }

func (g *Wege) anmelden(host, name, pass string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.anmeldung[host], g.wartet, g.falsch = url.UserPassword(name, pass), "", false
	g.ueberProxy.CloseIdleConnections()
}

func (g *Wege) hole(q *http.Request) (*http.Response, error) {
	p := g.fuer(q.URL)
	if p == nil {
		return g.direkt.RoundTrip(q)
	}
	// Hinter einem Proxy löst oft nur er selbst Namen auf. Kennt dieser Rechner den Namen doch, darf er nicht ins eigene Netz zeigen.
	ctx, halt := context.WithTimeout(q.Context(), 2*time.Second)
	l, _ := net.DefaultResolver.LookupNetIP(ctx, "ip", q.URL.Hostname())
	halt()
	for _, a := range l {
		if istIntern(a) {
			return nil, Nein{403, "Adressen im eigenen Netz sind nicht erlaubt"}
		}
	}
	a, err := g.ueberProxy.RoundTrip(q.WithContext(context.WithValue(q.Context(), zielKey{}, p)))
	if errors.Is(err, errAnmeldung) {
		g.mu.Lock()
		g.wartet = p.Host
		if p.User != nil { // nicht noch einmal senden: Zu viele Fehlversuche sperren oft das Konto
			g.falsch = true
			delete(g.anmeldung, p.Host)
		}
		g.mu.Unlock()
		return nil, Nein{502, "Der Schul-Proxy verlangt eine Anmeldung"}
	}
	return a, err
}
