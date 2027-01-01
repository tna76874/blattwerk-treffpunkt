package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	maxFremde, maxFremdeJe     = 1000, 300  // davon ohne Ausweis: gerade am Verbinden, bei der Einwahl oder beim Umzug
	rumpffrist                 = 10 * time.Second
)

// oeffentlich ist der Server im Internet: Browser kommen über WebSocket, Gruppen öffnet, wer sich mit OIDC anmeldet.
type oeffentlich struct {
	seiten   []string
	gruppen  *gruppen.Server
	oauth    oauth2.Config
	pruefer  *oidc.IDTokenVerifier
	leitung  []string                 // erlaubte Adressen: name@schule.de, @schule.de oder *
	aufsicht []string                 // darf im Notfall jede Gruppe löschen
	material atomic.Pointer[material] // Arbeitsblätter und Lösungen, nil: keine. Die Pflege tauscht sie im Betrieb aus
	quelle   *quelle                  // Material-Repo, nil: Das Material liegt hier
	pflege   *pflege                  // Material aktualisieren, nil: ausgeschaltet
	leser    []string                 // wer das Material bekommt, sonst wie leitung
	proxy    bool                     // steht hinter einem Reverse-Proxy, die Adresse der Gäste steht in X-Forwarded-For
	sicher   bool                     // Cookies nur über https
	jetzt    func() time.Time

	mu        sync.Mutex
	scheine   map[string]schein    // einmal gültig, holt die Website gegen ein Token ab
	tokens    map[string]anmeldung // Hash des Tokens
	leitungen map[string]int       // Verbindungen je Adresse
	summe     int
	fremde    map[string]int // davon ohne Ausweis
	fremd     int
	siegel    cipher.AEAD // verschließt laufende Anmeldungen im Cookie, gilt bis zum Neustart
}

// lauf ist eine Anmeldung, die gerade unterwegs ist. Sie steckt verschlossen im Cookie des Browsers: So kann niemand den Server mit
// angefangenen Anmeldungen füllen.
type lauf struct {
	State, Zurueck, Pruef, Nonce, Beweis string
	Bis                                  time.Time
	Anschluss                            int // Anmeldung des Pflegeprogramms: sein Port auf dem Rechner der Person
}
type schein struct {
	pruef string
	wer   anmeldung
	bis   time.Time
}
type anmeldung struct {
	person
	material bool // darf Arbeitsblätter und Lösungen laden
	pflege   bool // gilt nur für /pflege, sonst nirgends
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
	k := make([]byte, 32)
	rand.Read(k)
	b, _ := aes.NewCipher(k)
	siegel, _ := cipher.NewGCM(b)
	return &oeffentlich{siegel: siegel, fremde: map[string]int{}, gruppen: g, seiten: seiten, leitung: wer, jetzt: time.Now, sicher: true, scheine: map[string]schein{}, tokens: map[string]anmeldung{}, leitungen: map[string]int{}}
}

// raeumeAuf entfernt Abgelaufenes, das Schloss muss zu sein.
func (s *oeffentlich) raeumeAuf() {
	j := s.jetzt()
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
	r.Header().Set("X-Content-Type-Options", "nosniff")
	if q.Method != http.MethodGet { // wer den Rumpf nie zu Ende schickt, hält sonst die Verbindung offen
		http.NewResponseController(r).SetReadDeadline(time.Now().Add(rumpffrist))
	}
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
	if strings.HasPrefix(q.URL.Path, "/pflege/") { // kein Browser: keine Webseite darf dorthin
		s.bedienePflege(r, q)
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
		if !l.material {
			sag(r, 403, "Für dieses Konto gibt es hier kein Material")
			return
		}
		m := s.sammlung(q)
		if m == nil {
			sag(r, 403, "Für dieses Konto gibt es hier kein Material")
			return
		}
		m.bediene(r, q, abruf{l.person.id, l.person.name, s.jetzt()})
		return
	}
	verwalte(s.gruppen, l.person, r, q)
}

// sammlung ist das Material für diese Anfrage. Aus dem Repo gibt es je Stand der Website das passende, sie nennt ihren Commit.
func (s *oeffentlich) sammlung(q *http.Request) *material {
	if s.quelle != nil {
		return s.quelle.fuer(q.Context(), q.URL.Query().Get("seite"))
	}
	return s.material.Load()
}

// ---- Anmeldung der Lehrkraft. Die Website schickt den Hash eines Geheimnisses mit und kann nur damit den Schein einlösen.

func (s *oeffentlich) anmelden(r http.ResponseWriter, q *http.Request) {
	z, err := url.Parse(q.URL.Query().Get("zurueck"))
	pruef := q.URL.Query().Get("pruef")
	if err != nil || !slices.Contains(s.seiten, z.Scheme+"://"+z.Host) || len(pruef) != 43 || len(z.String()) > 1000 {
		sag(r, 400, "Diese Webseite darf den Server nicht benutzen")
		return
	}
	z.Fragment, z.RawQuery, z.User = "", "", nil
	s.zumDienst(r, q, lauf{Zurueck: z.String(), Pruef: pruef})
}

// zumDienst schickt den Browser zum Anmeldedienst.
func (s *oeffentlich) zumDienst(r http.ResponseWriter, q *http.Request, l lauf) {
	l.State, l.Nonce, l.Beweis, l.Bis = geheim(), geheim(), oauth2.GenerateVerifier(), s.jetzt().Add(anmeldezeit)
	http.SetCookie(r, &http.Cookie{Name: "treff_anmeldung", Value: s.verschliesse(l), Path: "/rueckkehr", MaxAge: int(anmeldezeit.Seconds()), HttpOnly: true, Secure: s.sicher, SameSite: http.SameSiteLaxMode})
	http.Redirect(r, q, s.oauth.AuthCodeURL(l.State, oidc.Nonce(l.Nonce), oauth2.S256ChallengeOption(l.Beweis)), http.StatusFound)
}

func (s *oeffentlich) verschliesse(l lauf) string {
	b, _ := json.Marshal(l)
	n := make([]byte, s.siegel.NonceSize())
	rand.Read(n)
	return base64.RawURLEncoding.EncodeToString(s.siegel.Seal(n, n, b, nil))
}

func (s *oeffentlich) oeffne(t string) (l lauf, ok bool) {
	b, err := base64.RawURLEncoding.DecodeString(t)
	if n := s.siegel.NonceSize(); err == nil && len(b) > n {
		if b, err = s.siegel.Open(nil, b[:n], b[n:], nil); err == nil {
			return l, json.Unmarshal(b, &l) == nil && s.jetzt().Before(l.Bis)
		}
	}
	return l, false
}

func (s *oeffentlich) rueckkehr(r http.ResponseWriter, q *http.Request) {
	var l lauf
	da := false
	if c, err := q.Cookie("treff_anmeldung"); err == nil {
		l, da = s.oeffne(c.Value)
	}
	http.SetCookie(r, &http.Cookie{Name: "treff_anmeldung", Path: "/rueckkehr", MaxAge: -1, HttpOnly: true, Secure: s.sicher, SameSite: http.SameSiteLaxMode}) // gilt nur einmal
	if !da || subtle.ConstantTimeCompare([]byte(l.State), []byte(q.URL.Query().Get("state"))) != 1 {
		sag(r, 400, "Die Anmeldung ist abgelaufen. Geh zurück zu Blattwerk und fang noch einmal an")
		return
	}
	zurueck := func(k, v string) {
		if l.Anschluss != 0 {
			http.Redirect(r, q, fmt.Sprintf("http://127.0.0.1:%d/?%s=%s", l.Anschluss, k, url.QueryEscape(v)), http.StatusFound)
			return
		}
		http.Redirect(r, q, l.Zurueck+"#/treffpunkt?"+k+"="+url.QueryEscape(v), http.StatusFound)
	}
	wer, err := s.pruefe(q.Context(), q.URL.Query().Get("code"), l)
	if err != nil {
		var n gruppen.Nein
		if !errors.As(err, &n) {
			fmt.Println("Anmeldung:", kurz(err))
			n = "Die Anmeldung hat nicht geklappt"
		}
		zurueck("fehler", string(n))
		return
	}
	k := geheim()
	s.mu.Lock()
	s.scheine[hash(k)] = schein{l.Pruef, wer, s.jetzt().Add(time.Minute)}
	s.mu.Unlock()
	zurueck("schein", k)
}

// kurz lässt weg, was der Anmeldedienst über eine Person mitschickt.
func kurz(err error) string {
	var a *oauth2.RetrieveError
	if errors.As(err, &a) {
		return "Der Anmeldedienst lehnt ab: " + a.ErrorCode
	}
	t := err.Error()
	if len(t) > 200 {
		t = t[:200] + " …"
	}
	return t
}

func (s *oeffentlich) pruefe(ctx context.Context, code string, l lauf) (w anmeldung, err error) {
	if code == "" {
		return w, gruppen.Nein("Die Anmeldung wurde abgebrochen")
	}
	ctx, halt := context.WithTimeout(ctx, 20*time.Second)
	defer halt()
	t, err := s.oauth.Exchange(ctx, code, oauth2.VerifierOption(l.Beweis))
	if err != nil {
		return w, err
	}
	roh, _ := t.Extra("id_token").(string)
	id, err := s.pruefer.Verify(ctx, roh)
	if err != nil {
		return w, err
	}
	if subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(l.Nonce)) != 1 {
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
	n := a.Name
	for _, x := range []string{a.Preferred, a.Email, id.Subject} {
		if n == "" {
			n = x
		}
	}
	if l.Anschluss != 0 {
		if s.pflege == nil || !passt(s.pflege.wer, a.Email, a.Geprueft != nil && *a.Geprueft) {
			return w, gruppen.Nein("Mit diesem Konto kannst du das Material hier nicht pflegen")
		}
		return anmeldung{person: person{id.Issuer + "|" + id.Subject, n, false}, pflege: true}, nil
	}
	aufsicht := passt(s.aufsicht, a.Email, a.Geprueft != nil && *a.Geprueft)
	if !aufsicht && !s.darfLeiten(a.Email, echt) {
		return w, gruppen.Nein("Mit diesem Konto kannst du hier keine Gruppen öffnen")
	}
	return anmeldung{person: person{id.Issuer + "|" + id.Subject, n, aufsicht}, material: passt(s.leser, a.Email, echt), bis: s.jetzt().Add(leitzeit)}, nil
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
	w, ok := s.loeseEin(r, q, false)
	if !ok {
		return
	}
	t := geheim()
	s.mu.Lock()
	s.tokens[hash(t)] = w
	s.mu.Unlock()
	gib(r, map[string]any{"token": t, "wer": w.name, "bis": w.bis.UnixMilli(), "material": w.material && s.sammlung(q) != nil})
}

// loeseEin tauscht einen Schein gegen die Anmeldung. Einer der Website gilt nicht für die Pflege und umgekehrt.
func (s *oeffentlich) loeseEin(r http.ResponseWriter, q *http.Request, pflege bool) (anmeldung, bool) {
	var x struct {
		Schein string `json:"schein"`
		Geheim string `json:"geheim"`
	}
	if !nurJSON(r, q) || !liesJSON(r, q, &x) {
		return anmeldung{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raeumeAuf()
	k, da := s.scheine[hash(x.Schein)]
	delete(s.scheine, hash(x.Schein))
	if !da || k.wer.pflege != pflege || subtle.ConstantTimeCompare([]byte(hash(x.Geheim)), []byte(k.pruef)) != 1 {
		sag(r, 400, "Die Anmeldung ist abgelaufen, melde dich noch einmal an")
		return anmeldung{}, false
	}
	return k.wer, true
}

// ---- Gäste

// adresse, von der jemand kommt. Ein IPv6-Anschluss hat unzählige, deshalb zählt dort das Netz.
func (s *oeffentlich) adresse(q *http.Request) string {
	a, err := netip.ParseAddr(s.genau(q))
	if err != nil {
		return ""
	}
	if a = a.Unmap().WithZone(""); a.Is6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.String()
}

func (s *oeffentlich) genau(q *http.Request) string {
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
	voll := s.summe >= maxLeitungen || s.leitungen[a] >= maxJeAdresse || s.fremd >= maxFremde || s.fremde[a] >= maxFremdeJe
	if !voll {
		s.summe++
		s.leitungen[a]++
		s.fremd++
		s.fremde[a]++
	}
	s.mu.Unlock()
	if voll {
		sag(r, 503, "Der Server ist voll")
		return
	}
	drin := sync.OnceFunc(func() { // hat sich ausgewiesen oder ist gegangen
		s.mu.Lock()
		defer s.mu.Unlock()
		s.fremd--
		if s.fremde[a]--; s.fremde[a] <= 0 {
			delete(s.fremde, a)
		}
	})
	defer func() {
		drin()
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
	k := &kanal{c: c, ctx: ctx, halt: halt, drin: drin}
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
	drin func()
}

func (k *kanal) Lies() ([]byte, error) { _, b, err := k.c.Read(k.ctx); return b, err }
func (k *kanal) Schreib(b []byte) error {
	ctx, halt := context.WithTimeout(k.ctx, 60*time.Second)
	defer halt()
	return k.c.Write(ctx, websocket.MessageText, b)
}
func (k *kanal) Schliesse() error { k.halt(); return k.c.CloseNow() }
func (k *kanal) Drin()            { k.drin() }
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
	ort, pfleger, zugang := wert("TREFF_MATERIAL"), liste(wert("TREFF_PFLEGE")), wert("TREFF_MATERIAL_SCHLUESSEL")
	if ort != "" || len(pfleger) > 0 || zugang != "" {
		if s.leser = liste(wert("TREFF_MATERIAL_FUER")); len(s.leser) == 0 {
			s.leser = wer
		}
		if slices.Contains(s.leser, "*") { // sonst kämen auch Lernende mit Schulkonto an alle Lösungen
			ende("Wer das Material bekommt, muss feststehen: Trag in TREFF_MATERIAL_FUER die Adressen der Lehrkräfte ein, * geht hier nicht")
		}
		if slices.ContainsFunc(pfleger, func(x string) bool { return strings.Index(x, "@") < 1 }) {
			ende("TREFF_PFLEGE braucht einzelne Adressen wie name@schule.de")
		}
		if zugang != "" {
			if ort != "" || len(pfleger) > 0 {
				fmt.Println("TREFF_MATERIAL_SCHLUESSEL gilt, TREFF_MATERIAL und TREFF_PFLEGE bleiben unbenutzt")
				ort, pfleger = "", nil
			}
			if s.quelle, err = neueQuelle(wert("TREFF_MATERIAL_QUELLE"), ordner, zugang); err != nil {
				ende("TREFF_MATERIAL_SCHLUESSEL:", err)
			}
			go s.quelle.laufe(ctx)
		}
		var m *material
		if zugang == "" {
			m, err = waehleMaterial(ort, ordner)
		}
		if err != nil {
			ende("Die Materialsammlung lässt sich nicht öffnen:", err)
		}
		if m != nil {
			s.material.Store(m)
			fmt.Println("Materialsammlung mit", len(m.dateien), "Dateien")
		}
		if len(pfleger) > 0 {
			s.pflege = neuePflege(ordner, pfleger)
			s.pflege.loescheAltes(s) // was vor einem Neustart liegen blieb
			fmt.Println("Das Material lässt sich mit blattwerk-pflege aktualisieren")
		}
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
		go (&http.Server{Addr: ":80", Handler: m.HTTPHandler(nil), ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 30 * time.Second}).ListenAndServe()
		srv.Addr, srv.TLSConfig = ":443", m.TLSConfig()
		fmt.Println("Blattwerk-Server", Version, "läuft unter https://"+domain)
		err = srv.ListenAndServeTLS("", "")
	}
	if ctx.Err() == nil {
		ende(err)
	}
	<-fertig
}
