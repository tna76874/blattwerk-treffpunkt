// Blattwerk-Treffpunkt als Server im Internet. Räume, Konten und Verschlüsselung sind dieselben wie beim Programm für den
// eigenen Rechner (Paket kern). Eingestellt wird er über Umgebungsvariablen, siehe docs/SERVER.md.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/oauth2"

	"github.com/tna76874/blattwerk-treffpunkt/internet"
	"github.com/tna76874/blattwerk-treffpunkt/kern"
	"github.com/tna76874/blattwerk-treffpunkt/web"
)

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

func main() {
	if len(os.Args) > 1 && os.Args[1] == "gesund" { // für den Selbsttest im Container
		a, err := http.Get("http://127.0.0.1" + os.Getenv("TREFF_LAUSCHE") + "/gesund")
		if err != nil || a.StatusCode != 200 {
			os.Exit(1)
		}
		return
	}
	brauche := func(n string) string {
		w := wert(n)
		if w == "" {
			ende("Es fehlt die Einstellung " + n + ", siehe docs/SERVER.md")
		}
		return w
	}
	domain, seiten, wer := brauche("TREFF_DOMAIN"), liste(brauche("TREFF_WEBSEITEN")), liste(brauche("TREFF_LEITUNG"))
	schluessel, aussteller := brauche("TREFF_SCHLUESSEL"), brauche("TREFF_OIDC_AUSSTELLER")
	if len(schluessel) < 32 {
		ende("TREFF_SCHLUESSEL braucht mindestens 32 Zeichen, zum Beispiel aus: openssl rand -base64 33")
	}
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
	tresor, err := kern.OeffneTresor(filepath.Join(ordner, "treffpunkt.db"), schluessel)
	if err != nil {
		ende(err)
	}
	treff, err := kern.Oeffne(tresor)
	if err != nil {
		ende(err)
	}
	if wert("TREFF_INTERNET") == "ja" {
		treff.Internet = web.Internet(internet.Neu(""))
	}
	s := neuerServer(treff, seiten, wer)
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
		treff.Ende()
		time.Sleep(500 * time.Millisecond)
		srv.Close()
		tresor.Schliesse()
		close(fertig)
	}()
	if lausche := os.Getenv("TREFF_LAUSCHE"); lausche != "" { // hinter einem Reverse-Proxy, der TLS macht
		s.proxy, srv.Addr = true, lausche
		fmt.Println("Treffpunkt", web.Version, "lauscht auf", lausche, "für", domain)
		err = srv.ListenAndServe()
	} else { // ohne Reverse-Proxy: Zertifikat von Let's Encrypt
		m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(domain), Cache: autocert.DirCache(filepath.Join(ordner, "zertifikate"))}
		go http.ListenAndServe(":80", m.HTTPHandler(nil))
		srv.Addr, srv.TLSConfig = ":443", m.TLSConfig()
		fmt.Println("Treffpunkt", web.Version, "läuft unter https://"+domain)
		err = srv.ListenAndServeTLS("", "")
	}
	if ctx.Err() == nil {
		ende(err)
	}
	<-fertig
}
