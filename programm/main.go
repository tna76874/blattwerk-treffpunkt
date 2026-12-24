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

// webseiten dürfen das Programm benutzen, die erste wird geöffnet. Wer Blattwerk selbst betreibt, baut mit
// -ldflags "-X main.webseiten=https://meine.seite" oder startet mit -webseite.
var webseiten = "https://s.hilberg.eu,http://localhost:5173,http://127.0.0.1:5173"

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
	seite := flag.String("webseite", webseiten, "Website, die den Server benutzen darf (mehrere mit Komma)")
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
	h := neuLokal(strings.Split(*seite, ","), *ordner, strconv.Itoa(*udp))
	einstellungen := h.seiten[0] + "/#/treffpunkt"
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
	text := fmt.Sprintf("Der Blattwerk-Treffpunkt %s läuft.\n\nLass dieses Fenster offen, solange du ihn brauchst. Schließt du es, ist der Server aus.\n\nAlles Weitere steht auf der Website:\n%s", Version, einstellungen)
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
	if !*still { // Wartet auf der Website schon jemand, geht es dort weiter. Sonst öffnet sich die Seite.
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
