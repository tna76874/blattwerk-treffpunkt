package kern

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Nein ist eine Meldung für Menschen, sie darf so auf der Website stehen.
type Nein string

func (n Nein) Error() string { return string(n) }

const (
	maxKonten   = 300
	maxPost     = 400
	maxRunden   = 60
	sitzungZeit = 12 * time.Hour
)

// Regeln legt die Leitung fest. Dienste: chat, mail, spiel, web, text, duell.
type Regeln struct {
	NurGeprueft bool            `json:"nurGeprueft"` // erst nach der Namensprüfung mitmachen
	Neue        bool            `json:"neue"`        // neue Konten erlaubt
	Dienste     map[string]bool `json:"dienste"`
}

var alleDienste = []string{"chat", "mail", "spiel", "web", "text", "duell", "internet"}

// Raum steht so in der Datenbank. Ein Ablauf von 0 heißt: läuft nicht ab.
type Raum struct {
	Id        string `json:"id"`
	Name      string `json:"name"`
	Besitzer  string `json:"besitzer"`
	Offen     bool   `json:"offen"`
	Pin       string `json:"pin"`
	PinAb     int64  `json:"pinAb"`
	Link      string `json:"link"` // Geheimnis des Einladungslinks
	LinkAb    int64  `json:"linkAb"`
	Regeln    Regeln `json:"regeln"`
	Topologie string `json:"topologie"`
}

// Konto: Der Treffpunkt kennt weder Passwort noch Inhalt. Buendel und Rettung sind im Browser verschlüsselte Schlüssel.
type Konto struct {
	Name      string `json:"name"`
	Nachweis  []byte `json:"nachweis"` // SHA-256 des Anmeldeschlüssels
	Buendel   string `json:"buendel"`
	RettNach  []byte `json:"rettNach"`
	Rettung   string `json:"rettung"`
	Pub       string `json:"pub"`
	Seit      int64  `json:"seit"`
	Zuletzt   int64  `json:"zuletzt"`
	Echt      string `json:"echt"` // geprüfter Name, von der Leitung eingetragen
	Geprueft  int64  `json:"geprueft"`
	Wie       string `json:"wie"` // zettel oder abfrage
	Bytes     int64  `json:"bytes"`
	Leitung   bool   `json:"leitung,omitempty"` // Konto der Leitung: Sie kommt über die Verwaltung herein, nicht mit Passwort
	fehler    int
	sperreBis time.Time
}

type Zettel struct {
	Code  string `json:"code"`
	Name  string `json:"name"`
	Konto string `json:"konto,omitempty"`
	Zeit  int64  `json:"zeit,omitempty"`
}

type Nachricht struct {
	Nr       int64             `json:"nr"`
	Zeit     int64             `json:"zeit"`
	Von      string            `json:"von"`
	An       string            `json:"an"`
	Dienst   string            `json:"dienst"`
	Geheim   map[string]string `json:"geheim"`
	Weg      []string          `json:"weg,omitempty"`
	Verpasst []string          `json:"verpasst,omitempty"`
}

type raum struct {
	Raum
	konten  map[string]*Konto
	da      []*sitzung // in der Reihenfolge des Kommens
	post    []*Nachricht
	nr      int64
	runden  []*Runde
	zettel  map[string]*Zettel
	abfrage map[string]string // Konto → Code der laufenden Namensprüfung
	aus     map[string]bool   // Gerät „ausgefallen“ (Netzsimulation)
	pause   bool
	fehler  []time.Time // falsche PINs
	stand   int64
	regung  chan struct{} // wird bei jeder Änderung geschlossen
}

type ticket struct {
	raum, name string // name nur bei Wiederkehr
	bis        time.Time
}

// Treff hält alle Räume.
type Treff struct {
	mu      sync.Mutex
	t       *Tresor
	raeume  map[string]*raum
	tickets map[string]ticket // Hash → Einlass nach der PIN, einmal gültig
	wieder  map[string]ticket // Hash → Sitzung nach dem Neuladen der Seite
	Jetzt   func() time.Time
	// Ausweis gibt den Fingerabdruck des Kanals an, den die Einwahl mit PIN dem Browser mitteilt (leer beim Server mit TLS).
	Ausweis func() string
	// Internet holt etwas aus dem Netz (nil: gibt es hier nicht). Gäste dürfen es nur, wenn die Leitung es einschaltet.
	Internet  func(ctx context.Context, methode, pfad, frage string, inhalt []byte) (b []byte, art string, err error)
	leitungen chan struct{} // so viele Abrufe gleichzeitig
	// MehrereRaeume: Mit PIN muss der Raumname dabei sein (Server).
	MehrereRaeume bool
}

func (t *Treff) ms() int64 { return t.Jetzt().UnixMilli() }

func Oeffne(tr *Tresor) (*Treff, error) {
	t := &Treff{t: tr, raeume: map[string]*raum{}, tickets: map[string]ticket{}, wieder: map[string]ticket{}, leitungen: make(chan struct{}, 8), Jetzt: time.Now, Ausweis: func() string { return "" }}
	err := tr.Alle("raum", func(_ string, w json.RawMessage) error {
		r := neuerRaum()
		if err := json.Unmarshal(w, &r.Raum); err != nil {
			return err
		}
		t.raeume[r.Id] = r
		if err := tr.Alle("konto|"+r.Id, func(_ string, w json.RawMessage) error {
			k := &Konto{}
			err := json.Unmarshal(w, k)
			r.konten[k.Name] = k
			return err
		}); err != nil {
			return err
		}
		if err := tr.Alle("zettel|"+r.Id, func(_ string, w json.RawMessage) error {
			z := &Zettel{}
			err := json.Unmarshal(w, z)
			r.zettel[z.Code] = z
			return err
		}); err != nil {
			return err
		}
		if err := tr.Alle("post|"+r.Id, func(_ string, w json.RawMessage) error {
			n := &Nachricht{}
			err := json.Unmarshal(w, n)
			r.post, r.nr = append(r.post, n), max(r.nr, n.Nr)
			return err
		}); err != nil {
			return err
		}
		slices.SortFunc(r.post, func(a, b *Nachricht) int { return int(a.Nr - b.Nr) })
		err := tr.Alle("runde|"+r.Id, func(_ string, w json.RawMessage) error {
			x := &Runde{}
			err := json.Unmarshal(w, x)
			r.runden = append(r.runden, x)
			return err
		})
		slices.SortFunc(r.runden, func(a, b *Runde) int { return int(a.Start - b.Start) })
		return err
	})
	return t, err
}

func neuerRaum() *raum {
	return &raum{konten: map[string]*Konto{}, zettel: map[string]*Zettel{}, abfrage: map[string]string{}, aus: map[string]bool{}, regung: make(chan struct{})}
}

func (r *raum) sichere(t *Treff) error                { return t.t.Setze("raum", r.Id, r.Raum) }
func (r *raum) sichereKonto(t *Treff, k *Konto) error { return t.t.Setze("konto|"+r.Id, k.Name, k) }

// geregt weckt alle, die auf Neues in der Verwaltung warten.
func (r *raum) geregt() {
	r.stand++
	close(r.regung)
	r.regung = make(chan struct{})
}

func (r *raum) gast(name string) *sitzung {
	for _, s := range r.da {
		if s.konto.Name == name {
			return s
		}
	}
	return nil
}

const zeichen = "ACDEFHJKLMNPQRTUVWXY34679" // ohne Verwechselbares

func wuerfle(vorrat string, n int) string {
	b := make([]byte, n)
	for i := range b {
		x, _ := rand.Int(rand.Reader, big.NewInt(int64(len(vorrat))))
		b[i] = vorrat[x.Int64()]
	}
	return string(b)
}

func neuerCode() string { s := wuerfle(zeichen, 8); return s[:4] + "-" + s[4:] }

func saubererCode(s string) string {
	s = regexp.MustCompile(`[^A-Z0-9]`).ReplaceAllString(strings.ToUpper(s), "")
	if len(s) == 8 {
		return s[:4] + "-" + s[4:]
	}
	return s
}

var nutzername = regexp.MustCompile(`^[a-zäöüß][a-zäöüß0-9-]{0,14}$`)

// Leitstelle heißt der Host in der Netzsimulation.
const Leitstelle = "treffpunkt"

// vergeben: Niemand soll sich als Leitung ausgeben. Der erste Name ist ihr eigener.
var vergeben = []string{"lehrkraft", "lehrer", "lehrerin", "leitung"}

func pruefeNutzer(n string) error {
	if slices.Contains(vergeben, n) {
		return Nein("Dieser Name ist für die Leitung reserviert")
	}
	if !nutzername.MatchString(n) || n == Leitstelle || n == "alle" {
		return Nein("Der Name braucht 1 bis 15 kleine Buchstaben, Ziffern oder Striche und vorn einen Buchstaben")
	}
	return nil
}

func sauberText(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r < 32 || r == 127 || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	}), " ")
	if r := []rune(strings.TrimSpace(s)); len(r) > n {
		return string(r[:n])
	} else {
		return string(r)
	}
}

// ---- Netzsimulation: Knoten 0 ist die Leitstelle, danach kommen die Anwesenden.

func kanten(art string, n int) (k [][2]int) {
	for i := 1; i < n; i++ {
		if art == "stern" {
			k = append(k, [2]int{0, i})
		} else {
			k = append(k, [2]int{i - 1, i})
		}
	}
	if (art == "ring" || art == "masche") && n > 2 {
		k = append(k, [2]int{n - 1, 0})
	}
	if art == "masche" && n > 3 {
		for i := range n {
			if j := (i + 2) % n; n > 4 || i < 2 {
				k = append(k, [2]int{i, j})
			}
		}
	}
	return
}

func (r *raum) knoten() []string {
	l := []string{Leitstelle}
	for _, s := range r.da {
		l = append(l, s.konto.Name)
	}
	return l
}

// weg sucht den kürzesten Weg, nil heißt: nicht erreichbar.
func (r *raum) weg(von, an string) []string {
	if r.aus[von] || r.aus[an] {
		return nil
	}
	l, nachbarn := r.knoten(), map[string][]string{}
	for _, k := range kanten(r.Topologie, len(l)) {
		if a, b := l[k[0]], l[k[1]]; !r.aus[a] && !r.aus[b] {
			nachbarn[a], nachbarn[b] = append(nachbarn[a], b), append(nachbarn[b], a)
		}
	}
	vor, reihe := map[string]string{von: von}, []string{von}
	for len(reihe) > 0 && vor[an] == "" {
		x := reihe[0]
		reihe = reihe[1:]
		for _, n := range nachbarn[x] {
			if vor[n] == "" {
				vor[n], reihe = x, append(reihe, n)
			}
		}
	}
	if vor[an] == "" {
		return nil
	}
	w := []string{an}
	for x := an; x != von; x = vor[x] {
		w = append(w, vor[x])
	}
	slices.Reverse(w)
	return w
}

type mitglied struct {
	Name    string `json:"name"`
	Adresse string `json:"adresse"`
	Aus     bool   `json:"aus,omitempty"`
	Pub     string `json:"pub,omitempty"`
	Leitung bool   `json:"leitung,omitempty"`
}

type raumstand struct {
	Raum       string      `json:"raum"`
	Leitung    string      `json:"leitung"`
	Topologie  string      `json:"topologie"`
	Pause      bool        `json:"pause"`
	Regeln     Regeln      `json:"regeln"`
	Mitglieder []mitglied  `json:"mitglieder"`
	Kanten     [][2]string `json:"kanten"`
	Alle       []mitglied  `json:"alle"` // auch wer gerade nicht da ist, für Briefe
}

func (r *raum) raumstand() raumstand {
	s := raumstand{Raum: r.Name, Leitung: Leitstelle, Topologie: r.Topologie, Pause: r.pause, Regeln: r.Regeln, Kanten: [][2]string{}, Alle: []mitglied{}}
	l := r.knoten()
	for i, n := range l {
		m := mitglied{Name: n, Adresse: fmt.Sprintf("10.20.%d.%d", i/250, i%250+1), Aus: r.aus[n]}
		if i > 0 {
			m.Pub, m.Leitung = r.konten[n].Pub, r.konten[n].Leitung
		}
		s.Mitglieder = append(s.Mitglieder, m)
	}
	for _, k := range kanten(r.Topologie, len(l)) {
		s.Kanten = append(s.Kanten, [2]string{l[k[0]], l[k[1]]})
	}
	for _, k := range r.konten {
		s.Alle = append(s.Alle, mitglied{Name: k.Name, Pub: k.Pub, Leitung: k.Leitung})
	}
	slices.SortFunc(s.Alle, func(a, b mitglied) int { return strings.Compare(a.Name, b.Name) })
	return s
}

// verteile schickt den Anwesenden den neuen Stand.
func (r *raum) verteile() {
	s := r.raumstand()
	for _, g := range r.da {
		g.melde("raum", s)
	}
	r.geregt()
}

func (t *Treff) kontoWeg(r *raum, name string) error {
	k := r.konten[name]
	if k == nil {
		return Nein("Dieses Konto gibt es nicht")
	}
	if g := r.gast(name); g != nil {
		i := slices.Index(r.da, g)
		r.da = slices.Delete(r.da, i, i+1)
		g.trenne("Dein Konto wurde gelöscht.")
	}
	delete(r.konten, name)
	delete(r.abfrage, name)
	delete(r.aus, name)
	for h, w := range t.wieder {
		if w.raum == r.Id && w.name == name {
			delete(t.wieder, h)
		}
	}
	r.post = slices.DeleteFunc(r.post, func(n *Nachricht) bool {
		if n.Von != name && n.An != name {
			if _, da := n.Geheim[name]; da {
				delete(n.Geheim, name)
				t.t.Setze("post|"+r.Id, fmt.Sprint(n.Nr), n)
			}
			return false
		}
		t.t.Weg("post|"+r.Id, fmt.Sprint(n.Nr))
		return true
	})
	for _, x := range r.runden {
		if _, da := x.Stand[name]; da {
			delete(x.Stand, name)
			t.t.Setze("runde|"+r.Id, x.Id, x)
		}
	}
	for _, z := range r.zettel {
		if z.Konto == name {
			z.Konto, z.Zeit = "", 0
			t.t.Setze("zettel|"+r.Id, z.Code, z)
		}
	}
	err := errors.Join(t.t.Weg("konto|"+r.Id, name), t.t.FachWeg("stand|"+r.Id+"|"+name))
	r.verteile()
	return err
}
