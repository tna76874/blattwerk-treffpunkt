package main

import (
	"context"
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

	"github.com/tna76874/blattwerk-treffpunkt/kern"
	"github.com/tna76874/blattwerk-treffpunkt/web"
)

const seite = "https://s.hilberg.eu"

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
		web.Gib(w, map[string]any{"issuer": a.URL, "authorization_endpoint": a.URL + "/a", "token_endpoint": a.URL + "/t", "jwks_uri": a.URL + "/k", "id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	m.HandleFunc("/k", func(w http.ResponseWriter, _ *http.Request) {
		web.Gib(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &k.PublicKey, KeyID: "1", Algorithm: "RS256", Use: "sig"}}})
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
		j, _ := s.Sign(b)
		c, _ := j.CompactSerialize()
		web.Gib(w, map[string]any{"access_token": "x", "token_type": "Bearer", "id_token": c})
	})
	a.Server = httptest.NewServer(m)
	t.Cleanup(a.Close)
	return a
}

func aufbau(t *testing.T) (*server, *httptest.Server, *anmeldedienst) {
	tr, err := kern.OeffneTresor(filepath.Join(t.TempDir(), "t.db"), "geheim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Schliesse() })
	x, err := kern.Oeffne(tr)
	if err != nil {
		t.Fatal(err)
	}
	d := neuerDienst(t)
	p, err := oidc.NewProvider(context.Background(), d.URL)
	if err != nil {
		t.Fatal(err)
	}
	s := neuerServer(x, []string{seite}, []string{"@schule.example"})
	s.sicher = false
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.oauth = oauth2.Config{ClientID: "bw", Endpoint: p.Endpoint(), RedirectURL: h.URL + "/rueckkehr", Scopes: []string{"openid"}}
	s.pruefer = p.Verifier(&oidc.Config{ClientID: "bw"})
	return s, h, d
}

// anmeldung geht wie ein Browser alle Umleitungen mit und liefert die Adresse, bei der Blattwerk wieder ankommt.
func anmeldung(t *testing.T, h *httptest.Server, zurueck, pruef string) (int, string) {
	j, _ := cookiejar.New(nil)
	ziel := ""
	c := http.Client{Jar: j, CheckRedirect: func(q *http.Request, _ []*http.Request) error {
		if q.URL.Host == "s.hilberg.eu" {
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

func ruf(t *testing.T, h *httptest.Server, pfad, token string, d any) (int, string) {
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
	_, ziel := anmeldung(t, h, seite+"/", hash("g"))
	_, k, ok := strings.Cut(ziel, "#/treffpunkt?schein=")
	if !ok {
		t.Fatal(ziel)
	}
	c, b := ruf(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "g"})
	var x struct{ Token string }
	if json.Unmarshal([]byte(b), &x); c != 200 || x.Token == "" {
		t.Fatal(c, b)
	}
	if c, _ := ruf(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "g"}); c != 400 {
		t.Error("Schein gilt zweimal")
	}
	return x.Token
}

func TestAnmeldung(t *testing.T) {
	s, h, d := aufbau(t)
	if c, _ := ruf(t, h, "/v/raeume", "", nil); c != 401 {
		t.Error("ohne Anmeldung", c)
	}
	if c, _ := ruf(t, h, "/v/raeume", "erfunden", nil); c != 401 {
		t.Error("erfundenes Token", c)
	}
	if c, z := anmeldung(t, h, "https://boese.example/", hash("g")); c != 400 || z != "" {
		t.Error("fremde Rückkehradresse", c, z)
	}
	token := holeToken(t, h)
	if c, b := ruf(t, h, "/v/raum.neu", token, map[string]string{"name": "7b"}); c != 200 {
		t.Fatal(c, b)
	}
	_, ziel := anmeldung(t, h, seite+"/", hash("g"))
	_, k, _ := strings.Cut(ziel, "schein=")
	if c, _ := ruf(t, h, "/schein", "", map[string]string{"schein": k, "geheim": "geraten"}); c != 400 {
		t.Error("Schein ohne Geheimnis eingelöst")
	}
	// Eine zweite Lehrkraft sieht die Räume der ersten nicht.
	d.mail = "zwei@schule.example"
	if _, b := ruf(t, h, "/v/raeume", holeToken(t, h), nil); strings.TrimSpace(b) != "[]" {
		t.Error("fremde Räume sichtbar", b)
	}
	d.mail = "kind@anderswo.example"
	if _, z := anmeldung(t, h, seite+"/", hash("g")); !strings.Contains(z, "fehler=") {
		t.Error("fremde Adresse darf leiten", z)
	}
	d.mail, d.falscheNonce = "zwei@schule.example", true
	if _, z := anmeldung(t, h, seite+"/", hash("g")); !strings.Contains(z, "fehler=") {
		t.Error("falsche Nonce", z)
	}
	a, _ := http.Get(h.URL + "/rueckkehr?code=c&state=erfunden")
	if a.StatusCode != 400 {
		t.Error("erfundener state", a.StatusCode)
	}
	s.jetzt = func() time.Time { return time.Now().Add(13 * time.Hour) }
	if c, _ := ruf(t, h, "/v/raeume", token, nil); c != 401 {
		t.Error("Token läuft nicht ab", c)
	}
}

func TestGast(t *testing.T) {
	_, h, _ := aufbau(t)
	token := holeToken(t, h)
	var r kern.RaumSicht
	tu := func(was string, d map[string]any) {
		d["raum"] = r.Id
		c, b := ruf(t, h, "/v/"+was, token, d)
		if c != 200 || json.Unmarshal([]byte(b), &r) != nil {
			t.Fatal(was, c, b)
		}
	}
	tu("raum.neu", map[string]any{"name": "7b"})
	tu("raum.offen", map[string]any{"an": true})
	tu("link.neu", map[string]any{})
	if c, _ := ruf(t, h, "/v/pin.neu", token, map[string]any{"raum": r.Id, "minuten": 0}); c != 400 {
		t.Error("PIN ohne Ablauf auf dem Server")
	}
	ws := "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"
	if _, a, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://boese.example"}}}); err == nil || a.StatusCode != 403 {
		t.Error("fremde Webseite kommt herein")
	}
	c, _, err := websocket.Dial(t.Context(), ws, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {seite}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.Write(t.Context(), websocket.MessageText, []byte(`{"i":1,"t":"einlass","d":{"link":"`+r.Link+`"}}`))
	_, b, err := c.Read(t.Context())
	if err != nil || !strings.Contains(string(b), `"raum":"7b"`) {
		t.Fatal(string(b), err)
	}
}

func TestDarfLeiten(t *testing.T) {
	s := &server{leitung: []string{"@schule.de", "a@b.de"}}
	for m, soll := range map[string]bool{"x@schule.de": true, "A@B.de": true, "x@boeseschule.de": false, "x@schule.de.boese.de": false, "": false} {
		if s.darfLeiten(m, true) != soll {
			t.Error(m)
		}
	}
	if s.darfLeiten("x@schule.de", false) {
		t.Error("ungeprüfte Adresse")
	}
}
