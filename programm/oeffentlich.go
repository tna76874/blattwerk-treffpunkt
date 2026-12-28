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
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/oauth2"

	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

const (
	anmeldezeit                = 10 * time.Minute
	leitzeit                   = 12 * time.Hour
	maxLeitungen, maxJeAdresse = 3000, 1000 // hinter einer Schule steckt oft nur eine Adresse
)

// oeffentlich ist der Server im Internet: Browser kommen über WebSocket, Gruppen öffnet, wer sich mit OIDC anmeldet.
type oeffentlich struct {
	seiten   []string
	gruppen  *gruppen.Server
	oauth    oauth2.Config
	pruefer  *oidc.IDTokenVerifier
	leitung  []string  // erlaubte Adressen: name@schule.de, @schule.de oder *
	aufsicht []string  // darf im Notfall jede Gruppe löschen
	material *material // Arbeitsblätter und Lösungen, nil: keine
	leser    []string  // wer das Material bekommt, sonst wie leitung
	proxy    bool      // steht hinter einem Reverse-Proxy, die Adresse der Gäste steht in X-Forwarded-For
	sicher   bool      // Cookies nur über https
	jetzt    func() time.Time

	mu        sync.Mutex
	laeufe    map[string]lauf      // state → Anmeldung unterwegs
	scheine   map[string]schein    // einmal gültig, holt die Website gegen ein Token ab
	tokens    map[string]anmeldung // Hash des Tokens
	leitungen map[string]int       // Verbindungen je Adresse
	summe     int
}

type lauf struct {
	zurueck, pruef, nonce, beweis string
	bis                           time.Time
}
type schein struct {
	pruef string
	wer   anmeldung
	bis   time.Time
}
type anmeldung struct {
	person
	material bool // darf Arbeitsblätter und Lösungen laden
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

func neuOeffentlich(g *gruppen.Server, seiten, wer []string) *oeffentlich {
	return &oeffentlich{gruppen: g, seiten: seiten, leitung: wer, jetzt: time.Now, sicher: true, laeufe: map[string]lauf{}, scheine: map[string]schein{}, tokens: map[string]anmeldung{}, leitungen: map[string]int{}}
}

// raeumeAuf entfernt Abgelaufenes, das Schloss muss zu sein.
func (s *oeffentlich) raeumeAuf() {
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

func (s *oeffentlich) wer(q *http.Request) (anmeldung, bool) {
	t, ok := strings.CutPrefix(q.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return anmeldung{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l, da := s.tokens[hash(t)]
	return l, da && s.jetzt().Before(l.bis)
}

func (s *oeffentlich) ServeHTTP(r http.ResponseWriter, q *http.Request) {
	r.Header().Set("Referrer-Policy", "no-referrer")
	switch q.URL.Path {
	case "/gesund":
		sag(r, 200, "ok")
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
		sag(r, 200, "Hier läuft ein Blattwerk-Server. Zum Mitmachen: "+s.seiten[0]+"/#/treffpunkt")
		return
	}
	if !kopf(s.seiten, r, q) {
		return
	}
	l, da := s.wer(q)
	switch q.URL.Path {
	case "/":
		gib(r, map[string]any{"name": "blattwerk-treffpunkt", "version": Version, "protokoll": Protokoll, "server": s.gruppen.Name(), "wer": l.name, "drin": da})
		return
	case "/schein":
		s.einloesen(r, q)
		return
	case "/abmelden":
		if nurJSON(r, q) {
			s.mu.Lock()
			delete(s.tokens, hash(strings.TrimPrefix(q.Header.Get("Authorization"), "Bearer ")))
			s.mu.Unlock()
			gib(r, true)
		}
		return
	}
	if !da {
		sag(r, 401, "Bitte melde dich an")
		return
	}
	if q.URL.Path == "/material" || strings.HasPrefix(q.URL.Path, "/material/") {
		if s.material == nil || !l.material {
			sag(r, 403, "Für dieses Konto gibt es hier kein Material")
			return
		}
		s.material.bediene(r, q)
		return
	}
	verwalte(s.gruppen, l.person, r, q)
}

// ---- Anmeldung der Lehrkraft. Die Website schickt den Hash eines Geheimnisses mit und kann nur damit den Schein einlösen.

func (s *oeffentlich) anmelden(r http.ResponseWriter, q *http.Request) {
	z, err := url.Parse(q.URL.Query().Get("zurueck"))
	pruef := q.URL.Query().Get("pruef")
	if err != nil || !slices.Contains(s.seiten, z.Scheme+"://"+z.Host) || len(pruef) != 43 {
		sag(r, 400, "Diese Webseite darf den Server nicht benutzen")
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
		sag(r, 503, "Gerade melden sich zu viele an")
		return
	}
	http.SetCookie(r, &http.Cookie{Name: "treff_anmeldung", Value: hash(state), Path: "/rueckkehr", MaxAge: int(anmeldezeit.Seconds()), HttpOnly: true, Secure: s.sicher, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, s.oauth.AuthCodeURL(state, oidc.Nonce(l.nonce), oauth2.S256ChallengeOption(l.beweis)), http.StatusFound)
}

func (s *oeffentlich) rueckkehr(r http.ResponseWriter, q *http.Request) {
	state := q.URL.Query().Get("state")
	s.mu.Lock()
	l, da := s.laeufe[state]
	delete(s.laeufe, state)
	s.mu.Unlock()
	c, err := q.Cookie("treff_anmeldung")
	if !da || s.jetzt().After(l.bis) || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(hash(state))) != 1 {
		sag(r, 400, "Die Anmeldung ist abgelaufen. Geh zurück zu Blattwerk und fang noch einmal an")
		return
	}
	zurueck := func(k, v string) {
		http.Redirect(r, q, l.zurueck+"#/treffpunkt?"+k+"="+url.QueryEscape(v), http.StatusFound)
	}
	wer, err := s.pruefe(q.Context(), q.URL.Query().Get("code"), l)
	if err != nil {
		var n gruppen.Nein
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

func (s *oeffentlich) pruefe(ctx context.Context, code string, l lauf) (w anmeldung, err error) {
	if code == "" {
		return w, gruppen.Nein("Die Anmeldung wurde abgebrochen")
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
	echt := a.Geprueft == nil || *a.Geprueft
	aufsicht := passt(s.aufsicht, a.Email, a.Geprueft != nil && *a.Geprueft)
	if !aufsicht && !s.darfLeiten(a.Email, echt) {
		return w, gruppen.Nein("Mit diesem Konto kannst du hier keine Gruppen öffnen")
	}
	n := a.Name
	for _, x := range []string{a.Preferred, a.Email, id.Subject} {
		if n == "" {
			n = x
		}
	}
	return anmeldung{person{id.Issuer + "|" + id.Subject, n, aufsicht}, s.material != nil && passt(s.leser, a.Email, echt), s.jetzt().Add(leitzeit)}, nil
}

func (s *oeffentlich) darfLeiten(mail string, geprueft bool) bool {
	return passt(s.leitung, mail, geprueft)
}

func passt(liste []string, mail string, geprueft bool) bool {
	mail = strings.ToLower(mail)
	for _, x := range liste {
		x = strings.ToLower(x)
		if x == "*" || geprueft && mail != "" && (x == mail || strings.HasPrefix(x, "@") && strings.HasSuffix(mail, x)) {
			return true
		}
	}
	return false
}

func (s *oeffentlich) einloesen(r http.ResponseWriter, q *http.Request) {
	if !nurJSON(r, q) {
		return
	}
	var x struct {
		Schein string `json:"schein"`
		Geheim string `json:"geheim"`
	}
	if json.NewDecoder(http.MaxBytesReader(r, q.Body, 2000)).Decode(&x) != nil {
		sag(r, 400, "Das habe ich nicht verstanden")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raeumeAuf()
	k, da := s.scheine[hash(x.Schein)]
	delete(s.scheine, hash(x.Schein))
	if !da || subtle.ConstantTimeCompare([]byte(hash(x.Geheim)), []byte(k.pruef)) != 1 {
		sag(r, 400, "Die Anmeldung ist abgelaufen, melde dich noch einmal an")
		return
	}
	t := geheim()
	s.tokens[hash(t)] = k.wer
	gib(r, map[string]any{"token": t, "wer": k.wer.name, "bis": k.wer.bis.UnixMilli(), "material": k.wer.material})
}

// ---- Gäste

func (s *oeffentlich) adresse(q *http.Request) string {
	a, _, _ := net.SplitHostPort(q.RemoteAddr)
	if s.proxy { // der letzte Eintrag stammt vom eigenen Reverse-Proxy
		l := strings.Split(strings.Join(q.Header.Values("X-Forwarded-For"), ","), ",")
		if x := strings.TrimSpace(l[len(l)-1]); net.ParseIP(x) != nil {
			return x
		}
	}
	return a
}

func (s *oeffentlich) gast(r http.ResponseWriter, q *http.Request) {
	if !slices.Contains(s.seiten, q.Header.Get("Origin")) {
		sag(r, 403, "Diese Webseite darf den Server nicht benutzen")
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
		sag(r, 503, "Der Server ist voll")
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
	c.SetReadLimit(gruppen.MaxPaket)
	ctx, halt := context.WithCancel(context.Background())
	k := &kanal{c: c, ctx: ctx, halt: halt}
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
	s.gruppen.Bediene(k)
}

type kanal struct {
	c    *websocket.Conn
	ctx  context.Context
	halt context.CancelFunc
}

func (k *kanal) Lies() ([]byte, error) { _, b, err := k.c.Read(k.ctx); return b, err }
func (k *kanal) Schreib(b []byte) error {
	ctx, halt := context.WithTimeout(k.ctx, 60*time.Second)
	defer halt()
	return k.c.Write(ctx, websocket.MessageText, b)
}
func (k *kanal) Schliesse() error { k.halt(); return k.c.CloseNow() }
func (k *kanal) Echt() bool       { return true } // dafür sorgt TLS

// ---- Start

// wert liest NAME oder den Inhalt der Datei aus NAME_DATEI (für Docker Secrets).
func wert(name string) string {
	if d := os.Getenv(name + "_DATEI"); d != "" {
		b, err := os.ReadFile(d)
		if err != nil {
			ende(err)
		}
		return strings.TrimSpace(string(b))
	}
	return strings.TrimSpace(os.Getenv(name))
}

func liste(t string) (l []string) {
	for _, x := range strings.Split(t, ",") {
		if x = strings.TrimRight(strings.TrimSpace(x), "/"); x != "" {
			l = append(l, x)
		}
	}
	return
}

func ende(a ...any) { fmt.Fprintln(os.Stderr, a...); os.Exit(1) }

// starteOeffentlich liest die Umgebungsvariablen, siehe docs/SERVER.md.
func starteOeffentlich(domain string) {
	brauche := func(n string) string {
		w := wert(n)
		if w == "" {
			ende("Es fehlt die Einstellung " + n + ", siehe docs/SERVER.md")
		}
		return w
	}
	seiten, wer, aussteller := liste(brauche("TREFF_WEBSEITEN")), liste(brauche("TREFF_LEITUNG")), brauche("TREFF_OIDC_AUSSTELLER")
	ordner := wert("TREFF_ORDNER")
	if ordner == "" {
		ordner = "daten"
	}
	if err := os.MkdirAll(ordner, 0o700); err != nil {
		ende(err)
	}
	ctx, halt := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer halt()
	anbieter, err := oidc.NewProvider(ctx, aussteller)
	if err != nil {
		ende("Der Anmeldedienst antwortet nicht:", err)
	}
	g, err := gruppen.Oeffne(filepath.Join(ordner, "gruppen.json"), domain)
	if err != nil {
		ende(err)
	}
	ziele, err := luanti.LiesZiele(wert("TREFF_LUANTI"))
	if err != nil {
		ende("TREFF_LUANTI:", err)
	}
	for _, z := range ziele {
		wo := ""
		if z.Intern {
			wo = ", darf im eigenen Netz liegen"
		}
		fmt.Println("Luanti-Server freigegeben:", z.Name, "("+z.Adresse+wo+")")
	}
	g.Spiele(luanti.Neu(ziele))
	go g.Zeittakt(ctx.Done())
	s := neuOeffentlich(g, seiten, wer)
	s.aufsicht = liste(wert("TREFF_AUFSICHT"))
	if slices.Contains(s.aufsicht, "*") {
		ende("TREFF_AUFSICHT braucht einzelne Adressen, * wäre zu viel")
	}
	if ort := wert("TREFF_MATERIAL"); ort != "" {
		if s.leser = liste(wert("TREFF_MATERIAL_FUER")); len(s.leser) == 0 {
			s.leser = wer
		}
		if slices.Contains(s.leser, "*") { // sonst kämen auch Lernende mit Schulkonto an alle Lösungen
			ende("Wer das Material bekommt, muss feststehen: Trag in TREFF_MATERIAL_FUER die Adressen der Lehrkräfte ein, * geht hier nicht")
		}
		if s.material, err = oeffneMaterial(ort, ordner); err != nil {
			ende("Die Materialsammlung lässt sich nicht öffnen:", err)
		}
		fmt.Println("Materialsammlung mit", len(s.material.dateien), "Dateien")
	}
	id := brauche("TREFF_OIDC_ID")
	schema := "https://"
	if strings.HasPrefix(domain, "localhost:") { // nur zum Ausprobieren auf dem eigenen Rechner
		schema, s.sicher = "http://", false
	}
	s.oauth = oauth2.Config{ClientID: id, ClientSecret: wert("TREFF_OIDC_GEHEIM"), Endpoint: anbieter.Endpoint(), RedirectURL: schema + domain + "/rueckkehr", Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
	s.pruefer = anbieter.Verifier(&oidc.Config{ClientID: id})
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	fertig := make(chan struct{})
	go func() {
		<-ctx.Done()
		g.Ende()
		time.Sleep(500 * time.Millisecond)
		srv.Close()
		close(fertig)
	}()
	if lausche := os.Getenv("TREFF_LAUSCHE"); lausche != "" { // hinter einem Reverse-Proxy, der TLS macht
		s.proxy, srv.Addr = true, lausche
		fmt.Println("Blattwerk-Server", Version, "lauscht auf", lausche, "für", domain)
		err = srv.ListenAndServe()
	} else { // ohne Reverse-Proxy: Zertifikat von Let's Encrypt
		m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(domain), Cache: autocert.DirCache(filepath.Join(ordner, "zertifikate"))}
		go http.ListenAndServe(":80", m.HTTPHandler(nil))
		srv.Addr, srv.TLSConfig = ":443", m.TLSConfig()
		fmt.Println("Blattwerk-Server", Version, "läuft unter https://"+domain)
		err = srv.ListenAndServeTLS("", "")
	}
	if ctx.Err() == nil {
		ende(err)
	}
	<-fertig
}
