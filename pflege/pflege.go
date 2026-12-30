// Package pflege ist das Gegenstück zu programm/pflege.go: Es überträgt eine neue material.json auf den Treffpunkt-Server, aber nur
// die PDFs, die dort fehlen.
package pflege

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
)

const (
	gleichzeitig = 4
	versuche     = 12
	hoechstens   = 30 // so viele Grundpausen liegen höchstens zwischen zwei Versuchen
	runden       = 5
)

type Auftrag struct {
	Server string // treff.example.org oder https://treff.example.org
	Datei  string // material.json
	Ja     bool   // nicht nachfragen, ob übertragen werden soll
	Ein    io.Reader
	Aus    io.Writer
	Oeffne func(adresse string) // zeigt eine Seite im Browser
	Warte  time.Duration        // Grundpause vor einem neuen Versuch, sonst eine Sekunde

	basis   string
	netz    *http.Client
	token   string
	geplant bool // der Mensch hat gesehen, was geschieht
	zeile   *bufio.Reader
}

// absage ist eine Antwort des Servers, bei der es nichts hilft, es noch einmal zu versuchen.
type absage struct {
	code int
	text string
}

func (a absage) Error() string { return a.text }

// adresse lässt unverschlüsselt nur den eigenen Rechner zu.
func adresse(s string) (string, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("das ist keine Serveradresse. Beispiel: treff.example.org")
	}
	h := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1" || h == "::1")) {
		return "", errors.New("der Server muss über https erreichbar sein")
	}
	return u.Scheme + "://" + u.Host, nil
}

// Finde sucht material.json im Ordner ab und darüber, auch im Repo blattwerk-inhalt daneben. Leer: nichts gefunden.
func Finde(ab string) string {
	for {
		for _, w := range []string{".", "blattwerk-inhalt", "repos/blattwerk-inhalt"} {
			p := filepath.Join(ab, filepath.FromSlash(w), "material.json")
			if i, err := os.Stat(p); err == nil && i.Mode().IsRegular() {
				return p
			}
		}
		oben := filepath.Dir(ab)
		if oben == ab {
			return ""
		}
		ab = oben
	}
}

func (a *Auftrag) sag(f string, x ...any) { fmt.Fprintf(a.Aus, f+"\n", x...) }

// frag liest eine Zeile. Bricht der Mensch ab, ist auch die Eingabe zu Ende.
func (a *Auftrag) frag(ctx context.Context, f string, x ...any) (string, error) {
	fmt.Fprintf(a.Aus, f, x...)
	type antwort struct {
		t   string
		err error
	}
	c := make(chan antwort, 1)
	go func() { t, err := a.zeile.ReadString('\n'); c <- antwort{strings.TrimSpace(t), err} }()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case t := <-c:
		if t.err != nil && t.t == "" {
			return "", errors.New("keine Eingabe")
		}
		return t.t, nil
	}
}

// Los führt den ganzen Ablauf durch.
func (a *Auftrag) Los(ctx context.Context) error {
	var err error
	if a.basis, err = adresse(a.Server); err != nil {
		return err
	}
	if a.Warte == 0 {
		a.Warte = time.Second
	}
	a.zeile = bufio.NewReader(a.Ein)
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost, t.ExpectContinueTimeout, t.ResponseHeaderTimeout = gleichzeitig, 2*time.Second, 2*time.Minute
	a.netz = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	f, err := os.Open(a.Datei)
	if err != nil {
		return err
	}
	defer f.Close()
	a.sag("Lese %s …", a.Datei)
	x, wo, err := sammlung.Lies(f)
	if err != nil {
		return err
	}
	if i, err := f.Stat(); err == nil {
		a.sag("%d Dateien, geschrieben am %s", len(x.Dateien), i.ModTime().Format("02.01.2006 um 15:04"))
	}

	// Erst nachsehen, ob dort der richtige Server antwortet: ohne Anmeldung muss er ablehnen
	err = a.einmal(ctx, "/pflege/beginn", "application/json", 2, strings.NewReader("{}"), nil)
	var n absage
	if err == nil || errors.As(err, &n) && n.code != 401 && n.code != 404 {
		return errors.New("unter dieser Adresse läuft kein Treffpunkt-Server, der sich so aktualisieren lässt")
	} else if n.code != 401 {
		return fmt.Errorf("%s: %w", a.basis, err)
	}
	if err := a.melde(ctx); err != nil {
		return err
	}
	if err := a.schluessel(ctx); err != nil {
		return err
	}
	fehlt, ja, err := a.plan(ctx, x)
	if err != nil {
		return err
	}
	if !ja {
		a.sag("Abgebrochen, auf dem Server hat sich nichts geändert.")
		return nil
	}
	for runde := 1; len(fehlt) > 0; runde++ { // nachsehen, bis dem Server nichts mehr fehlt
		err := a.uebertrage(ctx, f, x, wo, fehlt)
		if err == nil {
			a.Ja = true
			if fehlt, _, err = a.plan(ctx, x); err == nil && len(fehlt) > 0 && runde == runden {
				err = fmt.Errorf("dem Server fehlen immer noch %d Dateien", len(fehlt))
			}
		}
		if err != nil {
			return fmt.Errorf("%w\nWas angekommen ist, gilt schon. Starte das Programm noch einmal, dann geht es dort weiter", err)
		}
	}
	a.sag("Alles übertragen, der Server räumt auf …")
	for {
		var s struct {
			Stand   string
			Dateien int
		}
		if err := a.ruf(ctx, "/pflege/fertig", struct{}{}, &s); err != nil {
			return err
		}
		if s.Stand == "fertig" {
			a.sag("Fertig. Auf dem Server sind jetzt %d Dateien.", s.Dateien)
			return nil
		}
		if err := pause(ctx, a.Warte); err != nil {
			return err
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// ---- Anmeldung: Der Browser meldet an und kommt mit einem Schein zu diesem Rechner zurück. Einlösen kann ihn nur, wer das Geheimnis hat.

func (a *Auftrag) melde(ctx context.Context) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	b := make([]byte, 32)
	rand.Read(b)
	geheim := base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(geheim))
	fertig := make(chan error, 1)
	var mu sync.Mutex
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		schein, nein := q.URL.Query().Get("schein"), q.URL.Query().Get("fehler")
		if q.URL.Path != "/" || schein == "" && nein == "" {
			w.WriteHeader(404)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if nein != "" {
			io.WriteString(w, nein+"\n\nMehr steht im Programm.")
			select {
			case fertig <- errors.New(nein):
			default:
			}
			return
		}
		var x struct{ Token, Wer string }
		if err := a.ruf(ctx, "/pflege/schein", map[string]string{"schein": schein, "geheim": geheim}, &x); err != nil {
			io.WriteString(w, "Das hat nicht geklappt: "+err.Error()) // ein fremder Schein beendet das Warten nicht
			return
		}
		a.token = x.Token
		a.sag("Angemeldet: %s", x.Wer)
		io.WriteString(w, "Angemeldet. Du kannst dieses Fenster schließen, es geht im Programm weiter.")
		select {
		case fertig <- nil:
		default:
		}
	})}
	go srv.Serve(l)
	defer func() {
		c, halt := context.WithTimeout(context.Background(), 2*time.Second)
		defer halt()
		srv.Shutdown(c)
	}()
	ziel := fmt.Sprintf("%s/pflege/anmelden?anschluss=%d&pruef=%s", a.basis, l.Addr().(*net.TCPAddr).Port, base64.RawURLEncoding.EncodeToString(h[:]))
	a.sag("\nMelde dich im Browser an. Öffnet er sich nicht, dann ruf dort diese Adresse auf:\n%s\n", ziel)
	if a.Oeffne != nil {
		a.Oeffne(ziel)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Minute):
		return errors.New("niemand hat sich angemeldet")
	case err := <-fertig:
		return err
	}
}

func (a *Auftrag) schluessel(ctx context.Context) error {
	var v struct {
		Vorgang string
		Minuten int
	}
	if err := a.ruf(ctx, "/pflege/beginn", struct{}{}, &v); err != nil {
		return err
	}
	a.sag("\nIm Protokoll des Servers steht jetzt ein Einmalschlüssel für den Vorgang %s. Er gilt %d Minuten.", v.Vorgang, v.Minuten)
	a.sag("Zum Beispiel mit: docker compose logs --tail 20 treffpunkt")
	for {
		k, err := a.frag(ctx, "Einmalschlüssel: ")
		if err != nil {
			return err
		}
		if k == "" {
			continue
		}
		var x struct{ Token string }
		err = a.ruf(ctx, "/pflege/schluessel", map[string]string{"schluessel": k}, &x)
		var n absage
		if errors.As(err, &n) && n.code == 403 {
			a.sag("%s", n.text)
			continue
		}
		if err == nil {
			a.token = x.Token
		}
		return err
	}
}

func (a *Auftrag) plan(ctx context.Context, x *sammlung.Inhalt) (map[string]bool, bool, error) {
	var p struct {
		Fehlt     []string
		Neu       int
		Geaendert int
		Weg       []string
	}
	if err := a.ruf(ctx, "/pflege/plan", x, &p); err != nil {
		return nil, false, err
	}
	fehlt, menge := map[string]bool{}, int64(0)
	for _, s := range p.Fehlt {
		fehlt[s] = true
	}
	gezaehlt := map[string]bool{}
	for _, e := range x.Dateien {
		if fehlt[e.Summe] && !gezaehlt[e.Summe] {
			gezaehlt[e.Summe] = true
			menge += e.Groesse
		}
	}
	if a.Ja && len(fehlt) == 0 && a.geplant {
		return fehlt, true, nil
	}
	a.geplant = true
	a.sag("\n%d neu, %d geändert, %d fallen weg. Zu übertragen: %d Dateien, %s", p.Neu, p.Geaendert, len(p.Weg), len(fehlt), mb(menge))
	for i, w := range p.Weg {
		if i == 10 {
			a.sag("  … und %d weitere", len(p.Weg)-i)
			break
		}
		a.sag("  fällt weg: %s", w)
	}
	if a.Ja {
		return fehlt, true, nil
	}
	t, err := a.frag(ctx, "Übertragen? (j/n) ")
	t = strings.ToLower(t)
	return fehlt, t == "j" || t == "ja", err
}

func mb(n int64) string { return strings.Replace(fmt.Sprintf("%.1f MB", float64(n)/1e6), ".", ",", 1) }

func (a *Auftrag) uebertrage(ctx context.Context, f *os.File, x *sammlung.Inhalt, wo map[string]sammlung.Stelle, fehlt map[string]bool) error {
	var l []sammlung.Eintrag
	var alles int64
	for _, e := range x.Dateien {
		if fehlt[e.Summe] {
			delete(fehlt, e.Summe) // gleiche Dateien nur einmal
			l = append(l, e)
			alles += e.Groesse
		}
	}
	ctx, halt := context.WithCancelCause(ctx)
	defer halt(nil)
	arbeit := make(chan sammlung.Eintrag)
	var gruppe sync.WaitGroup
	var mu sync.Mutex
	n, menge, zuletzt := 0, int64(0), time.Now()
	for range gleichzeitig {
		gruppe.Add(1)
		go func() {
			defer gruppe.Done()
			for e := range arbeit {
				err := a.sende(ctx, "/pflege/datei?summe="+e.Summe, "application/pdf", e.Groesse, func() io.Reader { return wo[e.Pfad].PDF(f) }, nil)
				if err != nil {
					halt(fmt.Errorf("%s: %w", e.Pfad, err))
					return
				}
				mu.Lock()
				n++
				menge += e.Groesse
				if time.Since(zuletzt) > 2*time.Second || n == len(l) {
					zuletzt = time.Now()
					a.sag("%d von %d Dateien, %s von %s", n, len(l), mb(menge), mb(alles))
				}
				mu.Unlock()
			}
		}()
	}
schleife:
	for _, e := range l {
		select {
		case arbeit <- e:
		case <-ctx.Done():
			break schleife
		}
	}
	close(arbeit)
	gruppe.Wait()
	return context.Cause(ctx)
}

func (a *Auftrag) ruf(ctx context.Context, weg string, d, aus any) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return a.sende(ctx, weg, "application/json", int64(len(b)), func() io.Reader { return bytes.NewReader(b) }, aus)
}

// sende schickt etwas an den Server. Ist er überlastet oder reißt die Verbindung, versucht sie es bei Übertragungen noch einmal.
// Anmeldung und Schlüssel gelten nur einmal, deshalb wird dort nichts wiederholt.
func (a *Auftrag) sende(ctx context.Context, weg, art string, laenge int64, rumpf func() io.Reader, aus any) error {
	nochmal := !strings.HasPrefix(weg, "/pflege/sch")
	for i := 1; ; i++ {
		err := a.einmal(ctx, weg, art, laenge, rumpf(), aus)
		var n absage
		if err == nil || !nochmal || i == versuche || ctx.Err() != nil || errors.As(err, &n) && n.code != 429 && n.code != 502 && n.code != 503 && n.code != 504 {
			return err
		}
		if e := pause(ctx, a.Warte*time.Duration(min(1<<(i-1), hoechstens))); e != nil {
			return e
		}
	}
}

func (a *Auftrag) einmal(ctx context.Context, weg, art string, laenge int64, rumpf io.Reader, aus any) error {
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, a.basis+weg, io.NopCloser(rumpf))
	if err != nil {
		return err
	}
	q.ContentLength = laenge
	q.Header.Set("Content-Type", art)
	if a.token != "" {
		q.Header.Set("Authorization", "Bearer "+a.token)
	}
	if laenge > 1<<20 {
		q.Header.Set("Expect", "100-continue")
	}
	r, err := a.netz.Do(q)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, sammlung.MaxAngabe))
	if err != nil {
		return err
	}
	if r.StatusCode != 200 {
		t := strings.TrimSpace(string(b))
		if t == "" || len(t) > 300 || strings.HasPrefix(t, "<") {
			t = "der Server antwortet mit " + r.Status
		}
		return absage{r.StatusCode, t}
	}
	if aus == nil {
		return nil
	}
	if json.Unmarshal(b, aus) != nil {
		return errors.New("unter dieser Adresse läuft kein Treffpunkt-Server")
	}
	return nil
}
