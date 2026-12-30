package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"

	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
)

// anmeldedienst ist ein nachgestellter OIDC-Anbieter: Er meldet sofort die eingestellte Person an.
type anmeldedienst struct {
	*httptest.Server
	mail, nonce, pruef string
	falscheNonce       bool
}

func neuerDienst(t *testing.T) *anmeldedienst {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	a := &anmeldedienst{mail: "Lehrkraft@Schule.example"}
	m := http.NewServeMux()
	m.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		gib(w, map[string]any{"issuer": a.URL, "authorization_endpoint": a.URL + "/a", "token_endpoint": a.URL + "/t", "jwks_uri": a.URL + "/k", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	m.HandleFunc("/k", func(w http.ResponseWriter, _ *http.Request) {
		gib(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
	})
	m.HandleFunc("/a", func(w http.ResponseWriter, q *http.Request) {
		f := q.URL.Query()
		a.nonce, a.pruef = f.Get("nonce"), f.Get("code_challenge")
		http.Redirect(w, q, f.Get("redirect_uri")+"?code=c&state="+url.QueryEscape(f.Get("state")), 302)
	})
	m.HandleFunc("/t", func(w http.ResponseWriter, q *http.Request) {
		if q.FormValue("code") != "c" || oauth2.S256ChallengeFromVerifier(q.FormValue("code_verifier")) != a.pruef {
			w.WriteHeader(400)
			return
		}
		n := a.nonce
		if a.falscheNonce {
			n = "x"
		}
		s, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: k, KeyID: "1"}}, nil)
		b, _ := json.Marshal(map[string]any{"iss": a.URL, "aud": "bw", "sub": "u-" + a.mail, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": n, "email": a.mail, "name": "Lehrkraft"})
		if strings.HasPrefix(a.mail, "chefin") {
			b, _ = json.Marshal(map[string]any{"iss": a.URL, "aud": "bw", "sub": "u-" + a.mail, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "nonce": n, "email": a.mail, "email_verified": true, "name": "Aufsicht"})
		}
		j, _ := s.Sign(b)
		c, _ := j.CompactSerialize()
		gib(w, map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": c})
	})
	a.Server = httptest.NewServer(m)
	t.Cleanup(a.Close)
	return a
}

func aufbau(t *testing.T) (*oeffentlich, *httptest.Server, *anmeldedienst) {
	g, err := gruppen.Oeffne(filepath.Join(t.TempDir(), "gruppen.json"), "server.example")
	if err != nil {
		t.Fatal(err)
	}
	d := neuerDienst(t)
	p, err := oidc.NewProvider(context.Background(), d.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := neuOeffentlich(g, []string{seite}, []string{"@schule.example"})
	s.sicher = false
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.oauth = oauth2.Config{ClientID: "bw", Endpoint: p.Endpoint(), RedirectURL: h.URL + "/rueckkehr", Scopes: []string{"openid"}}
	s.pruefer = p.Verifier(&oidc.Config{ClientID: "bw"})
	return s, h, d
}

// anmeldung geht wie ein Browser alle Umleitungen mit und liefert die Adresse, bei der Blattwerk wieder ankommt.
func meldeAn(t *testing.T, h *httptest.Server, zurueck, pruef string) (int, string) {
	j, _ := cookiejar.New(nil)
	ziel := ""
	c := http.Client{Jar: j, CheckRedirect: func(q *http.Request, _ []*http.Request) error {
		if q.URL.Host == "blattwerk.example" {
			ziel = q.URL.String()
			return http.ErrUseLastResponse
		}
		return nil
	}}
	a, err := c.Get(h.URL + "/anmelden?zurueck=" + url.QueryEscape(zurueck) + "&pruef=" + pruef)
	if err != nil {
		t.Fatal(err)
	}
	a.Body.Close()
	return a.StatusCode, ziel
}

func hol(t *testing.T, h *httptest.Server, pfad, token string, d any) (int, string) {
	b, _ := json.Marshal(d)
	q, _ := http.NewRequest("POST", h.URL+pfad, strings.NewReader(string(b)))
	q.Header.Set("Origin", seite)
	q.Header.Set("Content-Type", "application/json")
	if token != "" {
		q.Header.Set("Authorization", "Bearer "+token)
	}
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	x, _ := io.ReadAll(a.Body)
	return a.StatusCode, string(x)
}

func holeToken(t *testing.T, h *httptest.Server) string {
	_, ziel := meldeAn(t, h, seite+"/", hash("g"))
	_, k, ok := strings.Cut(ziel, "#/treffpunkt?schein=")
	if !ok {
		t.Fatal(ziel)
	}
	c, b := hol(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "g"})
	var x struct{ Token string }
	if json.Unmarshal([]byte(b), &x); c != 200 || x.Token == "" {
		t.Fatal(c, b)
	}
	if c, _ := hol(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "g"}); c != 400 {
		t.Error("Schein gilt zweimal")
	}
	return x.Token
}

func TestAnmeldung(t *testing.T) {
	s, h, d := aufbau(t)
	if c, _ := hol(t, h, "/gruppen/liste", "", nil); c != 401 {
		t.Error("ohne Anmeldung", c)
	}
	if c, _ := hol(t, h, "/gruppen/liste", "erfunden", nil); c != 401 {
		t.Error("erfundenes Token", c)
	}
	if c, z := meldeAn(t, h, "https://boese.example/", hash("g")); c != 400 || z != "" {
		t.Error("fremde Rückkehradresse", c, z)
	}
	token := holeToken(t, h)
	_, ziel := meldeAn(t, h, seite+"/", hash("g"))
	_, k, _ := strings.Cut(ziel, "schein=")
	if c, _ := hol(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "geraten"}); c != 400 {
		t.Error("Schein ohne Geheimnis eingelöst")
	}
	d.mail = "kind@anderswo.example"
	if _, z := meldeAn(t, h, seite+"/", hash("g")); !strings.Contains(z, "fehler=") {
		t.Error("fremde Adresse darf leiten", z)
	}
	d.mail, d.falscheNonce = "zwei@schule.example", true
	if _, z := meldeAn(t, h, seite+"/", hash("g")); !strings.Contains(z, "fehler=") {
		t.Error("falsche Nonce", z)
	}
	a, _ := http.Get(h.URL + "/rueckkehr?code=c&state=erfunden")
	if a.StatusCode != 400 {
		t.Error("erfundener state", a.StatusCode)
	}
	s.jetzt = func() time.Time { return time.Now().Add(13 * time.Hour) }
	if c, _ := hol(t, h, "/gruppen/liste", token, map[string]any{}); c != 401 {
		t.Error("Token läuft nicht ab", c)
	}
}

func TestDarfLeiten(t *testing.T) {
	s := &oeffentlich{leitung: []string{"@schule.de", "a@b.de"}}
	for m, soll := range map[string]bool{"x@schule.de": true, "A@B.de": true, "x@boeseschule.de": false, "x@schule.de.boese.de": false, "": false} {
		if s.darfLeiten(m, true) != soll {
			t.Error(m)
		}
	}
	if s.darfLeiten("x@schule.de", false) {
		t.Error("ungeprüfte Adresse")
	}
}

func TestGruppen(t *testing.T) {
	s, h, d := aufbau(t)
	s.aufsicht = []string{"chefin@schule.example"}
	pub, k, _ := ed25519.GenerateKey(rand.Reader)
	auf := map[string]any{"pub": []byte(pub), "zeichen": ed25519.Sign(k, gruppen.Satz([]byte("blattwerk server v1 auf"), []byte("server.example")))}
	if c, _ := hol(t, h, "/gruppen/auf", "", auf); c != 401 {
		t.Fatal("ohne Anmeldung geöffnet", c)
	}
	tok, id := holeToken(t, h), gruppen.Kennung(pub)
	if c, b := hol(t, h, "/gruppen/auf", tok, auf); c != 200 || !strings.Contains(b, id) {
		t.Fatal(c, b)
	}
	ws := "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"
	if _, a, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://boese.example"}}}); err == nil || a.StatusCode != 403 {
		t.Error("fremde Webseite kommt herein")
	}
	v, _, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {seite}}})
	if err != nil {
		t.Fatal(err)
	}
	defer v.CloseNow()
	if _, b, err := v.Read(t.Context()); err != nil || !strings.Contains(string(b), `"frage"`) {
		t.Error(string(b), err)
	}
	v.Write(t.Context(), websocket.MessageText, []byte(`{"t":"klopf","id":"99","d":"x"}`))
	if _, b, err := v.Read(t.Context()); err != nil || !strings.Contains(string(b), "Diese PIN gilt hier nicht") {
		t.Error("Die letzte Meldung kommt nicht an", string(b), err)
	}
	d.mail = "andere@schule.example"
	andere := holeToken(t, h)
	if _, b := hol(t, h, "/gruppen/liste", andere, map[string]any{}); strings.Contains(b, id) {
		t.Error("fremde Gruppen sichtbar", b)
	}
	if c, _ := hol(t, h, "/gruppen/weg", andere, map[string]string{"gruppe": id}); c == 200 || s.gruppen.Stand(id) != "da" {
		t.Error("Andere Lehrkräfte dürfen nicht löschen")
	}
	d.mail = "chefin@schule.example"
	if c, b := hol(t, h, "/gruppen/weg", holeToken(t, h), map[string]string{"gruppe": id}); c != 200 || s.gruppen.Stand(id) != "weg" {
		t.Error("Die Aufsicht darf im Notfall löschen", c, b)
	}
}

// Angefangene Anmeldungen kosten den Server keinen Platz, und der Browser kann nichts daran ändern.
func TestAnmeldungImCookie(t *testing.T) {
	s, h, _ := aufbau(t)
	c := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var keks *http.Cookie
	for range 6000 {
		r := httptest.NewRecorder()
		s.ServeHTTP(r, httptest.NewRequest("GET", "/anmelden?zurueck="+url.QueryEscape(seite+"/")+"&pruef="+hash("g"), nil))
		if r.Code != 302 {
			t.Fatal(r.Code)
		}
		keks = r.Result().Cookies()[0]
	}
	holeToken(t, h)
	l, ok := s.oeffne(keks.Value)
	if !ok || strings.Contains(keks.Value, l.State) || len(keks.Value) > 3000 {
		t.Fatal("Cookie", ok, len(keks.Value))
	}
	zurueck := func(wert, state string) int {
		q, _ := http.NewRequest("GET", h.URL+"/rueckkehr?code=c&state="+state, nil)
		q.AddCookie(&http.Cookie{Name: "treff_anmeldung", Value: wert})
		a, err := c.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		a.Body.Close()
		return a.StatusCode
	}
	if zurueck(keks.Value, "anderer") != 400 || zurueck(keks.Value[:len(keks.Value)-2]+"AA", l.State) != 400 || zurueck("", l.State) != 400 {
		t.Error("veränderte Anmeldung angenommen")
	}
	s.jetzt = func() time.Time { return time.Now().Add(anmeldezeit + time.Minute) }
	if zurueck(keks.Value, l.State) != 400 {
		t.Error("abgelaufene Anmeldung angenommen")
	}
}

func TestAdresse(t *testing.T) {
	s := &oeffentlich{}
	for x, soll := range map[string]string{"203.0.113.7:5": "203.0.113.7", "[::ffff:203.0.113.7]:5": "203.0.113.7", "[2001:db8:1:2:3::4]:5": "2001:db8:1:2::/64", "[2001:db8:1:2:ffff::9]:5": "2001:db8:1:2::/64"} {
		q := httptest.NewRequest("GET", "/ws", nil)
		if q.RemoteAddr = x; s.adresse(q) != soll {
			t.Error(x, s.adresse(q))
		}
	}
}

// Ohne Ausweis gibt es nur einen Teil der Plätze. Wer sich ausweist, macht seinen wieder frei.
func TestPlaetzeFuerFremde(t *testing.T) {
	s, h, _ := aufbau(t)
	waehle := func() (*websocket.Conn, error) {
		c, _, err := websocket.Dial(t.Context(), strings.Replace(h.URL, "http", "ws", 1)+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {seite}}})
		return c, err
	}
	s.mu.Lock()
	s.fremde["127.0.0.1"] = maxFremdeJe - 1
	s.mu.Unlock()
	c, err := waehle()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waehle(); err == nil {
		t.Error("zu viele ohne Ausweis")
	}
	c.CloseNow()
	for range 50 {
		s.mu.Lock()
		n := s.fremde["127.0.0.1"]
		s.mu.Unlock()
		if n == maxFremdeJe-1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("Platz blieb belegt")
}
