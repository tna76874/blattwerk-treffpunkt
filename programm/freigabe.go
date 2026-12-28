package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/gruppen"
	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

// Auf dem eigenen Rechner gibt die Lehrkraft Luanti-Server selbst frei, auch solche im eigenen Netz. Weil jede Webseite Port 8765
// ansprechen darf, genügt ein Aufruf nicht: Das Programm fragt in einem eigenen Fenster nach, das keine Webseite bedienen kann.

func (h *lokal) freigabedatei() string { return filepath.Join(h.ordner, "luanti.json") }

func (h *lokal) ladeZiele() (l []luanti.Ziel) {
	b, err := os.ReadFile(h.freigabedatei())
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Println("Die freigegebenen Luanti-Server ließen sich nicht lesen:", err)
		return nil
	}
	return slices.DeleteFunc(l, func(z luanti.Ziel) bool { _, err := luanti.Adresse(z.Adresse); return err != nil })
}

func (h *lokal) setzeZiele(l []luanti.Ziel) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err == nil {
		err = os.MkdirAll(h.ordner, 0o700)
	}
	if err == nil {
		err = os.WriteFile(h.freigabedatei(), b, 0o600)
	}
	if err != nil {
		return err
	}
	h.luanti.Setze(l)
	h.mu.Lock()
	g := h.gruppen
	h.mu.Unlock()
	if g != nil {
		g.PruefeSpiele()
	}
	return nil
}

// freigaben bedient /luanti/liste, /luanti/frei und /luanti/weg. Adressen gibt es nicht zurück, jede Webseite könnte sie sonst lesen.
func (h *lokal) freigaben(r http.ResponseWriter, q *http.Request) {
	var x struct{ Id, Name, Adresse string }
	if json.NewDecoder(http.MaxBytesReader(r, q.Body, 2000)).Decode(&x) != nil {
		sag(r, 400, "Das habe ich nicht verstanden")
		return
	}
	var err error
	switch q.URL.Path {
	case "/luanti/liste":
	case "/luanti/frei":
		err = h.gibFrei(q.Context(), x.Name, x.Adresse)
	case "/luanti/weg":
		err = h.setzeZiele(slices.DeleteFunc(h.luanti.Ziele(), func(z luanti.Ziel) bool { return z.Id == x.Id }))
	default:
		sag(r, 404, "Das gibt es hier nicht")
		return
	}
	if err != nil {
		fehler(r, err)
		return
	}
	type ziel struct {
		Id   string `json:"id"`
		Name string `json:"name"`
	}
	l := []ziel{}
	for _, z := range h.luanti.Ziele() {
		l = append(l, ziel{z.Id, z.Name})
	}
	gib(r, l)
}

func (h *lokal) gibFrei(ctx context.Context, name, adresse string) error {
	a, err := luanti.Adresse(adresse)
	if err != nil {
		return gruppen.Nein(err.Error())
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`<>&"`, r) || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return -1
		}
		return r
	}, name))
	if name == "" {
		name = "Luanti-Server"
	}
	if len([]rune(name)) > 60 {
		return gruppen.Nein("Der Name ist zu lang")
	}
	if len(h.luanti.Ziele()) >= luanti.MaxZiele {
		return gruppen.Nein("Das sind zu viele Luanti-Server. Entferne zuerst einen")
	}
	if !h.fragt.TryLock() {
		return gruppen.Nein("Das Programm fragt gerade schon etwas. Beantworte zuerst sein Fenster")
	}
	defer h.fragt.Unlock()
	ctx, halt := context.WithTimeout(ctx, 2*time.Minute)
	defer halt()
	ja, err := h.frage(ctx, "Darf die Klasse über diesen Treffpunkt auf diesen Luanti-Server?\n\nName: "+name+"\nAdresse: "+a+"\n\nSag nur Ja, wenn du das gerade selbst eingegeben hast.")
	if err != nil {
		return gruppen.Nein("Das Programm kann hier kein Fenster zum Nachfragen öffnen. Starte es in einem Terminal, dann fragt es dort")
	}
	if !ja {
		return gruppen.Nein("Der Luanti-Server wurde im Fenster des Programms nicht freigegeben")
	}
	l := slices.DeleteFunc(h.luanti.Ziele(), func(z luanti.Ziel) bool { return z.Adresse == a })
	return h.setzeZiele(append(l, luanti.Ziel{Id: strings.ToLower(rand.Text()[:10]), Name: name, Adresse: a, Intern: true}))
}

func fragen(text string) [][]string {
	return [][]string{
		{"zenity", "--question", "--no-markup", "--width=440", "--title=" + titel, "--text=" + text, "--ok-label=Ja, freigeben", "--cancel-label=Nein"},
		{"yad", "--no-markup", "--width=440", "--title=" + titel, "--text=" + text, "--button=Nein:1", "--button=Ja, freigeben:0"},
		{"kdialog", "--title", titel, "--yesno", text},
		{"xmessage", "-center", "-buttons", "Nein:1,Ja:0", text},
	}
}

// frageNach zeigt eine Ja-Nein-Frage in einem eigenen Fenster, zur Not im Terminal. Ohne Antwort heißt es Nein.
func frageNach(ctx context.Context, text string) (bool, error) {
	if runtime.GOOS == "windows" {
		return frageWindows(text)
	}
	if hatDialog() {
		for _, d := range fragen(text) {
			if _, err := exec.LookPath(d[0]); err != nil {
				continue
			}
			var e *exec.ExitError
			if err := exec.CommandContext(ctx, d[0], d[1:]...).Run(); err == nil {
				return true, nil
			} else if errors.As(err, &e) {
				return false, nil
			}
		}
	}
	if !inKonsole() {
		return false, errKeinFenster
	}
	fmt.Print("\n" + text + "\n\nja oder nein: ")
	antwort := make(chan string, 1)
	go func() { z, _ := bufio.NewReader(os.Stdin).ReadString('\n'); antwort <- z }()
	select {
	case z := <-antwort:
		return strings.EqualFold(strings.TrimSpace(z), "ja"), nil
	case <-ctx.Done():
		return false, nil
	}
}
