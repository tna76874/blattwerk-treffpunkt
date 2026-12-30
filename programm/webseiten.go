package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Welche Webseiten dieses Programm steuern dürfen. Blattwerk läuft an vielen Adressen, deshalb ist keine eingebaut: Meldet sich eine
// neue, fragt das Programm in seinem eigenen Fenster nach. Das kann keine Webseite anklicken. Bis zum Ja bekommt sie nur zu hören,
// dass sie warten soll. Ein Ja gilt auf Dauer (webseiten.json), ein Nein bis zum nächsten Start.

const maxFragen = 5 // so viele Neins, dann fragt das Programm bis zum nächsten Start nicht mehr

const wartet = "Das Programm kennt diese Webseite noch nicht. Bestätige sie im Fenster „Blattwerk-Treffpunkt“ auf diesem Computer"
const abgelehnt = "Diese Webseite wurde im Programm nicht erlaubt. War das ein Versehen, starte das Programm neu"

func (h *lokal) webseitendatei() string { return filepath.Join(h.ordner, "webseiten.json") }

func (h *lokal) ladeWebseiten() (l []string) {
	b, err := os.ReadFile(h.webseitendatei())
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		fmt.Println("Die erlaubten Webseiten ließen sich nicht lesen:", err)
		return nil
	}
	return slices.DeleteFunc(l, func(s string) bool { return herkunft(s) != s })
}

// herkunft macht aus einer Adresse, was der Browser als Origin schickt. Leer heißt: Das kann kein Blattwerk sein. Ohne https
// geht es nur auf dem eigenen Rechner, sonst könnte jeder im selben Netz die Seite austauschen.
func herkunft(adresse string) string {
	u, err := url.Parse(strings.TrimSpace(adresse))
	if err != nil || u.Host == "" || u.User != nil || len(u.Host) > 200 || strings.ContainsFunc(u.Host, func(r rune) bool { return r <= ' ' || r > '~' || strings.ContainsRune(`<>&"`, r) }) {
		return ""
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !hier(u.Host)) {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}

// hier: Meint host diesen Rechner? Ein fremder Name, der auf 127.0.0.1 umgebogen wurde, gilt nicht.
func hier(host string) bool {
	if n, _, err := net.SplitHostPort(host); err == nil {
		host = n
	}
	return slices.Contains([]string{"localhost", "127.0.0.1", "::1", "[::1]"}, strings.ToLower(host))
}

// erlaube gilt für Adressen, die beim Start angegeben oder beim Bauen eingetragen wurden.
func (h *lokal) erlaube(adresse string) {
	if s := herkunft(adresse); s != "" {
		h.seitenMu.Lock()
		h.seiten[s] = true
		h.seitenMu.Unlock()
	}
}

// darf beantwortet alles, was nicht von einer erlaubten Webseite kommt. false heißt: schon beantwortet.
func (h *lokal) darf(r http.ResponseWriter, q *http.Request) bool {
	von := q.Header.Get("Origin")
	if !hier(q.Host) || von == "" || herkunft(von) != von {
		sag(r, 403, "Diese Webseite darf den Server nicht benutzen")
		return false
	}
	h.seitenMu.Lock()
	ja, bekannt := h.seiten[von]
	h.seitenMu.Unlock()
	if ja {
		return kopf([]string{von}, r, q)
	}
	k := r.Header()
	k.Set("Vary", "Origin")
	k.Set("Cache-Control", "no-store")
	k.Set("X-Content-Type-Options", "nosniff")
	if q.Method == http.MethodOptions { // nur die Frage nach dem Zustand kommt durch, und die bekommt unten ihr Nein
		if q.URL.Path == "/" && q.Header.Get("Access-Control-Request-Method") == http.MethodGet {
			k.Set("Access-Control-Allow-Origin", von)
			k.Set("Access-Control-Allow-Private-Network", "true")
			r.WriteHeader(204)
			return false
		}
		sag(r, 403, wartet)
		return false
	}
	k.Set("Access-Control-Allow-Origin", von)
	k.Set("Content-Type", "text/plain; charset=utf-8")
	if bekannt {
		sag(r, 403, abgelehnt)
		return false
	}
	if q.URL.Path == "/" && q.Method == http.MethodGet { // so meldet sich Blattwerk. Alles andere fragt nicht nach.
		h.frageNachSeite(von)
	}
	sag(r, 428, wartet)
	return false
}

// frageNachSeite öffnet höchstens ein Fenster zugleich und wartet nicht auf die Antwort: Die Webseite fragt von selbst wieder.
func (h *lokal) frageNachSeite(von string) {
	h.seitenMu.Lock()
	zuViel := h.neins >= maxFragen
	h.seitenMu.Unlock()
	if zuViel || !h.fragt.TryLock() {
		return
	}
	h.seitenMu.Lock()
	_, bekannt := h.seiten[von] // die Antwort kam vielleicht gerade eben
	h.seitenMu.Unlock()
	if bekannt {
		h.fragt.Unlock()
		return
	}
	go func() {
		defer h.fragt.Unlock()
		ctx, halt := context.WithTimeout(h.lauf, 5*time.Minute)
		defer halt()
		ja, err := h.frage(ctx, "Darf diese Webseite den Treffpunkt auf diesem Computer steuern?\n\n"+von+"\n\nSag nur Ja, wenn das die Adresse deines Blattwerks ist. Sie darf dann Gruppen öffnen und löschen und den Weg ins Internet einstellen.")
		if err != nil {
			fmt.Println("Diese Webseite ist noch nicht erlaubt: " + von + "\nIst es dein Blattwerk, starte das Programm so: blattwerk-treffpunkt -webseite " + von)
		}
		if h.lauf.Err() != nil {
			return
		}
		h.seitenMu.Lock()
		defer h.seitenMu.Unlock()
		h.seiten[von] = ja && err == nil
		if !h.seiten[von] {
			h.neins++
			return
		}
		if err := h.sichereWebseite(von); err != nil {
			fmt.Println("Die Erlaubnis gilt nur bis zum Beenden, sie ließ sich nicht speichern:", err)
		}
	}()
}

func (h *lokal) sichereWebseite(von string) error {
	l := h.ladeWebseiten()
	if slices.Contains(l, von) {
		return nil
	}
	b, err := json.MarshalIndent(append(l, von), "", "  ")
	if err == nil {
		err = os.MkdirAll(h.ordner, 0o700)
	}
	if err != nil {
		return err
	}
	return os.WriteFile(h.webseitendatei(), b, 0o600)
}
