package kern

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Kanal ist eine Verbindung zu einem Browser, egal ob WebRTC (Host) oder WebSocket (Server).
type Kanal interface {
	Lies() ([]byte, error) // eine ganze Nachricht
	Schreib([]byte) error
	Schliesse() error
	Woher() string
	// Echt: Hat der Browser geprüft, dass er mit dem richtigen Treffpunkt spricht? Sonst geht nur die Einwahl mit PIN.
	Echt() bool
}

type frage struct {
	I int64           `json:"i"`
	T string          `json:"t"`
	D json.RawMessage `json:"d"`
}

type antwort struct {
	I int64  `json:"i,omitempty"`
	T string `json:"t,omitempty"` // ohne Frage: Meldung des Treffpunkts
	D any    `json:"d,omitempty"`
	F string `json:"f,omitempty"` // Fehler, für Menschen
}

type sitzung struct {
	t       *Treff
	k       Kanal
	raus    chan []byte
	zu      chan struct{}
	einm    sync.Once
	raum    *raum  // nach dem Einlass
	konto   *Konto // nach der Anmeldung
	wieder  string
	seit    int64
	wo      string
	pin     *pinLauf
	guthab  float64
	zuletzt time.Time
}

type pinLauf struct {
	raum       *raum
	seite      pinSeite
	gast, host []byte
}

func hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

// Bediene kümmert sich um einen Browser, bis die Verbindung endet.
func (t *Treff) Bediene(k Kanal) {
	s := &sitzung{t: t, k: k, raus: make(chan []byte, 256), zu: make(chan struct{})}
	defer s.weg()
	go func() {
		for {
			select {
			case b := <-s.raus:
				if k.Schreib(b) != nil {
					s.schliesse()
					return
				}
			case <-s.zu:
				for { // Abschiedsgruß noch ausliefern
					select {
					case b := <-s.raus:
						k.Schreib(b)
					default:
						time.Sleep(200 * time.Millisecond)
						k.Schliesse()
						return
					}
				}
			}
		}
	}()
	frist := time.AfterFunc(3*time.Minute, func() { // wer sich nicht anmeldet, belegt keinen Platz
		t.mu.Lock()
		defer t.mu.Unlock()
		if s.konto == nil {
			s.schliesse()
		}
	})
	defer frist.Stop()
	for {
		b, err := k.Lies()
		if err != nil {
			return
		}
		var f frage
		if json.Unmarshal(b, &f) != nil {
			return
		}
		if !s.darf(f.T) {
			s.antworte(antwort{I: f.I, F: "Das war zu schnell, warte einen Moment"})
			continue
		}
		if f.T == "netz" { // kann dauern, die Sitzung läuft derweil weiter
			go func() {
				d, err := s.internet(f)
				s.fertig(f, d, err)
			}()
			continue
		}
		d, err := s.behandle(f)
		s.fertig(f, d, err)
		select {
		case <-s.zu:
			return
		default:
		}
	}
}

func (s *sitzung) fertig(f frage, d any, err error) {
	a := antwort{I: f.I, D: d}
	if err != nil {
		var n Nein
		if a.D = nil; errors.As(err, &n) {
			a.F = string(n)
		} else {
			fmt.Println("Fehler:", err)
			a.F = "Das hat nicht geklappt"
		}
	}
	s.antworte(a)
}

// MaxAbruf ist die größte Antwort aus dem Internet, die der Treffpunkt an Gäste weitergibt.
const MaxAbruf = 15_000_000

func (s *sitzung) internet(f frage) (any, error) {
	x, err := lies[struct {
		Methode string `json:"methode"`
		Pfad    string `json:"pfad"`
		Frage   string `json:"frage"`
		Inhalt  []byte `json:"inhalt"`
	}](f)
	if err != nil {
		return nil, err
	}
	t := s.t
	t.mu.Lock()
	r, k := s.raum, s.konto
	darf := t.Internet != nil && r != nil && k != nil && r.Regeln.Dienste["internet"] && (!r.Regeln.NurGeprueft || k.Geprueft > 0)
	t.mu.Unlock()
	if !darf {
		return nil, Nein("Der Weg ins Internet ist in diesem Raum ausgeschaltet")
	}
	if x.Methode != "GET" && x.Methode != "POST" {
		return nil, Nein("Das geht nicht")
	}
	select {
	case t.leitungen <- struct{}{}:
		defer func() { <-t.leitungen }()
	default:
		return nil, Nein("Gerade holen viele etwas aus dem Internet, versuch es gleich noch einmal")
	}
	ctx, halt := context.WithTimeout(context.Background(), 2*time.Minute)
	defer halt()
	go func() {
		select {
		case <-s.zu:
			halt()
		case <-ctx.Done():
		}
	}()
	b, art, err := t.Internet(ctx, x.Methode, x.Pfad, x.Frage, x.Inhalt)
	if err != nil {
		return nil, err
	}
	return map[string]any{"art": art, "inhalt": b}, nil
}

func (s *sitzung) schliesse() { s.einm.Do(func() { close(s.zu) }) }

func (s *sitzung) antworte(a antwort) {
	b, err := json.Marshal(a)
	if err != nil {
		return
	}
	select {
	case s.raus <- b:
	default:
		s.schliesse() // liest nicht mehr mit
	}
}

func (s *sitzung) melde(t string, d any) { s.antworte(antwort{T: t, D: d}) }

func (s *sitzung) trenne(grund string) {
	s.melde("ende", grund)
	s.schliesse()
}

func (s *sitzung) weg() {
	s.schliesse()
	s.t.mu.Lock()
	defer s.t.mu.Unlock()
	if r := s.raum; r != nil && s.konto != nil {
		if i := slices.Index(r.da, s); i >= 0 {
			r.da = slices.Delete(r.da, i, i+1)
			delete(r.aus, s.konto.Name)
			delete(r.abfrage, s.konto.Name)
			if r.konten[s.konto.Name] == s.konto {
				s.konto.Zuletzt = s.t.ms()
				r.sichereKonto(s.t, s.konto)
			}
			r.verteile()
		}
	}
}

// darf bremst: 60 Fragen auf einmal, danach 20 je Sekunde. Der Arbeitsstand darf schneller, er ist durch die Größe begrenzt.
func (s *sitzung) darf(t string) bool {
	if t == "stand.setze" || t == "stand.lies" {
		return true
	}
	j := time.Now()
	if s.zuletzt.IsZero() {
		s.guthab = 60
	} else {
		s.guthab = min(60, s.guthab+20*j.Sub(s.zuletzt).Seconds())
	}
	s.zuletzt = j
	if s.guthab < 1 {
		return false
	}
	s.guthab--
	return true
}

func lies[T any](f frage) (T, error) {
	var x T
	if json.Unmarshal(f.D, &x) != nil {
		return x, Nein("Das habe ich nicht verstanden")
	}
	return x, nil
}

type begruessung struct {
	Raum string `json:"raum"`
	Id   string `json:"id"` // gehört ins Salz des Passworts
	Neue bool   `json:"neue"`
}

func (r *raum) gruss() begruessung { return begruessung{r.Name, r.Id, r.Regeln.Neue} }

type schluesselbund struct {
	Name     string `json:"name"`
	Nachweis []byte `json:"nachweis"`
	Buendel  string `json:"buendel"`
	RettNach []byte `json:"rettNach"`
	Rettung  string `json:"rettung"`
	Pub      string `json:"pub"`
	NeuNach  []byte `json:"neuNachweis"`
}

func (b schluesselbund) pruefe() error {
	if len(b.Buendel) > 4000 || len(b.Rettung) > 4000 || len(b.Pub) > 200 || len(b.Buendel) < 40 {
		return Nein("Unbrauchbare Schlüssel")
	}
	return nil
}

func (s *sitzung) behandle(f frage) (any, error) {
	t := s.t
	if !s.k.Echt() && f.T != "pin.1" && f.T != "pin.2" {
		return nil, Nein("Hier geht nur die Einwahl mit PIN")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch f.T {
	case "stand.setze", "stand.lies", "stand.liste":
		return s.arbeitsstand(f)
	case "pin.1":
		return s.pin1(f)
	case "pin.2":
		return s.pin2(f)
	case "einlass":
		return s.einlass(f)
	}
	if s.raum == nil {
		if f.T == "weiter" {
			return s.weiter(f)
		}
		return nil, Nein("Wähle dich zuerst ein")
	}
	if s.konto == nil {
		switch f.T {
		case "anlegen":
			return s.anlegen(f)
		case "anmelden":
			return s.anmelden(f)
		case "retten":
			return s.retten(f)
		}
		return nil, Nein("Melde dich zuerst an")
	}
	return s.imRaum(f)
}

// ---- Einwahl

func (t *Treff) offenerRaum(name string) (*raum, error) {
	var l []*raum
	for _, r := range t.raeume {
		if r.Offen && (name == "" && !t.MehrereRaeume || gleich(r.Name, name)) {
			l = append(l, r)
		}
	}
	switch len(l) {
	case 1:
		return l[0], nil
	case 0:
		return nil, Nein("Hier ist gerade kein solcher Raum offen")
	}
	return nil, Nein("Hier sind mehrere Räume offen. Gib den Namen des Raums mit an")
}

func (s *sitzung) pin1(f frage) (any, error) {
	x, err := lies[struct {
		Raum string `json:"raum"`
		Gast []byte `json:"gast"`
	}](f)
	if err != nil {
		return nil, err
	}
	if len(x.Gast) != 16 {
		return nil, Nein("Unbrauchbare Einwahl")
	}
	r, err := s.t.offenerRaum(x.Raum)
	if err != nil {
		return nil, err
	}
	if r.Pin == "" || r.PinAb > 0 && s.t.ms() > r.PinAb {
		return nil, Nein("Die PIN gilt nicht mehr. Lass dir eine neue geben")
	}
	j := s.t.Jetzt()
	r.fehler = slices.DeleteFunc(r.fehler, func(z time.Time) bool { return j.Sub(z) > 5*time.Minute })
	if len(r.fehler) >= 30 {
		return nil, Nein("Zu viele falsche PINs. Die Einwahl mit PIN ist für ein paar Minuten gesperrt, der Einladungslink geht weiter")
	}
	h := zufall(16)
	s.pin = &pinLauf{r, neuePinSeite(grundpunkt(r.Pin, r.Id, x.Gast, h), zufall(64)), x.Gast, h}
	return map[string]any{"id": r.Id, "host": h, "y": s.pin.seite.Y}, nil
}

func (s *sitzung) pin2(f frage) (any, error) {
	x, err := lies[struct {
		Y      []byte `json:"y"`
		Beweis []byte `json:"beweis"`
	}](f)
	p := s.pin
	if err != nil || p == nil {
		return nil, Nein("Unbrauchbare Einwahl")
	}
	s.pin = nil // jeder Lauf erlaubt genau einen Versuch
	k, err := p.seite.geheimnis(x.Y, x.Y, p.seite.Y, p.gast, p.host)
	if err != nil || !hmac.Equal(k[0], x.Beweis) {
		p.raum.fehler = append(p.raum.fehler, s.t.Jetzt())
		return nil, Nein("Die PIN stimmt nicht")
	}
	schein := hex.EncodeToString(zufall(16))
	s.t.tickets[hash(schein)] = ticket{raum: p.raum.Id, bis: s.t.Jetzt().Add(time.Minute)}
	b, _ := json.Marshal(map[string]string{"schein": schein, "ausweis": s.t.Ausweis()})
	u, err := umschlag(k[2], b)
	return map[string]any{"beweis": k[1], "umschlag": u}, err
}

func (s *sitzung) einlass(f frage) (any, error) {
	x, err := lies[struct {
		Schein string `json:"schein"`
		Link   string `json:"link"`
	}](f)
	if err != nil {
		return nil, err
	}
	if s.konto != nil {
		return nil, Nein("Du bist schon angemeldet")
	}
	j := s.t.Jetzt()
	for h, k := range s.t.tickets {
		if j.After(k.bis) {
			delete(s.t.tickets, h)
		}
	}
	if x.Schein != "" {
		h := hash(x.Schein)
		if k, da := s.t.tickets[h]; da {
			delete(s.t.tickets, h)
			if r := s.t.raeume[k.raum]; r != nil && r.Offen {
				s.raum = r
				return r.gruss(), nil
			}
		}
		return nil, Nein("Die Einwahl ist abgelaufen, gib die PIN noch einmal ein")
	}
	for _, r := range s.t.raeume {
		if len(x.Link) >= 20 && r.Link != "" && hmac.Equal([]byte(hash(r.Link)), []byte(hash(x.Link))) {
			if r.LinkAb > 0 && j.UnixMilli() > r.LinkAb {
				break
			}
			if !r.Offen {
				return nil, Nein("Der Raum ist gerade geschlossen")
			}
			s.raum = r
			return r.gruss(), nil
		}
	}
	return nil, Nein("Dieser Einladungslink gilt nicht mehr")
}

// ---- Konto

type willkommen struct {
	Name    string       `json:"name"`
	Buendel string       `json:"buendel,omitempty"`
	Rettung string       `json:"rettung,omitempty"`
	Wieder  string       `json:"wieder"`
	Echt    string       `json:"echt"`
	Raum    raumstand    `json:"raum"`
	Post    []*Nachricht `json:"post"`
	Runden  []*Runde     `json:"runden"`
	Zeit    int64        `json:"zeit"`
	Leitung bool         `json:"leitung"`
}

func (s *sitzung) herein(k *Konto) willkommen {
	r, t := s.raum, s.t
	if g := r.gast(k.Name); g != nil {
		i := slices.Index(r.da, g)
		r.da = slices.Delete(r.da, i, i+1)
		g.trenne("Du hast dich an einem anderen Gerät angemeldet.")
	}
	k.Zuletzt = t.ms()
	r.sichereKonto(t, k)
	s.wieder = hex.EncodeToString(zufall(24))
	for h, w := range t.wieder {
		if t.Jetzt().After(w.bis) {
			delete(t.wieder, h)
		}
	}
	t.wieder[hash(s.wieder)] = ticket{r.Id, k.Name, t.Jetzt().Add(sitzungZeit)}
	w := willkommen{Name: k.Name, Buendel: k.Buendel, Wieder: s.wieder, Echt: k.Echt, Leitung: k.Leitung, Zeit: t.ms(), Post: []*Nachricht{}, Runden: []*Runde{}}
	for _, n := range r.post {
		if x := n.fuer(k.Name); x != nil {
			w.Post = append(w.Post, x)
		}
	}
	for _, x := range r.runden {
		if x.fuer(k.Name) {
			w.Runden = append(w.Runden, x.kopie())
		}
	}
	s.konto, s.seit = k, t.ms()
	r.da = append(r.da, s)
	w.Raum = r.raumstand()
	r.verteile()
	return w
}

func (s *sitzung) anlegen(f frage) (any, error) {
	b, err := lies[schluesselbund](f)
	if err != nil {
		return nil, err
	}
	r := s.raum
	if !r.Regeln.Neue {
		return nil, Nein("In diesem Raum gibt es gerade keine neuen Konten")
	}
	if err := errors.Join(pruefeNutzer(b.Name), b.pruefe()); err != nil {
		return nil, err
	}
	if len(b.Nachweis) != 32 || len(b.RettNach) != 32 {
		return nil, Nein("Unbrauchbare Schlüssel")
	}
	if r.konten[b.Name] != nil {
		return nil, Nein("Diesen Namen gibt es schon. Nimm einen anderen oder melde dich an")
	}
	if len(r.konten) >= maxKonten {
		return nil, Nein("Der Raum ist voll")
	}
	n, q := sha256.Sum256(b.Nachweis), sha256.Sum256(b.RettNach)
	k := &Konto{Name: b.Name, Nachweis: n[:], Buendel: b.Buendel, RettNach: q[:], Rettung: b.Rettung, Pub: b.Pub, Seit: s.t.ms()}
	r.konten[k.Name] = k
	return s.herein(k), nil
}

// versuch bremst das Raten von Passwörtern je Konto.
func (s *sitzung) versuch(name string, passt func(*Konto) bool) (*Konto, error) {
	k, j := s.raum.konten[name], s.t.Jetzt()
	if k == nil {
		return nil, Nein("Name oder Passwort stimmt nicht")
	}
	if j.Before(k.sperreBis) {
		return nil, Nein(fmt.Sprintf("Zu viele Versuche. Warte noch %d Sekunden", int(k.sperreBis.Sub(j).Seconds())+1))
	}
	if !passt(k) {
		if k.fehler++; k.fehler >= 5 {
			k.sperreBis = j.Add(time.Duration(min(k.fehler-4, 10)) * 30 * time.Second)
		}
		return nil, Nein("Name oder Passwort stimmt nicht")
	}
	k.fehler = 0
	return k, nil
}

func (s *sitzung) anmelden(f frage) (any, error) {
	b, err := lies[schluesselbund](f)
	if err != nil {
		return nil, err
	}
	n := sha256.Sum256(b.Nachweis)
	k, err := s.versuch(b.Name, func(k *Konto) bool { return hmac.Equal(k.Nachweis, n[:]) })
	if err != nil {
		return nil, err
	}
	return s.herein(k), nil
}

// retten: Mit dem Rettungscode gibt der Treffpunkt das damit verschlossene Bündel heraus, danach setzt der Browser ein neues Passwort.
func (s *sitzung) retten(f frage) (any, error) {
	b, err := lies[schluesselbund](f)
	if err != nil {
		return nil, err
	}
	n := sha256.Sum256(b.RettNach)
	k, err := s.versuch(b.Name, func(k *Konto) bool { return hmac.Equal(k.RettNach, n[:]) })
	if err != nil {
		return nil, Nein("Name oder Rettungscode stimmt nicht, oder es waren zu viele Versuche")
	}
	if len(b.NeuNach) == 0 {
		return map[string]string{"rettung": k.Rettung}, nil
	}
	if err := b.pruefe(); err != nil || len(b.NeuNach) != 32 {
		return nil, Nein("Unbrauchbare Schlüssel")
	}
	neu := sha256.Sum256(b.NeuNach)
	k.Nachweis, k.Buendel = neu[:], b.Buendel
	for h, w := range s.t.wieder {
		if w.raum == s.raum.Id && w.name == k.Name {
			delete(s.t.wieder, h)
		}
	}
	return s.herein(k), nil
}

func (s *sitzung) weiter(f frage) (any, error) {
	x, err := lies[string](f)
	if err != nil {
		return nil, err
	}
	h := hash(x)
	w, da := s.t.wieder[h]
	if !da || s.t.Jetzt().After(w.bis) {
		return nil, Nein("Melde dich bitte neu an")
	}
	r := s.t.raeume[w.raum]
	if r == nil || !r.Offen || r.konten[w.name] == nil {
		return nil, Nein("Der Raum ist gerade geschlossen")
	}
	delete(s.t.wieder, h)
	s.raum = r
	return s.herein(r.konten[w.name]), nil
}

// ---- im Raum

func (n *Nachricht) fuer(name string) *Nachricht {
	c, da := n.Geheim[name]
	if !da {
		return nil
	}
	x := *n
	x.Geheim = map[string]string{name: c}
	return &x
}

func (x *Runde) kopie() *Runde {
	b, _ := json.Marshal(x)
	y := &Runde{}
	json.Unmarshal(b, y)
	return y
}

func (s *sitzung) imRaum(f frage) (any, error) {
	r, t := s.raum, s.t
	switch f.T {
	case "wo":
		x, err := lies[string](f)
		if err != nil {
			return nil, err
		}
		if x = sauberText(x, 60); x != s.wo {
			s.wo = x
			r.geregt()
		}
		return nil, nil
	case "abmelden":
		delete(t.wieder, hash(s.wieder))
		s.schliesse()
		return nil, nil
	case "passwort":
		b, err := lies[schluesselbund](f)
		if err != nil {
			return nil, err
		}
		alt := sha256.Sum256(b.Nachweis)
		if _, err := s.versuch(s.konto.Name, func(k *Konto) bool { return hmac.Equal(k.Nachweis, alt[:]) }); err != nil {
			return nil, Nein("Das alte Passwort stimmt nicht")
		}
		if b.pruefe() != nil || len(b.NeuNach) != 32 {
			return nil, Nein("Unbrauchbare Schlüssel")
		}
		neu := sha256.Sum256(b.NeuNach)
		s.konto.Nachweis, s.konto.Buendel = neu[:], b.Buendel
		return nil, r.sichereKonto(t, s.konto)
	case "loeschen": // das eigene Konto
		if s.konto.Leitung {
			return nil, Nein("Dieses Konto gehört zum Raum")
		}
		return nil, t.kontoWeg(r, s.konto.Name)
	case "code":
		x, err := lies[string](f)
		if err != nil {
			return nil, err
		}
		return s.code(x)
	case "ping":
		x, err := lies[string](f)
		if err != nil {
			return nil, err
		}
		if x != Leitstelle && r.gast(x) == nil {
			return nil, Nein("Dieses Gerät gibt es im Raum nicht")
		}
		w := r.weg(s.konto.Name, x)
		if w == nil {
			return nil, Nein("Keine Antwort, es gibt gerade keinen Weg dorthin")
		}
		return map[string]any{"weg": w}, nil
	}
	if r.Regeln.NurGeprueft && s.konto.Geprueft == 0 {
		return nil, Nein("In diesem Raum musst du dich zuerst mit deinem Code ausweisen")
	}
	switch f.T {
	case "sende":
		n, err := lies[Nachricht](f)
		if err != nil {
			return nil, err
		}
		return nil, s.sende(&n)
	case "runde.mit":
		x, err := lies[string](f)
		if err != nil {
			return nil, err
		}
		y, _, err := t.mitmachen(r, x, s.konto.Name)
		if err != nil {
			return nil, err
		}
		return y.kopie(), t.sichereRunde(r, y)
	case "runde.antwort":
		x, err := lies[struct {
			Id string `json:"id"`
			Nr int    `json:"nr"`
			Ok bool   `json:"ok"`
		}](f)
		if err != nil {
			return nil, err
		}
		y, err := t.antworte(r, x.Id, s.konto.Name, x.Nr, x.Ok)
		if err != nil {
			return nil, err
		}
		return y.kopie(), nil
	case "duell":
		x, err := lies[Runde](f)
		if err != nil {
			return nil, err
		}
		if !r.Regeln.Dienste["duell"] || r.pause {
			return nil, Nein("Duelle sind gerade ausgeschaltet")
		}
		if x.An == s.konto.Name || r.gast(x.An) == nil {
			return nil, Nein("Diese Person ist gerade nicht da")
		}
		y, err := t.neueRunde(r, Runde{Art: "duell", Titel: x.Titel, Themen: x.Themen, Stufe: x.Stufe, Anzahl: min(x.Anzahl, 12), Von: s.konto.Name, An: x.An}, 60)
		if err != nil {
			return nil, err
		}
		return y.kopie(), nil
	}
	return nil, Nein("Das kennt dieser Treffpunkt nicht. Vielleicht braucht er eine neue Version")
}

func (s *sitzung) code(x string) (any, error) {
	r, t, k := s.raum, s.t, s.konto
	j := t.Jetzt()
	if j.Before(k.sperreBis) {
		return nil, Nein("Zu viele falsche Codes, warte einen Moment")
	}
	fertig := func(echt, wie string) (any, error) {
		k.Geprueft, k.Wie, k.fehler = t.ms(), wie, 0
		if echt != "" {
			k.Echt = echt
		}
		delete(r.abfrage, k.Name)
		r.geregt()
		return map[string]string{"echt": k.Echt}, r.sichereKonto(t, k)
	}
	if c := r.abfrage[k.Name]; c != "" && hmac.Equal([]byte(c), bytes.TrimSpace([]byte(x))) {
		return fertig("", "abfrage")
	}
	if z := r.zettel[saubererCode(x)]; z != nil && (z.Konto == "" || z.Konto == k.Name) {
		z.Konto, z.Zeit = k.Name, t.ms()
		if err := t.t.Setze("zettel|"+r.Id, z.Code, z); err != nil {
			return nil, err
		}
		return fertig(z.Name, "zettel")
	}
	if k.fehler++; k.fehler >= 5 {
		k.sperreBis = j.Add(time.Minute)
		k.fehler = 3
	}
	return nil, Nein("Dieser Code passt nicht")
}

func (s *sitzung) sende(n *Nachricht) error {
	r, t, ich := s.raum, s.t, s.konto.Name
	if !slices.Contains(alleDienste, n.Dienst) || n.Dienst == "duell" {
		return Nein("Diesen Dienst gibt es nicht")
	}
	if r.pause && !s.konto.Leitung {
		return Nein("Die Leitung hat eine Pause eingelegt")
	}
	if !r.Regeln.Dienste[n.Dienst] {
		return Nein("Das ist in diesem Raum ausgeschaltet")
	}
	if len(n.Geheim) == 0 || len(n.Geheim) > maxKonten {
		return Nein("Leere Nachricht")
	}
	summe, grenze := 0, 3_000_000
	if n.Dienst != "web" && n.Dienst != "text" {
		grenze = 1_000_000
	}
	for _, c := range n.Geheim {
		summe += len(c)
	}
	if summe > grenze {
		return Nein("Die Nachricht ist zu groß")
	}
	x := &Nachricht{Zeit: t.ms(), Von: ich, An: n.An, Dienst: n.Dienst, Geheim: map[string]string{}}
	an := []string{n.An}
	if n.An == "alle" {
		an = an[:0]
		for _, g := range r.da {
			if g.konto.Name != ich {
				an = append(an, g.konto.Name)
			}
		}
	} else if r.konten[n.An] == nil || n.An == ich {
		return Nein("Diese Person gibt es hier nicht")
	} else if r.gast(n.An) == nil && n.Dienst != "mail" {
		return Nein(n.An + " ist gerade nicht da")
	}
	for _, a := range an {
		c, da := n.Geheim[a]
		w := r.weg(ich, a)
		if r.gast(a) == nil {
			w = r.weg(ich, Leitstelle) // Der Brief wartet beim Treffpunkt
		}
		if !da || w == nil {
			x.Verpasst = append(x.Verpasst, a)
			continue
		}
		x.Geheim[a] = c
		if n.An != "alle" {
			x.Weg = w
		}
	}
	if n.An != "alle" && x.Weg == nil {
		return Nein("Es gibt gerade keinen Weg zu " + n.An)
	}
	if c, da := n.Geheim[ich]; da {
		x.Geheim[ich] = c // eigene Abschrift
	}
	r.nr++
	x.Nr = r.nr
	r.post = append(r.post, x)
	bleibt := x.Dienst == "chat" || x.Dienst == "mail" || x.Dienst == "spiel"
	if bleibt {
		if err := t.t.Setze("post|"+r.Id, fmt.Sprint(x.Nr), x); err != nil {
			return err
		}
	}
	for len(r.post) > maxPost {
		t.t.Weg("post|"+r.Id, fmt.Sprint(r.post[0].Nr))
		r.post = r.post[1:]
	}
	for _, g := range r.da {
		if y := x.fuer(g.konto.Name); y != nil {
			g.melde("post", y)
		}
	}
	r.geregt()
	return nil
}

// ---- Arbeitsstand: im Browser verschlüsselt, auch die Namen der Einträge

type eintrag struct {
	K string `json:"k"`           // verschleierter Name
	Z int64  `json:"z"`           // Zeit der Änderung im Browser
	W string `json:"w,omitempty"` // Geheimtext
	L int    `json:"l,omitempty"`
}

const (
	maxEintrag = 3_000_000
	maxStand   = 30_000_000
)

func (s *sitzung) arbeitsstand(f frage) (any, error) {
	r, k := s.raum, s.konto
	if r == nil || k == nil || r.konten[k.Name] != k {
		return nil, Nein("Melde dich zuerst an")
	}
	fach := "stand|" + r.Id + "|" + k.Name
	switch f.T {
	case "stand.liste":
		l := []eintrag{}
		err := s.t.t.Alle(fach, func(_ string, w json.RawMessage) error {
			var e eintrag
			err := json.Unmarshal(w, &e)
			e.L, e.W = len(e.W), ""
			l = append(l, e)
			return err
		})
		return l, err
	case "stand.lies":
		x, err := lies[string](f)
		if err != nil {
			return nil, err
		}
		var e eintrag
		if da, err := s.t.t.Lies(fach, x, &e); err != nil || !da {
			return nil, err
		}
		return e, nil
	}
	e, err := lies[eintrag](f)
	if err != nil {
		return nil, err
	}
	if len(e.K) < 20 || len(e.K) > 80 || len(e.W) > maxEintrag {
		return nil, Nein("Dieser Eintrag ist zu groß")
	}
	var alt eintrag
	if da, err := s.t.t.Lies(fach, e.K, &alt); err != nil {
		return nil, err
	} else if da && alt.Z > e.Z {
		return alt, nil // Der Treffpunkt hat schon etwas Neueres, der Browser übernimmt es.
	} else if !da {
		alt.W = ""
	}
	neu := k.Bytes + int64(len(e.W)+100) - int64(len(alt.W))
	if alt.K != "" {
		neu -= 100
	}
	if neu > maxStand && len(e.W) > len(alt.W) {
		return nil, Nein("Dein Speicher im Treffpunkt ist voll. Lösche Dateien, die du nicht mehr brauchst")
	}
	k.Bytes = neu
	return nil, s.t.t.Setze(fach, e.K, e)
}
