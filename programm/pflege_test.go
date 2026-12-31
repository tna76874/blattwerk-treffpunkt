package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	kleiner "github.com/tna76874/blattwerk-treffpunkt/pflege"
)

// puffer ist das Protokoll des Servers, wie es jemand auf dem Server liest.
type puffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (p *puffer) Write(b []byte) (int, error) { p.mu.Lock(); defer p.mu.Unlock(); return p.b.Write(b) }
func (p *puffer) String() string              { p.mu.Lock(); defer p.mu.Unlock(); return p.b.String() }

var einmal = regexp.MustCompile(`Einmalschlüssel (\S+)`)

func (p *puffer) schluessel(t *testing.T) string {
	l := einmal.FindAllStringSubmatch(p.String(), -1)
	if len(l) == 0 {
		t.Fatal("kein Schlüssel im Protokoll: ", p.String())
	}
	return l[len(l)-1][1]
}

func pflegeAufbau(t *testing.T) (*oeffentlich, *httptest.Server, *anmeldedienst, *puffer) {
	s, h, d := aufbau(t)
	log := &puffer{}
	s.leser = []string{"lehrkraft@schule.example"}
	s.pflege = neuePflege(t.TempDir(), []string{"chefin@schule.example"})
	s.pflege.log, s.pflege.takt, s.pflege.nachlauf = log, 5*time.Millisecond, 50*time.Millisecond
	d.mail = "chefin@schule.example"
	return s, h, d, log
}

func post(t *testing.T, h *httptest.Server, weg, token, art, rumpf string, kopf ...string) (int, string) {
	q, _ := http.NewRequest("POST", h.URL+weg, strings.NewReader(rumpf))
	q.Header.Set("Content-Type", art)
	q.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(kopf); i += 2 {
		q.Header.Set(kopf[i], kopf[i+1])
	}
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	return a.StatusCode, string(b)
}

const js = "application/json"

var feld = regexp.MustCompile(`"token":"([^"]+)"`)

// pflegeToken meldet an wie ein Browser und liefert das Token oder die Absage.
func pflegeToken(t *testing.T, h *httptest.Server) (token, nein string) {
	j, _ := cookiejar.New(nil)
	var ziel *url.URL
	c := http.Client{Jar: j, CheckRedirect: func(q *http.Request, _ []*http.Request) error {
		if q.URL.Port() == "4711" {
			ziel = q.URL
			return http.ErrUseLastResponse
		}
		return nil
	}}
	a, err := c.Get(h.URL + "/pflege/anmelden?anschluss=4711&pruef=" + hash("g"))
	if err != nil || ziel == nil {
		t.Fatal(err, ziel)
	}
	a.Body.Close()
	if ziel.Hostname() != "127.0.0.1" {
		t.Fatal("Rückkehr zu einem fremden Rechner: ", ziel)
	}
	if f := ziel.Query().Get("fehler"); f != "" {
		return "", f
	}
	schein := `{"schein":"` + ziel.Query().Get("schein") + `","geheim":"g"}`
	if c, _ := hol(t, h, "/schein", "", map[string]string{"schein": ziel.Query().Get("schein"), "geheim": "x"}); c != 400 {
		t.Error("Schein der Pflege gilt auf der Website")
	}
	if c, _ := post(t, h, "/pflege/schein", "", js, schein); c != 400 {
		t.Error("ein verbrauchter Schein gilt noch")
	}
	a, _ = c.Get(h.URL + "/pflege/anmelden?anschluss=4711&pruef=" + hash("g"))
	a.Body.Close()
	_, b := post(t, h, "/pflege/schein", "", js, `{"schein":"`+ziel.Query().Get("schein")+`","geheim":"g"}`)
	m := feld.FindStringSubmatch(b)
	if m == nil {
		t.Fatal(b)
	}
	return m[1], ""
}

func quizJSON(id, paket string) string {
	return `{"id":"` + id + `","runde":"einstieg","paket":"` + paket + `"}`
}

func summe(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestPflegeZugang(t *testing.T) {
	s, h, d, log := pflegeAufbau(t)
	d.mail = "lehrkraft@schule.example" // darf leiten und lesen, aber nicht pflegen
	if _, nein := pflegeToken(t, h); nein == "" {
		t.Fatal("falsches Konto kommt hinein")
	}
	website := holeToken(t, h)
	for _, w := range []string{"beginn", "schluessel", "plan", "datei?summe=" + summe("x"), "fertig"} {
		for _, k := range []string{"", website} {
			if c, _ := post(t, h, "/pflege/"+w, k, js, `{}`); c != 401 {
				t.Error(w, c)
			}
		}
	}
	d.mail = "chefin@schule.example"
	token, _ := pflegeToken(t, h)
	if c, _ := hol(t, h, "/material", token, nil); c != 401 {
		t.Error("das Token der Pflege gilt auf der Website", c)
	}
	if c, _ := post(t, h, "/pflege/beginn", token, js, `{}`, "Origin", seite); c != 403 {
		t.Error("eine Webseite darf pflegen", c)
	}
	if c, _ := post(t, h, "/pflege/plan", token, js, `{}`); c != 401 {
		t.Error("ohne Schlüssel", c)
	}
	oeffne := func(k string) (int, string) {
		return post(t, h, "/pflege/schluessel", token, js, `{"schluessel":"`+k+`"}`)
	}
	if c, _ := oeffne(""); c != 410 {
		t.Error("ohne Anfrage", c)
	}
	beginn := func() string {
		if c, b := post(t, h, "/pflege/beginn", token, js, `{}`); c != 200 || strings.Contains(b, log.schluessel(t)) {
			t.Fatal("Der Schlüssel darf nur im Protokoll stehen: ", c, b)
		}
		return log.schluessel(t)
	}
	alt := beginn()
	neu := beginn()
	if c, _ := oeffne(alt); c != 403 {
		t.Error("ein ersetzter Schlüssel gilt", c)
	}
	for i := 2; i <= pflegeVersuche; i++ {
		if c, _ := oeffne("AAAA"); c != 403 && i < pflegeVersuche || i == pflegeVersuche && c != 410 {
			t.Error(i, c)
		}
	}
	if c, _ := oeffne(neu); c != 410 {
		t.Error("nach fünf Fehlern gilt er noch", c)
	}
	k := beginn()
	s.pflege.jetzt = func() time.Time { return time.Now().Add(pflegeSchluessel + time.Second) }
	if c, _ := oeffne(k); c != 410 {
		t.Error("abgelaufen", c)
	}
	s.pflege.jetzt = time.Now
	k = beginn()
	c, b := oeffne(strings.ToLower(strings.ReplaceAll(k, "-", " ")))
	if c != 200 {
		t.Fatal(c, b)
	}
	lauf := feld.FindStringSubmatch(b)[1]
	if c, _ := oeffne(k); c != 401 {
		t.Error("der Schlüssel gilt zweimal", c)
	}
	if c, _ := post(t, h, "/pflege/beginn", token, js, `{}`); c != 401 {
		t.Error("die Anmeldung gilt nach dem Schlüssel noch", c)
	}

	// Durchlauf: nur Angekündigtes, nur Richtiges
	pdf := "%PDF-A"
	angabe := `{"format":1,"dateien":[{"pfad":"a.pdf","groesse":6,"summe":"` + summe(pdf) + `"}]}`
	datei := func(s, inhalt string) int {
		c, _ := post(t, h, "/pflege/datei?summe="+url.QueryEscape(s), lauf, "application/pdf", inhalt)
		return c
	}
	if c := datei(summe(pdf), pdf); c != 409 {
		t.Error("vor dem Plan", c)
	}
	if c, _ := post(t, h, "/pflege/plan", lauf, js, `{"format":1,"dateien":[]}`); c != 400 {
		t.Error("leere Sammlung", c)
	}
	if c, b := post(t, h, "/pflege/plan", lauf, js, angabe); c != 200 || !strings.Contains(b, summe(pdf)) {
		t.Fatal(c, b)
	}
	if c, _ := post(t, h, "/pflege/fertig", lauf, js, `{}`); c != 409 {
		t.Error("fertig, obwohl etwas fehlt", c)
	}
	for n, x := range map[string][2]string{"verändert": {summe(pdf), "%PDF-B"}, "zu lang": {summe(pdf), pdf + "x"}, "zu kurz": {summe(pdf), "%PDF-"}, "kein PDF": {summe(pdf), "<html>"}} {
		if c := datei(x[0], x[1]); c != 400 {
			t.Error(n, c)
		}
	}
	for _, x := range []string{summe("fremd"), "../../katalog", ""} {
		if c := datei(x, pdf); c != 409 {
			t.Error(x, c)
		}
	}
	if l, _ := os.ReadDir(ablageIn(s.pflege.ordner)); len(l) != 0 {
		t.Error("Reste in der Ablage", l)
	}
	s.pflege.jetzt = func() time.Time { return time.Now().Add(pflegeRuhe + time.Minute) }
	if c := datei(summe(pdf), pdf); c != 401 {
		t.Error("der Durchlauf läuft nicht ab", c)
	}
	s.pflege = nil
	if c, _ := post(t, h, "/pflege/beginn", token, js, `{}`); c != 404 {
		t.Error("ausgeschaltet", c)
	}
}

// Der echte kleine Client gegen den echten Server, mit nachgestelltem Anmeldedienst.
func TestPflegeGanz(t *testing.T) {
	s, _, d, log := pflegeAufbau(t)
	ordner := s.pflege.ordner
	basis := legeAn(t, `{"format":1,"stand":"alt","dateien":[`+blattJSON("a.pdf", "%PDF-A")+","+blattJSON("weg.pdf", "%PDF-WEG")+`]}`)
	m, err := oeffneMaterial(basis, ordner)
	if err != nil {
		t.Fatal(err)
	}
	defer m.datei.Close()
	s.material.Store(m)

	var mu sync.Mutex
	gesendet, stoere := 0, 0
	vorn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { // zählt und stört wie ein Reverse-Proxy
		if q.URL.Path == "/pflege/datei" {
			mu.Lock()
			gesendet++
			n := stoere
			stoere--
			mu.Unlock()
			if n > 0 {
				w.WriteHeader(429)
				return
			}
		}
		s.ServeHTTP(w, q)
	}))
	defer vorn.Close()
	s.oauth.RedirectURL = vorn.URL + "/rueckkehr"
	pflege1 := func(datei, antwort string) (string, error) {
		aus := &puffer{}
		ein, tippe := io.Pipe()
		go func() {
			for !strings.Contains(aus.String(), "Einmalschlüssel: ") {
				time.Sleep(5 * time.Millisecond)
			}
			io.WriteString(tippe, "falsch\n"+log.schluessel(t)+"\n"+antwort+"\n")
		}()
		a := kleiner.Auftrag{Server: vorn.URL, Datei: datei, Ein: ein, Aus: aus, Warte: time.Millisecond, Oeffne: func(z string) {
			go func() {
				j, _ := cookiejar.New(nil)
				if r, err := (&http.Client{Jar: j}).Get(z); err == nil {
					r.Body.Close()
				}
			}()
		}}
		ctx, halt := context.WithTimeout(context.Background(), 20*time.Second)
		defer halt()
		err := a.Los(ctx)
		return aus.String(), err
	}
	neu := legeAn(t, `{"format":1,"stand":"neu","dateien":[`+blattJSON("a.pdf", "%PDF-A")+","+blattJSON("b.pdf", "%PDF-B")+","+blattJSON("c.pdf", "%PDF-B")+`],"codes":{"M7-1.1a":{"alles":"X"}},"quizze":[`+quizJSON("q1", "Zw")+`]}`)

	if aus, err := pflege1(neu, "n"); err != nil || gesendet != 0 || s.material.Load() != m {
		t.Fatal("nein heißt nein: ", err, aus)
	}
	stoere = 2
	aus, err := pflege1(neu, "j")
	if err != nil {
		t.Fatal(err, aus, log.String())
	}
	if !strings.Contains(aus, "2 neu, 0 geändert, 1 fallen weg. Zu übertragen: 1 Dateien") || !strings.Contains(aus, "fällt weg: weg.pdf") || !strings.Contains(aus, "Der Schlüssel stimmt nicht") {
		t.Error(aus)
	}
	if gesendet != 3 { // zweimal gestört, einmal angekommen: a.pdf kam nie, b.pdf und c.pdf sind dasselbe
		t.Error("gesendet:", gesendet)
	}
	pruefe := func(m *material) {
		t.Helper()
		for p, soll := range map[string]string{"a.pdf": "%PDF-A", "b.pdf": "%PDF-B", "c.pdf": "%PDF-B"} {
			f, _, err := m.pdf(t.Context(), m.dateien[p])
			if err != nil {
				t.Fatal(p, err)
			}
			b, _ := io.ReadAll(f)
			f.Close()
			if string(b) != soll {
				t.Error(p, string(b))
			}
		}
		if len(m.dateien) != 3 || m.codes["M7-1.1a"] == nil || strings.Contains(string(m.katalog), "alles") || len(m.quizze) != 1 || m.quizze[0].Paket != "Zw" || strings.Contains(string(m.katalog), "Zw") {
			t.Error("Katalog", string(m.katalog))
		}
	}
	pruefe(s.material.Load())
	direkt, err := oeffneMaterial(neu, ordner)
	if err != nil || direkt.kennung != s.material.Load().kennung || !bytes.Equal(direkt.schluessel, m.schluessel) {
		t.Error("dieselbe Sammlung muss für Browser gleich aussehen, egal wie sie auf den Server kam", err)
	}
	direkt.datei.Close()

	gesendet = 0
	if aus, err := pflege1(neu, "j"); err != nil || gesendet != 0 || !strings.Contains(aus, "0 neu, 0 geändert, 0 fallen weg. Zu übertragen: 0 Dateien") {
		t.Error("noch einmal dasselbe überträgt nichts: ", gesendet, err, aus)
	}

	// Nur ein Quiz ist anders: Es kommt an, ohne dass ein PDF übertragen wird, und der Browser merkt es an der Kennung
	vorher := s.material.Load().kennung
	if aus, err := pflege1(legeAn(t, `{"format":1,"stand":"neu","dateien":[`+blattJSON("a.pdf", "%PDF-A")+`],"quizze":[`+quizJSON("q1", "ZwZw")+","+quizJSON("q2", "Zw")+`]}`), "j"); err != nil || gesendet != 0 {
		t.Error(gesendet, err, aus)
	}
	if m := s.material.Load(); m.kennung == vorher || len(m.quizze) != 2 || m.quizze[0].Paket != "ZwZw" {
		t.Error("Quiz nicht erneuert", m.quizze)
	}
	if aus, err := pflege1(neu, "j"); err != nil || s.material.Load().kennung != vorher || len(s.material.Load().quizze) != 1 {
		t.Error("zurück zum alten Stand", err, aus)
	}

	// Neustart: Die jüngere Sammlung gilt, ein Schaden fällt auf
	if m, err := waehleMaterial(basis, ordner); err != nil || m.datei != nil {
		t.Error("die gepflegte Sammlung überlebt den Neustart nicht", err)
	} else {
		pruefe(m)
	}
	z := time.Now().Add(time.Hour)
	os.Chtimes(basis, z, z)
	if m, err := waehleMaterial(basis, ordner); err != nil || m.datei == nil {
		t.Error("eine neuere Datei muss gelten", err)
	} else {
		m.datei.Close()
	}
	os.Remove(filepath.Join(ablageIn(ordner), summe("%PDF-B")+".pdf"))
	if m, err := waehleMaterial("", ordner); m != nil || err != nil {
		t.Error("unvollständig", m, err)
	}

	d.mail = "lehrkraft@schule.example"
	if _, err := pflege1(neu, "j"); err == nil || !strings.Contains(err.Error(), "Konto") {
		t.Error("falsches Konto", err)
	}
}

func TestPflegeAdresse(t *testing.T) {
	for _, x := range []string{"http://treff.example.org", "https://treff.example.org/weg", "https://a@treff.example.org", "", "ftp://x"} {
		a := kleiner.Auftrag{Server: x, Datei: "gibt es nicht", Ein: strings.NewReader(""), Aus: io.Discard}
		if err := a.Los(context.Background()); err == nil || os.IsNotExist(err) {
			t.Error(x, err)
		}
	}
	a := kleiner.Auftrag{Server: "treff.example.org", Datei: "gibt es nicht", Ein: strings.NewReader(""), Aus: io.Discard}
	if err := a.Los(context.Background()); !os.IsNotExist(err) {
		t.Error(err)
	}
}

// Mitten in der Übertragung bricht es ab: Angekommenes gilt schon, Fehlendes bleibt beim Alten, ein neuer Anlauf bringt den Rest.
func TestPflegeNachUndNach(t *testing.T) {
	s, h, _, log := pflegeAufbau(t)
	ordner := s.pflege.ordner
	m, err := oeffneMaterial(legeAn(t, `{"format":1,"stand":"alt","dateien":[`+blattJSON("a.pdf", "%PDF-A")+","+blattJSON("b.pdf", "%PDF-B")+","+blattJSON("weg.pdf", "%PDF-W")+`],"codes":{"alt":1}}`), ordner)
	if err != nil {
		t.Fatal(err)
	}
	defer m.datei.Close()
	s.material.Store(m)
	stand := func() string { // was gerade gilt, aus dem Betrieb und nach einem Neustart
		zeig := func(m *material, err error) string {
			if err != nil {
				return err.Error()
			}
			l := []string{}
			for _, p := range m.reihe() {
				f, _, err := m.pdf(t.Context(), m.dateien[p])
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(f)
				f.Close()
				l = append(l, p+"="+strings.TrimPrefix(string(b), "%PDF-"))
			}
			return strings.Join(l, " ")
		}
		a := zeig(s.material.Load(), nil)
		if s.material.Load().datei == nil {
			s.pflege.schreibt.Lock()
			b := zeig(oeffneAblage(ordner))
			s.pflege.schreibt.Unlock()
			if a = zeig(s.material.Load(), nil); a != b {
				t.Error("nach einem Neustart gälte etwas anderes: ", a, " / ", b)
			}
		}
		return a
	}
	warte := func(soll string) {
		t.Helper()
		for ende := time.Now().Add(5 * time.Second); stand() != soll; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(ende) {
				t.Fatal(stand(), " statt ", soll, log.String())
			}
		}
	}
	lauf := func() string {
		token, _ := pflegeToken(t, h)
		post(t, h, "/pflege/beginn", token, js, `{}`)
		_, b := post(t, h, "/pflege/schluessel", token, js, `{"schluessel":"`+log.schluessel(t)+`"}`)
		return feld.FindStringSubmatch(b)[1]
	}
	e := func(pfad, pdf string) string {
		return `{"pfad":"` + pfad + `","groesse":6,"summe":"` + summe(pdf) + `"}`
	}
	plan := `{"format":1,"stand":"neu","dateien":[` + e("neu.pdf", "%PDF-N") + "," + e("a.pdf", "%PDF-A") + "," + e("b.pdf", "%PDF-C") + `],"codes":{"neu":2}}`
	sende := func(k, pdf string) {
		if c, b := post(t, h, "/pflege/datei?summe="+summe(pdf), k, "application/pdf", pdf); c != 200 {
			t.Fatal(c, b)
		}
	}
	k := lauf()
	for range 2 { // zweimal dasselbe schadet nicht
		if c, b := post(t, h, "/pflege/plan", k, js, plan); c != 200 {
			t.Fatal(c, b)
		}
	}
	warte("a.pdf=A b.pdf=B weg.pdf=W")
	sende(k, "%PDF-N")
	warte("neu.pdf=N a.pdf=A b.pdf=B weg.pdf=W")
	if m := s.material.Load(); m.codes["alt"] == nil || m.codes["neu"] == nil {
		t.Error("Codes")
	}
	sende(k, "%PDF-N")

	k2 := lauf() // neuer Anlauf, der alte gilt nicht mehr
	if c, _ := post(t, h, "/pflege/datei?summe="+summe("%PDF-C"), k, "application/pdf", "%PDF-C"); c != 401 {
		t.Error("der abgelöste Durchlauf gilt noch", c)
	}
	_, b := post(t, h, "/pflege/plan", k2, js, plan)
	if strings.Contains(b, summe("%PDF-N")) || !strings.Contains(b, summe("%PDF-C")) {
		t.Error("nur das Fehlende: ", b)
	}
	sende(k2, "%PDF-C")
	warte("neu.pdf=N a.pdf=A b.pdf=C weg.pdf=W")
	for {
		c, b := post(t, h, "/pflege/fertig", k2, js, `{}`)
		if c != 200 {
			t.Fatal(c, b)
		}
		if strings.Contains(b, "fertig") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	warte("neu.pdf=N a.pdf=A b.pdf=C")
	if m := s.material.Load(); m.codes["alt"] != nil || m.codes["neu"] == nil {
		t.Error("Codes am Ende")
	}
	for ende := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) { // Ersetztes und Weggefallenes ist auch von der Platte weg
		l, _ := filepath.Glob(filepath.Join(ablageIn(ordner), "*.pdf"))
		if len(l) == 3 {
			break
		}
		if time.Now().After(ende) {
			t.Fatal("Reste: ", l)
		}
	}
	warte("neu.pdf=N a.pdf=A b.pdf=C")
	if c, _ := post(t, h, "/pflege/plan", k2, js, plan); c != 409 {
		t.Error("der Durchlauf gilt nach dem Ende noch", c)
	}
}

func TestPflegeFindet(t *testing.T) {
	o, _ := filepath.EvalSymlinks(t.TempDir())
	hier, soll := filepath.Join(o, "repos", "blattwerk", "docs"), filepath.Join(o, "repos", "blattwerk-inhalt", "material.json")
	os.MkdirAll(hier, 0o700)
	os.MkdirAll(filepath.Dir(soll), 0o700)
	os.WriteFile(soll, nil, 0o600)
	for _, ab := range []string{hier, o, filepath.Dir(soll)} {
		if p := kleiner.Finde(ab); p != soll {
			t.Error(ab, p)
		}
	}
}
