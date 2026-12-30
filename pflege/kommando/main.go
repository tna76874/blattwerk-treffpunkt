// blattwerk-pflege überträgt eine neue material.json auf den Treffpunkt-Server im Internet, siehe docs/SERVER.md.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"

	"github.com/tna76874/blattwerk-treffpunkt/pflege"
)

func main() {
	ja := flag.Bool("ja", false, "nicht nachfragen, bevor übertragen wird")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "blattwerk-pflege [-ja] SERVER [material.json]\n\nÜberträgt die Materialsammlung auf den Treffpunkt-Server, aber nur, was dort fehlt.\nOhne Pfad nimmt es die material.json aus diesem Projekt (blattwerk-inhalt).\nBeispiel: blattwerk-pflege treff.example.org")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 2 {
		flag.Usage()
		os.Exit(2)
	}
	ctx, halt := signal.NotifyContext(context.Background(), os.Interrupt)
	defer halt()
	context.AfterFunc(ctx, halt) // ein zweites Strg+C beendet sofort
	ein := bufio.NewReader(os.Stdin)
	frag := func(i int, was string) string {
		if t := flag.Arg(i); t != "" {
			return t
		}
		fmt.Print(was + ": ")
		t, _ := ein.ReadString('\n')
		return strings.Trim(strings.TrimSpace(t), `"'`)
	}
	server, datei := frag(0, "Adresse des Servers"), flag.Arg(1)
	if hier, err := os.Getwd(); datei == "" && err == nil {
		datei = pflege.Finde(hier)
	}
	if datei == "" {
		datei = frag(1, "Pfad zur material.json")
	}
	a := pflege.Auftrag{Server: server, Datei: datei, Ja: *ja, Ein: ein, Aus: os.Stdout, Oeffne: oeffne}
	err := a.Los(ctx)
	if ctx.Err() != nil {
		err = fmt.Errorf("abgebrochen")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "\n"+err.Error())
	}
	if runtime.GOOS == "windows" && flag.NArg() < 2 { // per Doppelklick gestartet: Das Fenster soll nicht gleich zugehen
		fmt.Print("\nWeiter mit Enter ")
		ein.ReadString('\n')
	}
	if err != nil {
		os.Exit(1)
	}
}

func oeffne(adresse string) {
	c := exec.Command("xdg-open", adresse)
	if runtime.GOOS == "windows" {
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", adresse)
	}
	c.Start()
}
