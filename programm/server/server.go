package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/tna76874/blattwerk-treffpunkt/kern"
	"github.com/tna76874/blattwerk-treffpunkt/web"
)

const (
	anmeldezeit                = 10 * time.Minute
	leitzeit                   = 12 * time.Hour
	maxLeitungen, maxJeAdresse = 3000, 150 // hinter einer Schule steckt oft nur eine Adresse
)

// server: dieselben Räume wie beim Host, nur kommen die Gäste über WebSocket und die Leitung meldet sich mit OIDC an.
type server struct {
	seiten  []string
	treff   *kern.Treff
	oauth   oauth2.Config
	pruefer *oidc.IDTokenVerifier
	leitung []string // erlaubte Adressen: name@schule.de, @schule.de oder *
	proxy   bool     // steht hinter einem Reverse-Proxy, die Adresse der Gäste steht in X-Forwarded-For
	sicher  bool     // Cookies nur über https
	jetzt   func() time.Time

	mu        sync.Mutex
	laeufe    map[string]lauf    // state → Anmeldung unterwegs
	scheine   map[string]schein  // einmal gültig, holt die Website gegen ein Token ab
	tokens    map[string]leitung // Hash des Tokens
	leitungen map[string]int     // Verbindungen je Adresse
	summe     int
}

type lauf struct {
	zurueck, pruef, nonce, beweis string
	bis                           time.Time
}
type schein struct {
	pruef string
	wer   leitung
	bis   time.Time
}
type leitung struct {
	id, name string
	bis      time.Time
}

func geheim() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

func neuerServer(t *kern.Treff, seiten, wer []string) *server {
	t.MehrereRaeume = true
	return &server{treff: t, seiten: seiten, leitung: wer, jetzt: time.Now, sicher: true, laeufe: map[string]lauf{}, scheine: map[string]schein{}, tokens: map[string]leitung{}, leitungen: map[string]int{}}
}

// raeumeAuf entfernt Abgelaufenes, das Schloss muss zu sein.
func (s *server) raeumeAuf() {
	j := s.jetzt()
	for k, x := range s.laeufe {
		if j.After(x.bis) {
			delete(s.laeufe, k)
		}
	}
	for k, x := range s.scheine {
		if j.After(x.bis) {
			delete(s.scheine, k)
		}
	}
	for k, x := range s.tokens {
		if j.After(x.bis) {
			delete(s.tokens, k)
		}
	}
}

func (s *server) wer(q *http.Request) (leitung, bool) {
	t, ok := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return leitung{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, da := s.tokens[hash(t)]
	return l, da && s.jetzt().Before(l.bis)
}

func (s *server) ServeHTTP(r http.ResponseWriter, q *http.Request) {
	r.Header().Set("Referrer-Policy", "no-referrer")
	switch q.URL.Path {
	case "/gesund":
		web.Sag(r, 200, "ok")
		return
	case "/anmelden":
		s.anmelden(r, q)
		return
	case "/rueckkehr":
		s.rueckkehr(r, q)
		return
	case "/ws":
		s.gast(r, q)
		return
	}
	if q.URL.Path == "/" && q.Header.Get("Origin") == "" {
		web.Sag(r, 200, "Hier läuft ein Blattwerk-Treffpunkt. Zum Mitmachen: "+s.seiten[0]+"/#/treffpunkt")
		return
	}
	if !web.Kopf(s.seiten, r, q) {
		return
	}
	l, da := s.wer(q)
	switch q.URL.Path {
	case "/":
		web.Gib(r, map[string]any{"name": "blattwerk-treffpunkt", "version": web.Version, "protokoll": web.Protokoll, "server": true, "treff": true, "wer": l.name, "angemeldet": da})
		return
	case "/schein":
		s.einloesen(r, q)
		return
	case "/abmelden":
		if web.NurJSON(r, q) {
			s.mu.Lock()
			delete(s.tokens, hash(strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer ")))
			s.mu.Unlock()
			web.Gib(r, true)
		}
		return
	}
	if !da {
		web.Sag(r, 401, "Bitte melde dich an")
		return
	}
	web.Verwalte(s.treff, l.id, r, q)
}

// ---- Anmeldung der Leitung. Die Website schickt den Hash eines Geheimnisses mit und kann nur damit den Schein einlösen.

func (s *server) anmelden(r http.ResponseWriter, q *http.Request) {
	z, err := url.Parse(q.URL.Query().Get("zurueck"))
	pruef := q.URL.Query().Get("pruef")
	if err != nil || !slices.Contains(s.seiten, z.Scheme+"://"+z.Host) || len(pruef) != 43 {
		web.Sag(r, 400, "Diese Webseite darf den Treffpunkt nicht benutzen")
		return
	}
	z.Fragment, z.RawQuery, z.User = "", "", nil
	state, l := geheim(), lauf{z.String(), pruef, geheim(), oauth2.GenerateVerifier(), s.jetzt().Add(anmeldezeit)}
	s.mu.Lock()
	s.raeumeAuf()
	voll := len(s.laeufe) > 5000
	if !voll {
		s.laeufe[state] = l
	}
	s.mu.Unlock()
	if voll {
		web.Sag(r, 503, "Gerade melden sich zu viele an")
		return
	}
	http.SetCookie(r, &http.Cookie{Name: "treff_anmeldung", Value: hash(state), Path: "/rueckkehr", MaxAge: int(anmeldezeit.Seconds()), HttpOnly: true, Secure: s.sicher, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, s.oauth.AuthCodeURL(state, oidc.Nonce(l.nonce), oauth2.S256ChallengeOption(l.beweis)), http.StatusFound)
}

func (s *server) rueckkehr(r http.ResponseWriter, q *http.Request) {
	state := q.URL.Query().Get("state")
	s.mu.Lock()
	l, da := s.laeufe[state]
	delete(s.laeufe, state)
	s.mu.Unlock()
	c, err := q.Cookie("treff_anmeldung")
	if !da || s.jetzt().After(l.bis) || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(hash(state))) != 1 {
		web.Sag(r, 400, "Die Anmeldung ist abgelaufen. Geh zurück zu Blattwerk und fang noch einmal an")
		return
	}
	zurueck := func(k, v string) {
		http.Redirect(r, q, l.zurueck+"#/treffpunkt?"+k+"="+url.QueryEscape(v), http.StatusFound)
	}
	wer, err := s.pruefe(q.Context(), q.URL.Query().Get("code"), l)
	if err != nil {
		var n kern.Nein
		if !errors.As(err, &n) {
			fmt.Println("Anmeldung:", err)
			n = "Die Anmeldung hat nicht geklappt"
		}
		zurueck("fehler", string(n))
		return
	}
	k := geheim()
	s.mu.Lock()
	s.scheine[hash(k)] = schein{l.pruef, wer, s.jetzt().Add(time.Minute)}
	s.mu.Unlock()
	zurueck("schein", k)
}

func (s *server) pruefe(ctx context.Context, code string, l lauf) (w leitung, err error) {
	if code == "" {
		return w, kern.Nein("Die Anmeldung wurde abgebrochen")
	}
	ctx, halt := context.WithTimeout(ctx, 20*time.Second)
	defer halt()
	t, err := s.oauth.Exchange(ctx, code, oauth2.VerifierOption(l.beweis))
	if err != nil {
		return w, err
	}
	roh, _ := t.Extra("id_token").(string)
	id, err := s.pruefer.Verify(ctx, roh)
	if err != nil {
		return w, err
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(l.nonce)) != 1 {
		return w, errors.New("falsche Nonce")
	}
	var a struct {
		Email     string `json:"email"`
		Geprueft  *bool  `json:"email_verified"`
		Name      string `json:"name"`
		Preferred string `json:"preferred_username"`
	}
	if err := id.Claims(&a); err != nil {
		return w, err
	}
	if !s.darfLeiten(a.Email, a.Geprueft == nil || *a.Geprueft) {
		return w, kern.Nein("Mit diesem Konto kannst du hier keine Räume öffnen")
	}
	n := a.Name
	for _, x := range []string{a.Preferred, a.Email, id.Subject} {
		if n == "" {
			n = x
		}
	}
	return leitung{id: id.Issuer + "|" + id.Subject, name: n, bis: s.jetzt().Add(leitzeit)}, nil
}

func (s *server) darfLeiten(mail string, geprueft bool) bool {
	mail = strings.ToLower(mail)
	for _, x := range s.leitung {
		x = strings.ToLower(x)
		if x == "*" || geprueft && mail != "" && (x == mail || strings.HasPrefix(x, "@") && strings.HasSuffix(mail, x)) {
			return true
		}
	}
	return false
}

func (s *server) einloesen(r http.ResponseWriter, q *http.Request) {
	if !web.NurJSON(r, q) {
		return
	}
	var x struct {
		Schein string `json:"schein"`
		Geheim string `json:"geheim"`
	}
	if json.NewDecoder(http.MaxBytesReader(r, q.Body, 2000)).Decode(&x) != nil {
		web.Sag(r, 400, "Das habe ich nicht verstanden")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raeumeAuf()
	k, da := s.scheine[hash(x.Schein)]
	delete(s.scheine, hash(x.Schein))
	if !da || subtle.ConstantTimeCompare([]byte(hash(x.Geheim)), []byte(k.pruef)) != 1 {
		web.Sag(r, 400, "Die Anmeldung ist abgelaufen, melde dich noch einmal an")
		return
	}
	t := geheim()
	s.tokens[hash(t)] = k.wer
	web.Gib(r, map[string]any{"token": t, "wer": k.wer.name, "bis": k.wer.bis.UnixMilli()})
}

// ---- Gäste

func (s *server) adresse(q *http.Request) string {
	a, _, _ := net.SplitHostPort(q.RemoteAddr)
	if s.proxy { // der letzte Eintrag stammt vom eigenen Reverse-Proxy
		l := strings.Split(strings.Join(q.Header.Values("X-Forwarded-For"), ","), ",")
		if x := strings.TrimSpace(l[len(l)-1]); net.ParseIP(x) != nil {
			return x
		}
	}
	return a
}

func (s *server) gast(r http.ResponseWriter, q *http.Request) {
	if !slices.Contains(s.seiten, q.Header.Get("Origin")) {
		web.Sag(r, 403, "Diese Webseite darf den Treffpunkt nicht benutzen")
		return
	}
	a := s.adresse(q)
	s.mu.Lock()
	voll := s.summe >= maxLeitungen || s.leitungen[a] >= maxJeAdresse
	if !voll {
		s.summe++
		s.leitungen[a]++
	}
	s.mu.Unlock()
	if voll {
		web.Sag(r, 503, "Der Treffpunkt ist voll")
		return
	}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.summe--
		if s.leitungen[a]--; s.leitungen[a] <= 0 {
			delete(s.leitungen, a)
		}
	}()
	c, err := websocket.Accept(r, q, &websocket.AcceptOptions{InsecureSkipVerify: true}) // Herkunft ist oben geprüft
	if err != nil {
		return
	}
	c.SetReadLimit(4_500_000)
	ctx, halt := context.WithCancel(context.Background())
	k := &kanal{c: c, ctx: ctx, halt: halt, woher: a}
	defer k.Schliesse()
	go func() { // hält Verbindungen durch Router offen und merkt, wenn jemand weg ist
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(25 * time.Second):
				p, ende := context.WithTimeout(ctx, 15*time.Second)
				err := c.Ping(p)
				if ende(); err != nil {
					halt()
					return
				}
			}
		}
	}()
	s.treff.Bediene(k)
}

type kanal struct {
	c     *websocket.Conn
	ctx   context.Context
	halt  context.CancelFunc
	woher string
}

func (k *kanal) Lies() ([]byte, error) { _, b, err := k.c.Read(k.ctx); return b, err }
func (k *kanal) Schreib(b []byte) error {
	ctx, halt := context.WithTimeout(k.ctx, 60*time.Second)
	defer halt()
	return k.c.Write(ctx, websocket.MessageText, b)
}
func (k *kanal) Schliesse() error { k.halt(); return k.c.CloseNow() }
func (k *kanal) Woher() string    { return k.woher }
func (k *kanal) Echt() bool       { return true } // dafür sorgt TLS
