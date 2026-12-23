package internet

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// dienst beschreibt, was der Treffpunkt für eine Aufgabe durchlässt. Adresse: http://localhost:8765/NAME/rechner/pfad
// Ein neuer Dienst ist ein weiterer Eintrag in dienste. Er soll so eng wie möglich sein; für alle gilt außerdem:
// nur die eigene Website, nur https, nur öffentliche Rechnernamen, keine Anmeldedaten, begrenzte Größe.
type dienst struct {
	erlaubt   func(methode string, u *url.URL) bool
	verboten  string   // Meldung, wenn erlaubt nein sagt
	absender  string   // User-Agent
	sendet    string   // Content-Type bei POST
	antworten []string // erwartete Arten der Antwort
	falsch    string   // Meldung bei anderer Antwort
}

var dienste = map[string]dienst{
	"git": {
		erlaubt: func(m string, u *url.URL) bool {
			return m == http.MethodGet && strings.HasSuffix(u.Path, "/info/refs") && u.RawQuery == "service=git-upload-pack" ||
				m == http.MethodPost && strings.HasSuffix(u.Path, "/git-upload-pack") && u.RawQuery == ""
		},
		verboten:  "Hier geht nur git clone, fetch und pull, das ist nicht erlaubt",
		absender:  "git/2.40 blattwerk",
		sendet:    "application/x-git-upload-pack-request",
		antworten: []string{"application/x-git-upload-pack-advertisement", "application/x-git-upload-pack-result"},
		falsch:    "Das ist kein Git-Server, oder der Schulfilter hat die Seite gesperrt",
	},
}

var (
	rechner = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	intern  = regexp.MustCompile(`(^|\.)(localhost|local|internal|intranet|lan|home|corp|arpa|test|invalid|onion)$`)
)

// pruefe gilt für jedes Ziel, auch nach einer Umleitung.
func pruefe(d dienst, methode, adresse string) (*url.URL, error) {
	u, err := url.Parse(adresse)
	if err != nil || u.Scheme != "https" || u.User != nil || strings.Contains(u.Host, ":") {
		return nil, Nein{400, "Nur https ohne Anmeldung und ohne eigenen Port"}
	}
	u.Host = strings.ToLower(u.Host)
	if len(u.Host) > 253 || !rechner.MatchString(u.Host) || intern.MatchString(u.Host) {
		return nil, Nein{403, "Dieser Rechnername ist nicht erlaubt"}
	}
	if !d.erlaubt(methode, u) {
		return nil, Nein{403, d.verboten}
	}
	return u, nil
}
