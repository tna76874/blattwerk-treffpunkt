// Blattwerk-Treffpunkt: ein Server, überall derselbe. Er bringt die Browser einer Gruppe zusammen und kennt keine Inhalte.
//
// Ohne Einstellungen läuft er auf dem eigenen Rechner für das Schulnetz, mit einem Fenster, das zeigt, dass er läuft. Mit
// TREFF_DOMAIN läuft er im Internet, und Lehrkräfte melden sich mit OIDC an (docs/SERVER.md). Alles Weitere stellt man auf der
// Website unter #/treffpunkt ein. Auf dem eigenen Rechner holt er für Blattwerk außerdem Dinge aus dem Internet.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// webseite öffnet das Programm, wenn noch keine Blattwerk-Seite auf es wartet. Diese Adresse darf es steuern, jede andere erst nach
// einem Ja im Fenster (webseiten.go). Eine Adresse ist nicht
// eingebaut: Sie kommt beim Bauen mit -ldflags "-X main.webseite=https://meine.seite" oder beim Start mit -webseite. Ohne sie
// öffnet das Programm nichts und sagt, wie es weitergeht.
var webseite = ""

// hinweis sagt, wo es weitergeht. adresse ist leer, wenn keine Seite bekannt ist.
func hinweis(seite string) (text, adresse string) {
	if seite = strings.TrimRight(strings.TrimSpace(seite), "/"); seite == "" {
		return "Alles Weitere geht im Browser: Öffne dein Blattwerk und wähle dort „Treffpunkt“ und „Treffpunkt aufmachen“.", ""
	}
	adresse = seite + "/#/treffpunkt"
	return "Alles Weitere steht auf der Website:\n" + adresse, adresse
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "gesund" { // für den Selbsttest im Container
		a, err := http.Get("http://127.0.0.1" + os.Getenv("TREFF_LAUSCHE") + "/gesund")
		if err != nil || a.StatusCode != 200 {
			os.Exit(1)
		}
		return
	}
	if domain := wert("TREFF_DOMAIN"); domain != "" {
		starteOeffentlich(domain)
		return
	}
	if os.Getenv("TREFF_LAUSCHE") != "" { // im Container ohne fertige .env nicht heimlich etwas anderes starten
		ende("Es fehlt die Einstellung TREFF_DOMAIN, siehe docs/SERVER.md")
	}
	starteLokal()
}

func starteLokal() {
	seite := flag.String("webseite", webseite, "Blattwerk-Seite, die sich beim Start öffnet")
	still := flag.Bool("still", false, "die Website nicht von selbst öffnen")
	anschluss := flag.Int("port", 8765, "Port auf diesem Rechner (die Website erwartet 8765)")
	udp := flag.Int("udp", 8766, "UDP-Port im Schulnetz, über den die Klasse kommt")
	ordner := flag.String("ordner", "", "Ordner für Einstellungen")
	flag.Parse()
	if *ordner == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			d = "."
		}
		*ordner = filepath.Join(d, "blattwerk-treffpunkt")
	}
	port := strconv.Itoa(*anschluss)
	h := neuLokal(*ordner, strconv.Itoa(*udp))
	h.erlaube(*seite)
	weiter, einstellungen := hinweis(*seite)
	konsole := inKonsole()
	l, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		melde("Der Blattwerk-Treffpunkt läuft wahrscheinlich schon in einem anderen Fenster (Port " + port + " ist belegt).")
		os.Exit(1)
	}
	if !konsole && !*still && !hatDialog() {
		l.Close() // das Terminalfenster startet das Programm selbst
		if imTerminal() {
			return
		}
		if l, err = net.Listen("tcp", "127.0.0.1:"+port); err != nil {
			os.Exit(1)
		}
	}
	h.starteWieder()
	text := fmt.Sprintf("Der Blattwerk-Treffpunkt %s läuft.\n\nLass dieses Fenster offen, solange du ihn brauchst. Schließt du es, ist der Server aus.\n\n%s", Version, weiter)
	if konsole {
		setzeTitel(titel + " läuft")
		fmt.Printf("%s\n\n%s: dieses Fenster schließen oder Strg+C drücken.\n", text, knopf)
	} else if !*still {
		go func() {
			if zeige(h.lauf, dialoge(text, knopf)) == nil {
				h.beende()
			}
		}()
	}
	if !*still && einstellungen != "" { // Wartet auf der Website schon jemand, geht es dort weiter. Sonst öffnet sich die Seite.
		time.AfterFunc(5*time.Second, func() {
			if !h.besucht.Load() && h.lauf.Err() == nil {
				oeffne(einstellungen)
			}
		})
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	fertig := make(chan struct{})
	go func() {
		<-h.lauf.Done()
		h.schliesse()
		time.Sleep(400 * time.Millisecond) // die Antwort an die Website noch ausliefern, das Dialogfenster schließen
		srv.Close()
		close(fertig)
	}()
	if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		melde(err.Error())
		os.Exit(1)
	}
	<-fertig
}

func oeffne(adresse string) {
	switch runtime.GOOS {
	case "windows":
		exec.Command("rundll32", "url.dll,FileProtocolHandler", adresse).Start()
	default:
		exec.Command("xdg-open", adresse).Start()
	}
}
