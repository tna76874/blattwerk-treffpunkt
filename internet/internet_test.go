package internet

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const refs = "/info/refs?service=git-upload-pack"

func frag(g *Wege, pfad string) (int, string) {
	p, q, _ := strings.Cut(pfad, "?")
	a, _, err := g.Weiter(context.Background(), "GET", p, q, strings.NewReader(""))
	if n, ist := err.(Nein); ist {
		return n.Code, n.Text
	} else if err != nil {
		return 502, err.Error()
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	return 200, string(b)
}

func antwort(code int, art, ort, t string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {art}, "Location": {ort}}, Body: io.NopCloser(strings.NewReader(t))}
}

func TestPruefe(t *testing.T) {
	for _, h := range []string{"github.com", "gitlab.com", "codeberg.org", "git.schule.example.de"} {
		if _, err := pruefe(dienste["git"], "GET", "https://"+h+"/a/b.git"+refs); err != nil {
			t.Error(h, err)
		}
	}
	for _, a := range []string{"https://127.0.0.1/a" + refs, "https://2130706433/a" + refs, "https://[::1]/a" + refs, "https://localhost/a" + refs, "https://nas.local/a" + refs, "http://github.com/a" + refs, "https://github.com:8443/a" + refs, "https://x:y@github.com/a" + refs, "https://github.com/a/info/refs?service=git-receive-pack", "https://github.com/a"} {
		if _, err := pruefe(dienste["git"], "GET", a); err == nil {
			t.Error("durchgelassen:", a)
		}
	}
	if _, err := pruefe(dienste["git"], "POST", "https://github.com/a/git-receive-pack"); err == nil {
		t.Error("push durchgelassen")
	}
}

func TestIntern(t *testing.T) {
	for a, soll := range map[string]bool{"10.1.2.3": true, "192.168.1.1": true, "169.254.169.254": true, "127.0.0.1": true, "::1": true, "fd00::1": true, "fe80::1": true, "::ffff:192.168.1.1": true, "140.82.121.3": false, "2606:50c0::1": false} {
		if istIntern(netip.MustParseAddr(a)) != soll {
			t.Error(a)
		}
	}
}

func TestDirektNieInsEigeneNetz(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("erreicht") }))
	defer s.Close()
	g := neu()
	g.waehle("direkt", "")
	q, _ := http.NewRequest("GET", s.URL, nil)
	if _, err := g.hole(q); err == nil {
		t.Error("eigenes Netz erreicht")
	}
}

func TestSystemangaben(t *testing.T) {
	kein := func(string) string { t.Error("Skript unnötig geholt"); return "" }
	name := func(u *url.URL) string {
		if u == nil {
			return ""
		}
		return u.String()
	}
	mac := "<dictionary> {\n  ExceptionsList : <array> {\n    0 : *.local\n    1 : schule.de\n  }\n  HTTPSEnable : 1\n  HTTPSPort : 3128\n  HTTPSProxy : proxy.schule.de\n}\n"
	if a := name(ausScutil(mac, "github.com", kein)); a != "http://proxy.schule.de:3128" {
		t.Error(a)
	}
	if a := name(ausScutil(mac, "git.schule.de", kein)); a != "" {
		t.Error(a)
	}
	pac := func(a string) string {
		if a != "http://wpad/p.pac" {
			t.Error(a)
		}
		return "function FindProxyForURL(u,h){\n// PROXY alt:1\nif(isPlainHostName(h)) return 'DIRECT'; return 'PROXY 10.0.0.1:8080; DIRECT'; }"
	}
	if a := name(ausScutil("  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : http://wpad/p.pac\n", "github.com", pac)); a != "http://10.0.0.1:8080" {
		t.Error(a)
	}
	gn := "org.gnome.system.proxy autoconfig-url 'http://wpad/p.pac'\norg.gnome.system.proxy ignore-hosts ['localhost', '*.schule.de']\norg.gnome.system.proxy mode 'MODUS'\norg.gnome.system.proxy.https host 'px'\norg.gnome.system.proxy.https port 3128\n"
	for modus, soll := range map[string]string{"none": "", "manual": "http://px:3128", "auto": "http://10.0.0.1:8080"} {
		if a := name(ausGnome(strings.Replace(gn, "MODUS", modus, 1), "github.com", pac)); a != soll {
			t.Error(modus, a)
		}
	}
	if a := name(ausGnome(strings.Replace(gn, "MODUS", "manual", 1), "git.schule.de", kein)); a != "" {
		t.Error(a)
	}
}

// Kein Proxy eingetragen, direkt gesperrt: Das Programm findet das Hilfsprogramm auf diesem Computer.
func TestSuche(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	adresse := func(f http.HandlerFunc) string {
		s := httptest.NewServer(f)
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	web := adresse(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) })
	px := adresse(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "CONNECT" {
			t.Error(q.Method)
		}
		w.Header().Set("Proxy-Authenticate", "Basic")
		w.WriteHeader(407)
	})
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	zu := l.Addr().String()
	l.Close()
	alt := []any{lokal, imNetz, proben, wpadURL}
	defer func() {
		lokal, imNetz, proben, wpadURL = alt[0].([]string), alt[1].([]string), alt[2].([]string), alt[3].(string)
	}()
	imNetz, proben, wpadURL = nil, []string{zu}, "http://"+zu+"/"
	frisch := func() *Wege {
		g := neu()
		g.system = func(*url.URL) (*url.URL, error) { return nil, nil }
		return g
	}
	lokal = []string{zu, web, px}
	if z := frisch().Zustand(); z.Proxy != px || !z.Gefunden || z.Gesperrt {
		t.Errorf("%+v", z)
	}
	lokal = []string{zu, web}
	if z := frisch().Zustand(); z.Proxy != "" || !z.Gesperrt {
		t.Errorf("%+v", z)
	}
	proben, lokal = []string{web}, []string{px}
	if z := frisch().Zustand(); z.Proxy != "" || z.Gesperrt {
		t.Errorf("direkt geht vor: %+v", z)
	}
	g := frisch()
	g.system = func(*url.URL) (*url.URL, error) { return proxyVon("schule", "3128"), nil }
	g.suche = func() fund { t.Error("Suche trotz Systemeinstellung"); return fund{} }
	if z := g.Zustand(); z.Proxy != "schule:3128" || z.Gefunden {
		t.Errorf("%+v", z)
	}
}

func TestWeiter(t *testing.T) {
	w, ziele := neu(), []string{}
	w.waehle("direkt", "")
	w.Hole = func(q *http.Request) (*http.Response, error) {
		ziele = append(ziele, q.URL.String())
		switch q.URL.Path {
		case "/alt/info/refs":
			return antwort(301, "", "https://codeberg.org/neu"+refs, ""), nil
		case "/fies/info/refs":
			return antwort(301, "", "https://169.254.169.254/neu"+refs, ""), nil
		case "/html/info/refs":
			return antwort(200, "text/html", "", "<html>"), nil
		}
		return antwort(200, "application/x-git-upload-pack-advertisement", "", "ok"), nil
	}
	for pfad, code := range map[string]int{"/web/github.com/a": 404, "/git/github.com/a": 200, "/git/github.com/alt": 200, "/git/github.com/fies": 403, "/git/github.com/html": 502, "/git/192.168.1.1/a": 403} {
		if c, m := frag(w, pfad+refs); c != code {
			t.Error(pfad, c, m)
		}
	}
	for _, z := range ziele {
		if strings.Contains(z, "169.254") {
			t.Error("interne Umleitung verfolgt")
		}
	}
}

// Ein Schul-Proxy mit Anmeldung: erst abgelehnt, nach Eingabe im Fenster zugelassen.
func TestProxyMitAnmeldung(t *testing.T) {
	git := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
		io.WriteString(w, "durch den Proxy")
	}))
	defer git.Close()
	n, versuche := 0, 0
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "CONNECT" || q.Host != "git.gibtsnicht.example:443" {
			t.Error("unerwartet:", q.Method, q.Host)
		}
		if q.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("mia:geh:eim")) {
			if q.Header.Get("Proxy-Authorization") != "" {
				versuche++
			}
			w.Header().Set("Proxy-Authenticate", "Basic")
			w.WriteHeader(407)
			return
		}
		n++
		z, err := net.Dial("tcp", git.Listener.Addr().String())
		if err != nil {
			t.Error(err)
			return
		}
		c, _, _ := w.(http.Hijacker).Hijack()
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		go func() { io.Copy(z, c); z.Close() }()
		io.Copy(c, z)
		c.Close()
	}))
	defer proxy.Close()
	w := neu()
	w.ueberProxy.TLSClientConfig = git.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	w.ueberProxy.TLSClientConfig.ServerName = "example.com"
	p, _ := url.Parse(proxy.URL)
	w.system = func(*url.URL) (*url.URL, error) { return p, nil }
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("https_proxy", "")
	pfad := "/git/git.gibtsnicht.example/a" + refs
	if c, m := frag(w, pfad); c != 502 || !strings.Contains(m, "Anmeldung") {
		t.Fatal(c, m)
	}
	setz := func(j string) Zustand {
		q := httptest.NewRequest("POST", "/", strings.NewReader(j))
		q.Header.Set("Content-Type", "application/json")
		if err := w.Aendere(q); err != nil {
			t.Error(j, err)
		}
		return w.Zustand()
	}
	if z := w.Zustand(); z.Anmeldung != p.Host || z.Falsch || z.Proxy != p.Host {
		t.Errorf("%+v", z)
	}
	setz(`{"name":"mia","passwort":"falsch"}`)
	if frag(w, pfad); !w.Zustand().Falsch {
		t.Error("falsches Passwort nicht gemeldet")
	}
	falsche := versuche
	if frag(w, pfad); versuche != falsche || !w.Zustand().Falsch {
		t.Error("falsches Passwort noch einmal gesendet")
	}
	if z := setz(`{"name":"mia","passwort":"geh:eim"}`); z.Anmeldung != "" || !z.Angemeldet {
		t.Errorf("%+v", z)
	}
	if c, m := frag(w, pfad); c != 200 || m != "durch den Proxy" || n != 1 {
		t.Fatal(c, m, n)
	}
	// Einstellungen überleben einen Neustart, das Passwort nicht.
	w.datei = filepath.Join(t.TempDir(), "x", "e.json")
	if z := setz(`{"art":"hand","adresse":"mia:geheim@10.1.1.1:8080"}`); z.Adresse != "10.1.1.1:8080" || z.Proxy != "10.1.1.1:8080" || !z.Angemeldet {
		t.Errorf("%+v", z)
	}
	if b, _ := os.ReadFile(w.datei); strings.Contains(string(b), "geheim") || !strings.Contains(string(b), "10.1.1.1:8080") {
		t.Error("gespeichert:", string(b))
	}
	neu := Neu(w.datei)
	if z := neu.Zustand(); z.Art != "hand" || z.Adresse != "10.1.1.1:8080" || z.Angemeldet {
		t.Errorf("%+v", z)
	}
	if z := setz(`{"art":"direkt"}`); z.Proxy != "" {
		t.Errorf("%+v", z)
	}
}
