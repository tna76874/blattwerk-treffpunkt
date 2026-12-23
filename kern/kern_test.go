package kern

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// rohr verbindet einen nachgestellten Browser mit dem Treffpunkt.
type rohr struct {
	hin, her chan []byte
	zu       chan struct{}
	einm     *sync.Once
	echt     bool
}

func (r rohr) Lies() ([]byte, error) {
	select {
	case b := <-r.hin:
		return b, nil
	case <-r.zu:
		return nil, errors.New("zu")
	}
}
func (r rohr) Schreib(b []byte) error {
	select {
	case r.her <- b:
		return nil
	case <-r.zu:
		return errors.New("zu")
	}
}
func (r rohr) Schliesse() error { r.einm.Do(func() { close(r.zu) }); return nil }
func (r rohr) Woher() string    { return "192.168.0.7" }
func (r rohr) Echt() bool       { return r.echt }

type browser struct {
	t    *testing.T
	r    rohr
	nr   int64
	post []antwort
	mu   sync.Mutex
	da   map[int64]chan roh
}
type roh struct {
	I int64
	T string
	D json.RawMessage
	F string
}

func neuerBrowser(t *testing.T, x *Treff, echt bool) *browser {
	b := &browser{t: t, r: rohr{make(chan []byte), make(chan []byte, 100), make(chan struct{}), &sync.Once{}, echt}, da: map[int64]chan roh{}}
	go x.Bediene(b.r)
	go func() {
		for {
			select {
			case m := <-b.r.her:
				var a roh
				json.Unmarshal(m, &a)
				b.mu.Lock()
				if c := b.da[a.I]; a.I > 0 && c != nil {
					c <- a
				} else {
					b.post = append(b.post, antwort{T: a.T, D: string(a.D)})
				}
				b.mu.Unlock()
			case <-b.r.zu:
				return
			}
		}
	}()
	t.Cleanup(func() { b.r.Schliesse() })
	return b
}

func (b *browser) frage(art string, d any, z any) string {
	b.t.Helper()
	b.mu.Lock()
	b.nr++
	i, c := b.nr, make(chan roh, 1)
	b.da[i] = c
	b.mu.Unlock()
	j, _ := json.Marshal(map[string]any{"i": i, "t": art, "d": d})
	select {
	case b.r.hin <- j:
	case <-time.After(5 * time.Second):
		b.t.Fatalf("%s: Treffpunkt liest nicht", art)
	}
	select {
	case a := <-c:
		if z != nil && a.F == "" {
			if err := json.Unmarshal(a.D, z); err != nil {
				b.t.Fatalf("%s: %v", art, err)
			}
		}
		return a.F
	case <-time.After(5 * time.Second):
		b.t.Fatalf("%s: keine Antwort", art)
	}
	return ""
}

func (b *browser) gut(art string, d any, z any) {
	b.t.Helper()
	if f := b.frage(art, d, z); f != "" {
		b.t.Fatalf("%s: %s", art, f)
	}
}
func (b *browser) schlecht(art string, d any, wort string) {
	b.t.Helper()
	if f := b.frage(art, d, nil); !strings.Contains(f, wort) || f == "" {
		b.t.Fatalf("%s: erwartet Fehler mit %q, bekam %q", art, wort, f)
	}
}
func (b *browser) wartet(art, teil string) {
	b.t.Helper()
	for range 200 {
		b.mu.Lock()
		for _, a := range b.post {
			if a.T == art && strings.Contains(a.D.(string), teil) {
				b.mu.Unlock()
				return
			}
		}
		b.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	b.t.Fatalf("Meldung %s mit %q kam nicht", art, teil)
}

func bund(name, pass string) map[string]any {
	n := bytes.Repeat([]byte(pass[:1]), 32)
	return map[string]any{"name": name, "nachweis": n, "buendel": strings.Repeat("b", 60) + pass, "rettNach": bytes.Repeat([]byte("r"), 32), "rettung": "gerettet-" + name, "pub": "pub-" + name}
}

type feld struct {
	*testing.T
	x     *Treff
	datei string
	r     RaumSicht
}

func aufbau(t *testing.T) *feld {
	f := &feld{T: t, datei: filepath.Join(t.TempDir(), "t.db")}
	f.oeffne()
	f.tu("raum.neu", map[string]any{"name": "7b"})
	f.tu("raum.offen", map[string]any{"an": true})
	f.tu("link.neu", map[string]any{"minuten": 60})
	f.tu("pin.neu", map[string]any{"minuten": 10})
	return f
}
func (f *feld) oeffne() {
	tr, err := OeffneTresor(f.datei, "geheim-geheim")
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { tr.Schliesse() }) // sonst kann Windows den Ordner nicht löschen
	if f.x, err = Oeffne(tr); err != nil {
		f.Fatal(err)
	}
}
func (f *feld) versuch(was string, d map[string]any) error {
	if d == nil {
		d = map[string]any{}
	}
	d["raum"] = f.r.Id
	b, _ := json.Marshal(d)
	a, err := f.x.Verwalte("", was, b)
	if s, ok := a.(RaumSicht); ok {
		f.r = s
	}
	return err
}
func (f *feld) tu(was string, d map[string]any) {
	f.Helper()
	if err := f.versuch(was, d); err != nil {
		f.Fatalf("%s: %v", was, err)
	}
}
func (f *feld) drin(name string) *browser {
	f.Helper()
	b := neuerBrowser(f.T, f.x, true)
	b.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	b.gut("anlegen", bund(name, "p"), nil)
	return b
}

func TestTresor(t *testing.T) {
	d := filepath.Join(t.TempDir(), "x.db")
	a, err := OeffneTresor(d, "richtig")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Setze("fachname", "schluesselname", "streng geheim"); err != nil {
		t.Fatal(err)
	}
	a.Schliesse()
	b, _ := os.ReadFile(d)
	for _, w := range []string{"fachname", "schluesselname", "streng geheim", "richtig"} {
		if bytes.Contains(b, []byte(w)) {
			t.Errorf("%q steht lesbar in der Datei", w)
		}
	}
	if _, err := OeffneTresor(d, "falsch"); !errors.Is(err, ErrPasswort) {
		t.Errorf("falsches Passwort: %v", err)
	}
	a, err = OeffneTresor(d, "richtig")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OeffneTresor(d, "richtig"); !errors.Is(err, ErrBelegt) {
		t.Errorf("doppelt offen: %v", err)
	}
	defer a.Schliesse()
	var s string
	if da, err := a.Lies("fachname", "schluesselname", &s); !da || err != nil || s != "streng geheim" {
		t.Error(da, err, s)
	}
	if da, _ := a.Lies("fachname", "anderes", &s); da {
		t.Error("gibt es nicht")
	}
}

// Rechnet dieselben Werte wie blattwerk/tests/treff.test.ts.
func TestPinPruefwerte(t *testing.T) {
	gast, host := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	g := grundpunkt("123456", "RAUM", gast, host)
	a, b := neuePinSeite(g, bytes.Repeat([]byte{3}, 64)), neuePinSeite(g, bytes.Repeat([]byte{4}, 64))
	k, err := a.geheimnis(b.Y, a.Y, b.Y, gast, host)
	l, err2 := b.geheimnis(a.Y, a.Y, b.Y, gast, host)
	if err != nil || err2 != nil || !hmac.Equal(k[0], l[0]) || !hmac.Equal(k[2], l[2]) || hmac.Equal(k[0], k[1]) {
		t.Fatal("Seiten rechnen verschieden", err, err2)
	}
	t.Logf("PRUEFWERT %s %s %s", hex.EncodeToString(a.Y), hex.EncodeToString(b.Y), hex.EncodeToString(k[0]))
	if _, err := a.geheimnis(make([]byte, 32), a.Y, b.Y, gast, host); err == nil {
		t.Error("Nullpunkt angenommen")
	}
}

func einwahl(f *feld, pin string) (string, string) {
	b := neuerBrowser(f.T, f.x, false)
	b.schlecht("einlass", map[string]string{"link": f.r.Link}, "nur die Einwahl mit PIN")
	gast := zufall(16)
	var h struct {
		Id   string
		Host []byte
		Y    []byte
	}
	if m := b.frage("pin.1", map[string]any{"gast": gast}, &h); m != "" {
		return "", m
	}
	s := neuePinSeite(grundpunkt(pin, h.Id, gast, h.Host), zufall(64))
	k, err := s.geheimnis(h.Y, s.Y, h.Y, gast, h.Host)
	if err != nil {
		f.Fatal(err)
	}
	var a struct{ Beweis, Umschlag []byte }
	if m := b.frage("pin.2", map[string]any{"y": s.Y, "beweis": k[0]}, &a); m != "" {
		return "", m
	}
	if !hmac.Equal(a.Beweis, k[1]) {
		f.Fatal("Host beweist die PIN nicht")
	}
	return string(k[2]) + string(a.Umschlag), ""
}

func TestPin(t *testing.T) {
	f := aufbau(t)
	if _, m := einwahl(f, f.r.Pin); m != "" {
		t.Fatal(m)
	}
	falsch := "000000"
	if f.r.Pin == falsch {
		falsch = "111111"
	}
	for range 30 {
		if _, m := einwahl(f, falsch); !strings.Contains(m, "stimmt nicht") {
			t.Fatal(m)
		}
	}
	if _, m := einwahl(f, f.r.Pin); !strings.Contains(m, "gesperrt") {
		t.Fatal("keine Sperre: " + m)
	}
	f.tu("pin.neu", map[string]any{"minuten": 1})
	f.x.Jetzt = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if _, m := einwahl(f, f.r.Pin); !strings.Contains(m, "gilt nicht mehr") {
		t.Fatal("abgelaufene PIN: " + m)
	}
}

func TestLinkUndKonto(t *testing.T) {
	f := aufbau(t)
	b := neuerBrowser(t, f.x, true)
	b.schlecht("anlegen", bund("ada", "p"), "Wähle dich")
	b.schlecht("einlass", map[string]string{"link": "abcdefghijklmnopqrstuvwx"}, "gilt nicht mehr")
	b.schlecht("einlass", map[string]string{"link": ""}, "gilt nicht mehr")
	b.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	b.schlecht("sende", map[string]string{}, "Melde dich")
	b.schlecht("stand.lies", "x", "Melde dich")
	b.schlecht("anlegen", bund("Ada!", "p"), "Name")
	b.schlecht("anlegen", bund("treffpunkt", "p"), "Name")
	var w willkommen
	b.gut("anlegen", bund("ada", "p"), &w)
	c := neuerBrowser(t, f.x, true)
	c.gut("weiter", w.Wieder, nil)
	b.wartet("ende", "anderen Gerät")
	d := neuerBrowser(t, f.x, true)
	d.schlecht("weiter", w.Wieder, "neu an") // gilt nur einmal
	d.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	d.schlecht("anlegen", bund("ada", "q"), "schon")
	for range 5 {
		d.schlecht("anmelden", bund("ada", "x"), "stimmt nicht")
	}
	d.schlecht("anmelden", bund("ada", "p"), "Warte")
	f.x.Jetzt = func() time.Time { return time.Now().Add(time.Minute) }
	d.gut("anmelden", bund("ada", "p"), nil)
	// Rettungscode: neues Passwort, altes gilt nicht mehr
	e := neuerBrowser(t, f.x, true)
	e.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	var r struct{ Rettung string }
	e.gut("retten", bund("ada", "x"), &r)
	if r.Rettung != "gerettet-ada" {
		t.Error(r)
	}
	n := bund("ada", "x")
	n["neuNachweis"] = bytes.Repeat([]byte("n"), 32)
	e.gut("retten", n, nil)
	g := neuerBrowser(t, f.x, true)
	g.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	g.schlecht("anmelden", bund("ada", "p"), "stimmt nicht")
	g.gut("anmelden", bund("ada", "n"), nil)
	f.tu("regeln", map[string]any{"regeln": map[string]any{"neue": false, "dienste": map[string]bool{"chat": true}}})
	h := neuerBrowser(t, f.x, true)
	h.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	h.schlecht("anlegen", bund("ben", "p"), "keine neuen Konten")
	f.tu("link.neu", map[string]any{"minuten": 1})
	f.x.Jetzt = func() time.Time { return time.Now().Add(3 * time.Minute) }
	neuerBrowser(t, f.x, true).schlecht("einlass", map[string]string{"link": f.r.Link}, "gilt nicht mehr")
}

func TestArbeitsstandUndNeustart(t *testing.T) {
	f := aufbau(t)
	b := f.drin("ada")
	k := strings.Repeat("k", 43)
	b.gut("stand.setze", eintrag{K: k, Z: 5, W: "geheimtext"}, nil)
	var e eintrag
	b.gut("stand.setze", eintrag{K: k, Z: 4, W: "älter"}, &e)
	if e.W != "geheimtext" {
		t.Error("Neueres wurde überschrieben", e)
	}
	c := f.drin("ben")
	var l []eintrag
	c.gut("stand.liste", nil, &l)
	if len(l) != 0 {
		t.Error("Ben sieht fremde Einträge")
	}
	for i := range 10 {
		if m := c.frage("stand.setze", eintrag{K: k + string(rune('a'+i)), Z: 1, W: strings.Repeat("x", 2_990_000)}, nil); m != "" {
			t.Fatal(i, m)
		}
	}
	c.schlecht("stand.setze", eintrag{K: k + "z", Z: 1, W: strings.Repeat("x", 2_990_000)}, "voll")
	c.schlecht("stand.setze", eintrag{K: k + "z", Z: 1, W: strings.Repeat("x", 3_100_000)}, "zu groß")
	c.gut("sende", Nachricht{An: "ada", Dienst: "mail", Geheim: map[string]string{"ada": "BRIEF", "ben": "ABSCHRIFT"}}, nil)
	f.x.Ende()
	time.Sleep(400 * time.Millisecond)
	f.x.t.Schliesse()
	f.oeffne()
	d := neuerBrowser(t, f.x, true)
	d.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	var w willkommen
	d.gut("anmelden", bund("ada", "p"), &w)
	if len(w.Post) != 1 || w.Post[0].Geheim["ada"] != "BRIEF" || len(w.Post[0].Geheim) != 1 {
		t.Error("Brief nach Neustart falsch", w.Post)
	}
	d.gut("stand.lies", k, &e)
	if e.W != "geheimtext" {
		t.Error(e)
	}
	f.tu("nutzer.weg", map[string]any{"name": "ada"})
	d.wartet("ende", "gelöscht")
	n := 0
	f.x.t.Alle("stand|"+f.r.Id+"|ada", func(string, json.RawMessage) error { n++; return nil })
	if n != 0 {
		t.Error("Arbeitsstand nicht gelöscht")
	}
}

func TestNachrichten(t *testing.T) {
	f := aufbau(t)
	a, b, c := f.drin("ada"), f.drin("ben"), f.drin("cem")
	a.gut("sende", Nachricht{An: "alle", Dienst: "chat", Geheim: map[string]string{"ada": "A", "ben": "B", "cem": "C"}}, nil)
	b.wartet("post", `"ben":"B"`)
	c.wartet("post", `"cem":"C"`)
	b.mu.Lock()
	for _, p := range b.post {
		if p.T == "post" && strings.Contains(p.D.(string), `"cem"`) {
			t.Error("Ben bekommt Cems Fassung")
		}
	}
	b.mu.Unlock()
	a.schlecht("sende", Nachricht{An: "dora", Dienst: "chat", Geheim: map[string]string{"dora": "x"}}, "gibt es hier nicht")
	a.schlecht("sende", Nachricht{An: "ben", Dienst: "quatsch", Geheim: map[string]string{"ben": "x"}}, "Dienst")
	f.tu("topologie", map[string]any{"topologie": "linie"}) // treffpunkt – ada – ben – cem
	f.tu("ausfall", map[string]any{"name": "ben", "an": true})
	a.schlecht("sende", Nachricht{An: "cem", Dienst: "chat", Geheim: map[string]string{"cem": "x"}}, "keinen Weg")
	f.tu("topologie", map[string]any{"topologie": "ring"})
	var w struct{ Weg []string }
	a.gut("ping", "cem", &w)
	if strings.Join(w.Weg, " ") != "ada treffpunkt cem" {
		t.Error("Umweg falsch", w.Weg)
	}
	f.tu("regeln", map[string]any{"regeln": map[string]any{"neue": true, "dienste": map[string]bool{"mail": true}}})
	a.schlecht("sende", Nachricht{An: "cem", Dienst: "chat", Geheim: map[string]string{"cem": "x"}}, "ausgeschaltet")
	f.tu("pause", map[string]any{"an": true})
	a.schlecht("sende", Nachricht{An: "cem", Dienst: "mail", Geheim: map[string]string{"cem": "x"}}, "Pause")
	if p, err := f.x.Pakete("", f.r.Id, 0); err != nil || len(p.([]*Nachricht)) != 1 {
		t.Error("Pakete", p, err)
	}
}

func TestPruefen(t *testing.T) {
	f := aufbau(t)
	a, b := f.drin("ada"), f.drin("ben")
	f.tu("regeln", map[string]any{"regeln": map[string]any{"nurGeprueft": true, "neue": true, "dienste": map[string]bool{"chat": true}}})
	a.schlecht("sende", Nachricht{An: "ben", Dienst: "chat", Geheim: map[string]string{"ben": "x"}}, "ausweisen")
	f.tu("zettel.neu", map[string]any{"namen": []string{"Ada Lovelace", " ", "Ben B."}})
	if len(f.r.Zettel) != 2 {
		t.Fatal(f.r.Zettel)
	}
	a.schlecht("code", "ZZZZ-ZZZZ", "passt nicht")
	a.gut("code", strings.ToLower(strings.ReplaceAll(f.r.Zettel[0].Code, "-", " ")), nil)
	b.schlecht("code", f.r.Zettel[0].Code, "passt nicht") // schon vergeben
	a.gut("sende", Nachricht{An: "ben", Dienst: "chat", Geheim: map[string]string{"ben": "x"}}, nil)
	f.tu("nutzer.echt", map[string]any{"name": "ben", "echt": "Ben Brot"})
	f.tu("pruefe", map[string]any{"name": "ben"})
	b.wartet("pruef", "")
	n := f.r.Nutzer
	if n[0].Echt != "Ada Lovelace" || n[0].Wie != "zettel" || n[1].Abfrage == "" || !n[1].Da || n[1].Woher == "" {
		t.Fatal(n)
	}
	b.gut("code", n[1].Abfrage, nil)
	f.tu("nutzer.echt", map[string]any{"name": "ben", "echt": "Ben Brot"})
	if n = f.r.Nutzer; n[1].Geprueft == 0 || n[1].Wie != "abfrage" || n[1].Abfrage != "" {
		t.Error(n)
	}
	for range 5 {
		b.frage("code", "0000x", nil)
	}
	b.schlecht("code", "0000x", "Zu viele")
	f.tu("pruefe.alle", nil)
	a.schlecht("sende", Nachricht{An: "ben", Dienst: "chat", Geheim: map[string]string{"ben": "x"}}, "ausweisen")
}

func TestRunden(t *testing.T) {
	f := aufbau(t)
	a, b, c := f.drin("ada"), f.drin("ben"), f.drin("cem")
	f.tu("runde.neu", map[string]any{"minuten": 10, "runde": map[string]any{"art": "live", "themen": []string{"M7-3.2"}, "anzahl": 6, "teams": 2, "titel": "Start"}})
	id := f.r.Runden[0].Id
	var x Runde
	a.gut("runde.mit", id, &x)
	b.gut("runde.mit", id, &x)
	if x.Stand["ada"].Team == x.Stand["ben"].Team {
		t.Error("Teams nicht verteilt")
	}
	for _, w := range []struct {
		nr int
		ok bool
	}{{0, true}, {5, true}, {1, false}, {1, true}} {
		a.gut("runde.antwort", map[string]any{"id": id, "nr": w.nr, "ok": w.ok}, &x)
	}
	if p := x.Stand["ada"]; p.Punkte != 4 || p.Nr[1] != 2 { // Einstieg 1 + Knobelei 3, zweiter Versuch zählt nicht
		t.Error(p)
	}
	a.schlecht("runde.antwort", map[string]any{"id": id, "nr": 6, "ok": true}, "gibt es nicht")
	a.gut("duell", map[string]any{"an": "ben", "themen": []string{"M7-3.2"}, "anzahl": 5}, &x)
	b.wartet("runde", x.Id)
	c.schlecht("runde.mit", x.Id, "nicht mehr")
	f.tu("runde.ende", map[string]any{"runde": map[string]any{"id": id}})
	f.x.Jetzt = func() time.Time { return time.Now().Add(time.Second) }
	c.schlecht("runde.mit", id, "zu Ende")
}

func TestBesitzer(t *testing.T) {
	f := aufbau(t)
	d, _ := json.Marshal(map[string]any{"raum": f.r.Id, "an": false})
	for _, was := range []string{"raum.offen", "raum.weg", "pin.neu", "nutzer.weg"} {
		if _, err := f.x.Verwalte("andere", was, d); err == nil {
			t.Error(was, "für Fremde erlaubt")
		}
	}
	if l, _ := f.x.Verwalte("andere", "raeume", nil); len(l.([]RaumSicht)) != 0 {
		t.Error("Fremde sehen Räume")
	}
	if _, err := f.x.Pakete("andere", f.r.Id, 0); err == nil {
		t.Error("Fremde sehen Pakete")
	}
	if _, err := base64.RawURLEncoding.DecodeString(f.r.Link); err != nil || len(f.r.Link) != 24 {
		t.Error(f.r.Link)
	}
}

func TestRaumWeg(t *testing.T) {
	f := aufbau(t)
	a, b := f.drin("ada"), f.drin("ben")
	a.gut("stand.setze", eintrag{K: strings.Repeat("k", 43), Z: 1, W: "x"}, nil)
	id := f.r.Id
	f.tu("raum.weg", nil)
	a.wartet("ende", "gelöscht")
	b.wartet("ende", "gelöscht")
	time.Sleep(400 * time.Millisecond)
	for _, fach := range []string{"konto|" + id, "stand|" + id + "|ada", "raum"} {
		f.x.t.Alle(fach, func(s string, _ json.RawMessage) error { t.Error("übrig:", fach, s); return nil })
	}
}

func TestInternet(t *testing.T) {
	f := aufbau(t)
	a := f.drin("ada")
	d := map[string]any{"methode": "GET", "pfad": "git/x/y", "frage": "z", "inhalt": []byte("q")}
	a.schlecht("netz", d, "ausgeschaltet")
	f.x.Internet = func(_ context.Context, m, p, q string, i []byte) ([]byte, string, error) {
		return []byte(m + p + q + string(i)), "art", nil
	}
	a.schlecht("netz", d, "ausgeschaltet") // Voreinstellung
	f.tu("regeln", map[string]any{"regeln": map[string]any{"neue": true, "dienste": map[string]bool{"internet": true}}})
	var x struct {
		Art    string
		Inhalt []byte
	}
	a.gut("netz", d, &x)
	if x.Art != "art" || string(x.Inhalt) != "GETgit/x/yzq" {
		t.Error(x)
	}
}

// Die Leitung ist Mitglied ihres Raums: Schon eine einzige Person kann mit ihr schreiben.
func TestLeitungDabei(t *testing.T) {
	f := aufbau(t)
	a := f.drin("ada")
	ruf := func(d map[string]any) (map[string]string, error) {
		d["raum"] = f.r.Id
		b, _ := json.Marshal(d)
		x, err := f.x.Verwalte("", "dabei", b)
		m, _ := x.(map[string]string)
		return m, err
	}
	if m, err := ruf(map[string]any{}); err != nil || m["buendel"] != "" {
		t.Fatal(m, err)
	}
	buendel := strings.Repeat("b", 60)
	m, err := ruf(map[string]any{"pub": "pub-l", "buendel": buendel})
	if err != nil || m["name"] != "lehrkraft" {
		t.Fatal(m, err)
	}
	l := neuerBrowser(t, f.x, true)
	var w willkommen
	l.gut("weiter", m["schein"], &w)
	if !w.Leitung || w.Name != "lehrkraft" {
		t.Error("nicht als Leitung", w)
	}
	neuerBrowser(t, f.x, true).schlecht("weiter", m["schein"], "neu an") // ein Schein gilt einmal
	a.wartet("raum", `"leitung":true`)
	a.gut("sende", Nachricht{An: "lehrkraft", Dienst: "chat", Geheim: map[string]string{"lehrkraft": "L"}}, nil)
	l.wartet("post", `"lehrkraft":"L"`)
	f.tu("pause", map[string]any{"an": true})
	l.gut("sende", Nachricht{An: "ada", Dienst: "chat", Geheim: map[string]string{"ada": "A"}}, nil)
	a.wartet("post", `"ada":"A"`)
	l.schlecht("loeschen", nil, "gehört zum Raum")
	for _, was := range []string{"nutzer.weg", "nutzer.trenne", "pruefe"} {
		if f.versuch(was, map[string]any{"name": "lehrkraft"}) == nil {
			t.Error(was, "geht mit der Leitung")
		}
	}
	f.tu("pruefe.alle", nil)
	if m, _ := ruf(map[string]any{}); m["buendel"] != buendel {
		t.Error("Bündel fehlt")
	}
	// Niemand gibt sich als Leitung aus, und mit Passwort kommt man nicht an ihr Konto.
	b := neuerBrowser(t, f.x, true)
	b.gut("einlass", map[string]string{"link": f.r.Link}, nil)
	b.schlecht("anlegen", bund("leitung", "p"), "reserviert")
	b.schlecht("anmelden", bund("lehrkraft", "p"), "stimmt nicht")
	b.schlecht("retten", bund("lehrkraft", "p"), "stimmt nicht")
	if _, err := f.x.Verwalte("fremd", "dabei", []byte(`{"raum":"`+f.r.Id+`"}`)); err == nil {
		t.Error("fremde Leitung kommt herein")
	}
	f.tu("raum.offen", map[string]any{"an": false})
	if _, err := ruf(map[string]any{"pub": "p", "buendel": buendel}); err == nil {
		t.Error("geschlossener Raum")
	}
}
