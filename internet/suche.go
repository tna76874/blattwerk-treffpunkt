package internet

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Ist im System kein Proxy eingetragen und kommt man auch nicht direkt hinaus, sucht das Programm selbst:
// zuerst auf diesem Computer (Hilfsprogramme wie Px oder Cntlm, in Schulnetzen üblich), dann unter gängigen Namen im Netz.
var (
	lokal   = []string{"127.0.0.1:3128", "127.0.0.1:8080", "127.0.0.1:3129", "127.0.0.1:8888"}
	imNetz  = []string{"proxy:3128", "proxy:8080", "firewall:3128", "firewall:8080"}
	proben  = []string{"github.com:443", "codeberg.org:443"}
	geduld  = 1500 * time.Millisecond
	wpadURL = "http://wpad/wpad.dat"
)

type fund struct {
	proxy *url.URL
	frei  bool // direkt oder über proxy geht es hinaus
	bis   time.Time
}

func suche() fund {
	if einer(proben, func(z string) bool {
		c, err := net.DialTimeout("tcp", z, geduld)
		if err == nil {
			c.Close()
		}
		return err == nil
	}) != "" {
		return fund{frei: true}
	}
	if a := einer(lokal, istProxy); a != "" {
		return fund{proxy: proxyVon(a, ""), frei: true}
	}
	if p := ausPac(holePac(wpadURL)); p != nil && istProxy(p.Host) {
		return fund{proxy: p, frei: true}
	}
	if a := einer(imNetz, istProxy); a != "" {
		return fund{proxy: proxyVon(a, ""), frei: true}
	}
	return fund{}
}

// einer probiert alle zugleich und nimmt den ersten der Liste, der passt.
func einer(l []string, passt func(string) bool) string {
	ja, w := make([]bool, len(l)), sync.WaitGroup{}
	for i, a := range l {
		w.Go(func() { ja[i] = passt(a) })
	}
	w.Wait()
	for i, a := range l {
		if ja[i] {
			return a
		}
	}
	return ""
}

// istProxy fragt nach einem Tunnel. Ein Proxy sagt 200 oder verlangt eine Anmeldung (407), andere Programme auf dem Port nicht.
func istProxy(adresse string) bool {
	ctx, halt := context.WithTimeout(context.Background(), 2*geduld)
	defer halt()
	c, err := (&net.Dialer{Timeout: geduld}).DialContext(ctx, "tcp", adresse)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * geduld))
	io.WriteString(c, "CONNECT "+proben[0]+" HTTP/1.1\r\nHost: "+proben[0]+"\r\n\r\n")
	a, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
	return err == nil && (a.StatusCode == 200 || a.StatusCode == http.StatusProxyAuthRequired && a.Header.Get("Proxy-Authenticate") != "")
}

func (g *Wege) gesucht() fund {
	g.suchMu.Lock() // nur eine Suche zur selben Zeit
	defer g.suchMu.Unlock()
	if time.Now().After(g.fund.bis) {
		g.fund = g.suche()
		g.fund.bis = time.Now().Add(20 * time.Second)
		if g.fund.frei {
			g.fund.bis = time.Now().Add(5 * time.Minute)
		}
	}
	return g.fund
}
