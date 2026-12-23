// Blattwerk-Treffpunkt, das Programm für den eigenen Rechner. Es kann zweierlei:
// Es holt für Blattwerk Dinge aus dem Internet, auch durch einen Schul-Proxy, und es macht im Schulnetz einen Treffpunkt
// auf, zu dem sich andere nur mit dem Browser verbinden. Man startet es nur, ein Fenster zeigt, dass es läuft.
// Alle Einstellungen stehen auf der Website unter #/treffpunkt.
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

	"github.com/tna76874/blattwerk-treffpunkt/web"
)

// webseiten dürfen das Programm benutzen, die erste wird geöffnet. Wer Blattwerk selbst betreibt, baut mit
// -ldflags "-X main.webseiten=https://meine.seite" oder startet mit -webseite.
var webseiten = "https://s.hilberg.eu,http://localhost:5173,http://127.0.0.1:5173"

func main() {
	seite := flag.String("webseite", webseiten, "Website, die den Treffpunkt benutzen darf (mehrere mit Komma)")
	still := flag.Bool("still", false, "die Website nicht von selbst öffnen")
	anschluss := flag.Int("port", 8765, "Port auf diesem Rechner (die Website erwartet 8765)")
	udp := flag.Int("udp", 8766, "UDP-Port im Schulnetz, über den die Gäste kommen")
	ordner := flag.String("ordner", "", "Ordner für Datenbank und Einstellungen")
	flag.Parse()
	if *ordner == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			d = "."
		}
		*ordner = filepath.Join(d, "blattwerk-treffpunkt")
	}
	port := strconv.Itoa(*anschluss)
	h := neuerHost(strings.Split(*seite, ","), *ordner, strconv.Itoa(*udp))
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
	text := fmt.Sprintf("Der Blattwerk-Treffpunkt %s läuft.\n\nLass dieses Fenster offen, solange du ihn brauchst. Schließt du es, ist der Treffpunkt aus.\n\nAlles Weitere steht auf der Website:\n%s", web.Version, einstellungen)
	if konsole {
		setzeTitel(titel + " läuft")
		fmt.Printf("%s\n\n%s: dieses Fenster schließen oder Strg+C drücken.\n", text, knopf)
	} else if !*still {
		go func() {
			if zeige(h.lauf, dialoge(runtime.GOOS, text, knopf)) == nil {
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
	case "darwin":
		exec.Command("open", adresse).Start()
	default:
		exec.Command("xdg-open", adresse).Start()
	}
}
