package kern

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Verwaltung: Was die Leitung auf der Website einstellt. Host und Server benutzen dieselben Aufträge, nur die Anmeldung
// ist verschieden. besitzer trennt auf dem Server die Lehrkräfte voneinander, beim Host ist er leer.

func gleich(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

type auftrag struct {
	Raum      string   `json:"raum"` // Id
	Name      string   `json:"name"`
	Minuten   int      `json:"minuten"` // 0: läuft nicht ab
	An        bool     `json:"an"`
	Regeln    *Regeln  `json:"regeln"`
	Topologie string   `json:"topologie"`
	Namen     []string `json:"namen"`
	Echt      string   `json:"echt"`
	Runde     Runde    `json:"runde"`
	Code      string   `json:"code"`
	Ab        int64    `json:"ab"`
	Pub       string   `json:"pub"`
	Buendel   string   `json:"buendel"`
}

type nutzer struct {
	Name     string `json:"name"`
	Echt     string `json:"echt"`
	Geprueft int64  `json:"geprueft"`
	Wie      string `json:"wie"`
	Da       bool   `json:"da"`
	Seit     int64  `json:"seit"`
	Wo       string `json:"wo"`
	Woher    string `json:"woher"`
	Abfrage  string `json:"abfrage"` // Code, den die Person eingeben soll
	Zuletzt  int64  `json:"zuletzt"`
	Bytes    int64  `json:"bytes"`
	Aus      bool   `json:"aus"`
	Leitung  bool   `json:"leitung"`
}

// RaumSicht ist alles, was die Leitung über einen Raum erfährt. Inhalte sind nicht dabei, die kennt der Treffpunkt nicht.
type RaumSicht struct {
	Raum
	Stand        int64    `json:"stand"`
	Pause        bool     `json:"pause"`
	Nutzer       []nutzer `json:"nutzer"`
	Zettel       []Zettel `json:"zettel"`
	Runden       []*Runde `json:"runden"`
	Zeit         int64    `json:"zeit"`
	KannInternet bool     `json:"kannInternet"`
}

func (t *Treff) sicht(r *raum) RaumSicht {
	s := RaumSicht{Raum: r.Raum, Stand: r.stand, Pause: r.pause, Nutzer: []nutzer{}, Zettel: []Zettel{}, Runden: []*Runde{}, Zeit: t.ms(), KannInternet: t.Internet != nil}
	for _, k := range r.konten {
		n := nutzer{Name: k.Name, Echt: k.Echt, Geprueft: k.Geprueft, Wie: k.Wie, Zuletzt: k.Zuletzt, Bytes: k.Bytes, Abfrage: r.abfrage[k.Name], Aus: r.aus[k.Name], Leitung: k.Leitung}
		if g := r.gast(k.Name); g != nil {
			n.Da, n.Seit, n.Wo, n.Woher = true, g.seit, g.wo, g.k.Woher()
		}
		s.Nutzer = append(s.Nutzer, n)
	}
	slices.SortFunc(s.Nutzer, func(a, b nutzer) int { return strings.Compare(a.Name, b.Name) })
	for _, z := range r.zettel {
		s.Zettel = append(s.Zettel, *z)
	}
	slices.SortFunc(s.Zettel, func(a, b Zettel) int { return strings.Compare(a.Name+a.Code, b.Name+b.Code) })
	for _, x := range r.runden {
		s.Runden = append(s.Runden, x.kopie())
	}
	return s
}

func (t *Treff) ablauf(minuten int) (int64, error) {
	if minuten < 0 || minuten > 60*24*400 {
		return 0, Nein("Dieser Ablauf geht nicht")
	}
	if minuten == 0 {
		return 0, nil
	}
	return t.ms() + int64(minuten)*60_000, nil
}

// Warte kehrt zurück, sobald sich im Raum seit Stand ab etwas geändert hat, spätestens nach 25 Sekunden.
func (t *Treff) Warte(ctx context.Context, besitzer, id string, ab int64) (any, error) {
	frist := time.After(25 * time.Second)
	for {
		t.mu.Lock()
		r := t.raeume[id]
		if r == nil || r.Besitzer != besitzer {
			t.mu.Unlock()
			return nil, Nein("Diesen Raum gibt es nicht")
		}
		if r.stand != ab {
			defer t.mu.Unlock()
			return t.sicht(r), nil
		}
		c := r.regung
		t.mu.Unlock()
		select {
		case <-c:
			time.Sleep(150 * time.Millisecond) // mehrere Änderungen zusammenfassen
		case <-frist:
			t.mu.Lock()
			defer t.mu.Unlock()
			return t.sicht(r), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (t *Treff) Verwalte(besitzer, was string, d json.RawMessage) (any, error) {
	var a auftrag
	if len(d) > 0 && json.Unmarshal(d, &a) != nil {
		return nil, Nein("Das habe ich nicht verstanden")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch was {
	case "raeume":
		l := []RaumSicht{}
		for _, r := range t.raeume {
			if r.Besitzer == besitzer {
				l = append(l, t.sicht(r))
			}
		}
		slices.SortFunc(l, func(a, b RaumSicht) int { return strings.Compare(a.Name, b.Name) })
		return l, nil
	case "raum.neu":
		return t.neuerRaum(besitzer, a.Name)
	}
	r := t.raeume[a.Raum]
	if r == nil || r.Besitzer != besitzer {
		return nil, Nein("Diesen Raum gibt es nicht")
	}
	if was == "dabei" {
		return t.dabei(r, a)
	}
	if err := t.tu(r, was, a); err != nil {
		return nil, err
	}
	if t.raeume[r.Id] == nil {
		return nil, nil
	}
	r.geregt()
	return t.sicht(r), r.sichere(t)
}

func (t *Treff) neuerRaum(besitzer, name string) (any, error) {
	name = sauberText(name, 30)
	if name == "" || strings.ContainsAny(name, "/#?") {
		return nil, Nein("Gib dem Raum einen Namen, zum Beispiel 7b")
	}
	zahl := 0
	for _, r := range t.raeume {
		if gleich(r.Name, name) {
			return nil, Nein("Einen Raum mit diesem Namen gibt es schon")
		}
		if r.Besitzer == besitzer {
			zahl++
		}
	}
	if zahl >= 30 {
		return nil, Nein("Mehr als 30 Räume gehen nicht")
	}
	r := neuerRaum()
	r.Raum = Raum{Id: wuerfle(zeichen, 16), Name: name, Besitzer: besitzer, Topologie: "stern", Regeln: Regeln{Neue: true, Dienste: map[string]bool{}}}
	for _, n := range alleDienste {
		r.Regeln.Dienste[n] = n != "internet"
	}
	t.raeume[r.Id] = r
	return t.sicht(r), r.sichere(t)
}

// dabei macht die Leitung zum Mitglied ihres Raums, damit man mit ihr schreiben kann. Ohne pub kommt nur das hinterlegte
// Schlüsselbündel zurück, mit pub ein Schein, mit dem der Browser wie nach dem Neuladen der Seite hereinkommt.
func (t *Treff) dabei(r *raum, a auftrag) (any, error) {
	var k *Konto
	for _, x := range r.konten {
		if x.Leitung {
			k = x
		}
	}
	if a.Pub == "" {
		if k == nil {
			return map[string]string{"buendel": ""}, nil
		}
		return map[string]string{"buendel": k.Buendel}, nil
	}
	if !r.Offen {
		return nil, Nein("Der Raum ist geschlossen")
	}
	if len(a.Pub) > 200 || len(a.Buendel) < 40 || len(a.Buendel) > 4000 {
		return nil, Nein("Unbrauchbare Schlüssel")
	}
	if k == nil {
		name := vergeben[0]
		for i := 2; r.konten[name] != nil; i++ { // aus der Zeit, als der Name noch frei war
			name = fmt.Sprintf("%s-%d", vergeben[0], i)
		}
		k = &Konto{Name: name, Leitung: true, Seit: t.ms(), Geprueft: t.ms(), Wie: "leitung"}
		r.konten[name] = k
	}
	k.Pub, k.Buendel = a.Pub, a.Buendel
	schein := hex.EncodeToString(zufall(24))
	t.wieder[hash(schein)] = ticket{r.Id, k.Name, t.Jetzt().Add(time.Minute)}
	return map[string]string{"schein": schein, "name": k.Name}, r.sichereKonto(t, k)
}

func (r *raum) leere(grund string) {
	for _, g := range slices.Clone(r.da) {
		g.trenne(grund)
	}
}

func (t *Treff) tu(r *raum, was string, a auftrag) error {
	nutzer := func() (*Konto, error) {
		if k := r.konten[a.Name]; k != nil && k.Leitung {
			return nil, Nein("Das ist dein eigenes Konto")
		} else if k != nil {
			return k, nil
		}
		return nil, Nein("Dieses Konto gibt es nicht")
	}
	frage := func(k *Konto) {
		if g := r.gast(k.Name); g != nil && !k.Leitung {
			r.abfrage[k.Name] = wuerfle("0123456789", 4)
			k.Geprueft, k.Wie = 0, ""
			r.sichereKonto(t, k)
			g.melde("pruef", nil)
		}
	}
	switch was {
	case "raum.offen":
		if r.Offen = a.An; !a.An {
			r.leere("Der Raum ist jetzt geschlossen.")
		}
	case "raum.weg":
		r.Offen = false
		r.leere("Der Raum wurde gelöscht.")
		for n := range r.konten {
			t.t.FachWeg("stand|" + r.Id + "|" + n)
		}
		for _, f := range []string{"konto", "zettel", "post", "runde"} {
			t.t.FachWeg(f + "|" + r.Id)
		}
		r.konten, r.da = map[string]*Konto{}, nil
		delete(t.raeume, r.Id)
		return t.t.Weg("raum", r.Id)
	case "pin.neu", "link.neu":
		ab, err := t.ablauf(a.Minuten)
		if err != nil {
			return err
		}
		if was == "pin.neu" && t.MehrereRaeume && (a.Minuten == 0 || a.Minuten > 60*24) {
			return Nein("Auf einem Server gilt eine PIN höchstens einen Tag. Nimm für länger den Einladungslink")
		}
		if was == "pin.neu" {
			r.Pin, r.PinAb, r.fehler = wuerfle("0123456789", 6), ab, nil
		} else {
			r.Link, r.LinkAb = base64.RawURLEncoding.EncodeToString(zufall(18)), ab
		}
	case "pin.weg":
		r.Pin, r.PinAb = "", 0
	case "link.weg":
		r.Link, r.LinkAb = "", 0
	case "regeln":
		if a.Regeln == nil || a.Regeln.Dienste == nil {
			return Nein("Das habe ich nicht verstanden")
		}
		n := Regeln{NurGeprueft: a.Regeln.NurGeprueft, Neue: a.Regeln.Neue, Dienste: map[string]bool{}}
		for _, d := range alleDienste {
			n.Dienste[d] = a.Regeln.Dienste[d]
		}
		r.Regeln = n
		r.verteile()
	case "topologie":
		if !slices.Contains([]string{"stern", "ring", "linie", "masche"}, a.Topologie) {
			return Nein("Diesen Aufbau gibt es nicht")
		}
		r.Topologie = a.Topologie
		r.verteile()
	case "pause":
		r.pause = a.An
		r.verteile()
	case "ausfall":
		if a.Name != Leitstelle && r.gast(a.Name) == nil {
			return Nein("Dieses Gerät ist gerade nicht da")
		}
		if delete(r.aus, a.Name); a.An {
			r.aus[a.Name] = true
		}
		r.verteile()
	case "nutzer.weg":
		if _, err := nutzer(); err != nil {
			return err
		}
		return t.kontoWeg(r, a.Name)
	case "nutzer.trenne":
		if _, err := nutzer(); err != nil {
			return err
		}
		if g := r.gast(a.Name); g != nil {
			for h, w := range t.wieder {
				if w.raum == r.Id && w.name == a.Name {
					delete(t.wieder, h)
				}
			}
			g.trenne("Die Leitung hat dich abgemeldet.")
		}
	case "nutzer.echt":
		k, err := nutzer()
		if err != nil {
			return err
		}
		k.Echt = sauberText(a.Echt, 60)
		return r.sichereKonto(t, k)
	case "pruefe":
		k, err := nutzer()
		if err != nil {
			return err
		}
		if r.gast(k.Name) == nil {
			return Nein("Diese Person ist gerade nicht da")
		}
		frage(k)
	case "pruefe.alle":
		for _, g := range slices.Clone(r.da) {
			frage(g.konto)
		}
	case "zettel.neu":
		neu := []string{}
		for _, n := range a.Namen {
			if n = sauberText(n, 60); n != "" {
				neu = append(neu, n)
			}
		}
		if len(neu) == 0 || len(neu)+len(r.zettel) > 400 {
			return Nein("Gib mindestens einen Namen ein, mehr als 400 Zettel gehen nicht")
		}
		for _, n := range neu {
			z := &Zettel{Code: neuerCode(), Name: n}
			r.zettel[z.Code] = z
			if err := t.t.Setze("zettel|"+r.Id, z.Code, z); err != nil {
				return err
			}
		}
	case "zettel.weg":
		for c := range r.zettel {
			if a.Code == "" || a.Code == c {
				delete(r.zettel, c)
				t.t.Weg("zettel|"+r.Id, c)
			}
		}
	case "runde.neu":
		if a.Runde.Art != "battle" && a.Runde.Art != "live" {
			return Nein("Diese Art Runde gibt es nicht")
		}
		_, err := t.neueRunde(r, Runde{Art: a.Runde.Art, Titel: a.Runde.Titel, Themen: a.Runde.Themen, Stufe: a.Runde.Stufe, Anzahl: a.Runde.Anzahl, Teams: a.Runde.Teams}, a.Minuten)
		return err
	case "runde.ende", "runde.weg":
		i := slices.IndexFunc(r.runden, func(x *Runde) bool { return x.Id == a.Runde.Id })
		if i < 0 {
			return Nein("Diese Runde gibt es nicht")
		}
		x := r.runden[i]
		x.Ende = min(x.Ende, t.ms())
		err := t.sichereRunde(r, x)
		if was == "runde.weg" {
			r.runden = slices.Delete(r.runden, i, i+1)
			for _, g := range r.da {
				g.melde("runde.weg", x.Id)
			}
			err = t.t.Weg("runde|"+r.Id, x.Id)
		}
		return err
	default:
		return Nein("Das kennt dieser Treffpunkt nicht. Vielleicht braucht er eine neue Version")
	}
	return nil
}

// Pakete liefert der Leitung die Umschläge der letzten Nachrichten für die Netzansicht: wer an wen, Weg, Größe, Geheimtext.
func (t *Treff) Pakete(besitzer, id string, ab int64) (any, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.raeume[id]
	if r == nil || r.Besitzer != besitzer {
		return nil, Nein("Diesen Raum gibt es nicht")
	}
	l := []*Nachricht{}
	for _, n := range r.post {
		if n.Nr > ab && len(n.Geheim) > 0 {
			x := *n
			x.Geheim = map[string]string{}
			for k, c := range n.Geheim {
				if k != n.Von || len(n.Geheim) == 1 {
					x.Geheim[k] = c[:min(len(c), 2000)]
					break
				}
			}
			l = append(l, &x)
		}
	}
	return l, nil
}

// Ende meldet alle ab, zum Beispiel wenn das Programm schließt.
func (t *Treff) Ende() {
	t.mu.Lock()
	for _, r := range t.raeume {
		r.leere("Der Treffpunkt wurde beendet.")
	}
	t.mu.Unlock()
}
