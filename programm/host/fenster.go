package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// Das Fenster zeigt, dass der Treffpunkt läuft. Fenster zu heißt Treffpunkt zu.
// Windows öffnet beim Doppelklick von selbst ein Konsolenfenster, der Mac sein Terminal. Unter Linux gibt es ohne
// Terminal gar nichts zu sehen, deshalb zeigt das Programm dort ein kleines Dialogfenster oder öffnet ein Terminal.

const titel, knopf = "Blattwerk-Treffpunkt", "Treffpunkt beenden"

// inKonsole: Gibt es schon ein Fenster, in dem man die Ausgabe sieht?
func inKonsole() bool {
	if runtime.GOOS == "windows" {
		return true
	}
	f, err := os.Open("/dev/tty")
	if err == nil {
		f.Close()
	}
	return err == nil
}

// dialoge nennt die Programme, mit denen sich ein Fenster zeigen lässt, das erste vorhandene zählt.
func dialoge(system, text, k string) [][]string {
	if system == "darwin" {
		return [][]string{{"osascript", "-e", "on run a", "-e", "display dialog (item 1 of a) with title (item 2 of a) buttons {item 3 of a} default button 1", "-e", "end run", text, titel, k}}
	}
	ok := text + "\n\nEin Klick auf „OK“ heißt: " + k + "."
	return [][]string{
		{"zenity", "--info", "--no-markup", "--width=440", "--title=" + titel, "--text=" + text, "--ok-label=" + k},
		{"yad", "--no-markup", "--width=440", "--title=" + titel, "--text=" + text, "--button=" + k + ":0"},
		{"kdialog", "--title", titel, "--msgbox", ok},
		{"xmessage", "-center", "-buttons", k, text},
	}
}

func terminals(selbst string) [][]string {
	return [][]string{{"ptyxis", "--new-window", "--", selbst}, {"kgx", "-e", selbst}, {"gnome-terminal", "--", selbst}, {"konsole", "-e", selbst}, {"xfce4-terminal", "-x", selbst}, {"mate-terminal", "-x", selbst}, {"x-terminal-emulator", "-e", selbst}, {"xterm", "-e", selbst}}
}

var errKeinFenster = errors.New("kein Fenster möglich")

// zeige öffnet einen Dialog und kehrt zurück, sobald er geschlossen ist. Ein Programm, das sofort scheitert, zählt nicht.
func zeige(ctx context.Context, liste [][]string) error {
	for _, d := range liste {
		if _, err := exec.LookPath(d[0]); err != nil {
			continue
		}
		start := time.Now()
		if err := exec.CommandContext(ctx, d[0], d[1:]...).Run(); err == nil || time.Since(start) > 1500*time.Millisecond || ctx.Err() != nil {
			return nil
		}
	}
	return errKeinFenster
}

// imTerminal startet das Programm noch einmal in einem Terminalfenster.
func imTerminal() bool {
	selbst, err := os.Executable()
	if err != nil || runtime.GOOS != "linux" {
		return false
	}
	for _, t := range terminals(selbst) {
		if _, err := exec.LookPath(t[0]); err == nil && exec.Command(t[0], t[1:]...).Start() == nil {
			return true
		}
	}
	return false
}

func hatDialog() bool {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" && runtime.GOOS == "linux" {
		return false
	}
	for _, d := range dialoge(runtime.GOOS, "", "") {
		if _, err := exec.LookPath(d[0]); err == nil {
			return true
		}
	}
	return false
}

// melde sagt etwas, auch wenn kein Konsolenfenster offen ist, und wartet auf das Schließen.
func melde(t string) {
	fmt.Println("\n" + t)
	if inKonsole() || zeige(context.Background(), dialoge(runtime.GOOS, t, "Schließen")) != nil {
		fmt.Println("\nWeiter mit Enter.")
		fmt.Scanln()
	}
}
