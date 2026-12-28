package luanti

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/rand"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
)

func kurz(t string) []byte { return append([]byte{byte(len(t) >> 8), byte(len(t))}, t...) }
func lang(t string) []byte { return append(binary.BigEndian.AppendUint32(nil, uint32(len(t))), t...) }
func breit(t string) []byte {
	u := utf16.Encode([]rune(t))
	b := binary.BigEndian.AppendUint16(nil, uint16(len(u)))
	for _, x := range u {
		b = binary.BigEndian.AppendUint16(b, x)
	}
	return b
}
func satz(t uint16, l ...[]byte) []byte {
	return append(binary.BigEndian.AppendUint16(nil, t), bytes.Join(l, nil)...)
}
func initSatz(name string) nachricht {
	return nachricht{1, false, satz(tsInit, []byte{29, 0, 0, 0, 37, 0, 54}, kurz(name))}
}
func hallo(v uint32) nachricht {
	return nachricht{0, true, satz(tcHallo, []byte{29, 0, 0, 0, 54}, binary.BigEndian.AppendUint32(nil, v), kurz("alter Name"))}
}
func chat(art byte, t string) nachricht {
	return nachricht{0, true, satz(tcChat, []byte{1, art}, breit(""), breit(t), make([]byte, 8))}
}

var (
	erstes = nachricht{1, true, satz(tsErstesSRP, kurz("salz"), kurz("pruefer"), []byte{0})}
	srpA   = nachricht{1, true, satz(tsSRPA, kurz("AAAA"), []byte{1})}
	srpM   = nachricht{1, true, satz(tsSRPM, kurz("MMMM"))}
	bereit = nachricht{1, true, satz(tsBereit, []byte{5, 16, 0, 0}, kurz("x"), []byte{0, 9})}
	ja     = nachricht{0, true, satz(tcAngenommen, make([]byte, 24), []byte{0, 0, 0, 2})}
)

// ---- Transport

// paar verbindet zwei Stränge über eine Leitung, die verliert, verdoppelt und vertauscht.
func paar(t *testing.T, zufall *rand.Rand, verlust float64) (a, b *strang, lauf func(func(vonA bool, n nachricht)), sagA, sagB func(nachricht)) {
	jetzt := time.Unix(1000, 0)
	var ab, ba [][]byte
	stoere := func(l *[][]byte) func([]byte) {
		return func(p []byte) {
			if zufall.Float64() < verlust {
				return
			}
			*l = append(*l, bytes.Clone(p))
			if zufall.Float64() < verlust {
				*l = append(*l, bytes.Clone(p))
			}
			if n := len(*l); n > 1 && zufall.Float64() < verlust {
				i := zufall.Intn(n)
				(*l)[i], (*l)[n-1] = (*l)[n-1], (*l)[i]
			}
		}
	}
	a = neuerStrang(false, 512, 128, maxHerein, jetzt, stoere(&ab))
	b = neuerStrang(true, 1400, 256, maxHerein, jetzt, stoere(&ba))
	a.melde(jetzt)
	b.melde(jetzt)
	lauf = func(da func(bool, nachricht)) {
		for range 4000 {
			jetzt = jetzt.Add(10 * time.Millisecond)
			x, y := ab, ba
			ab, ba = nil, nil
			for _, p := range x {
				for _, n := range b.nimm(p, jetzt) {
					da(true, n)
				}
			}
			for _, p := range y {
				for _, n := range a.nimm(p, jetzt) {
					da(false, n)
				}
			}
			if err := a.takt(jetzt); err != nil {
				t.Fatal(err)
			}
			if err := b.takt(jetzt); err != nil {
				t.Fatal(err)
			}
			if a.wartend == 0 && b.wartend == 0 && len(ab)+len(ba) == 0 {
				return
			}
		}
		t.Fatal("hängt")
	}
	return a, b, lauf, func(n nachricht) { a.sende(n, jetzt) }, func(n nachricht) { b.sende(n, jetzt) }
}

func TestStrang(t *testing.T) {
	for _, verlust := range []float64{0, 0.05, 0.15} {
		z := rand.New(rand.NewSource(7))
		a, b, lauf, sagA, sagB := paar(t, z, verlust)
		var hin, her [3][][]byte
		for i := range 400 {
			n := nachricht{byte(i % 3), true, make([]byte, 2+z.Intn(3000))}
			z.Read(n.b)
			if i%50 == 0 {
				n.b = make([]byte, 300_000)
				z.Read(n.b)
			}
			if i%2 == 0 {
				hin[n.kanal] = append(hin[n.kanal], n.b)
				sagA(n)
			} else {
				her[n.kanal] = append(her[n.kanal], n.b)
				sagB(n)
			}
		}
		lauf(func(vonA bool, n nachricht) {
			l := &her[n.kanal]
			if vonA {
				l = &hin[n.kanal]
			}
			if len(*l) == 0 || !bytes.Equal((*l)[0], n.b) {
				t.Fatalf("falsche Reihenfolge oder falscher Inhalt, Verlust %v", verlust)
			}
			*l = (*l)[1:]
		})
		for k := range 3 {
			if len(hin[k])+len(her[k]) > 0 {
				t.Fatal("etwas fehlt")
			}
		}
		if a.ich != gastNr || a.speicher != 0 || b.speicher != 0 {
			t.Fatal("Rest:", a.ich, a.speicher, b.speicher)
		}
	}
}

func TestStrangUnsinn(t *testing.T) {
	jetzt := time.Unix(1000, 0)
	raus := 0
	s := neuerStrang(true, 1400, 64, maxHinaus, jetzt, func(p []byte) { raus++ })
	pak := func(b ...byte) []byte { return append([]byte{0x4f, 0x45, 0x74, 0x03, 0, 2, 1}, b...) }
	for name, p := range map[string][]byte{
		"leer": {}, "kurz": pak(), "falsche Kennung": append([]byte{1, 2, 3, 4, 0, 2, 1}, 1, 0, 2, 3), "Kanal 3": append([]byte{0x4f, 0x45, 0x74, 0x03, 0, 2, 3}, 1, 0, 2, 3),
		"fremde Nummer": append([]byte{0x4f, 0x45, 0x74, 0x03, 0, 9, 1}, 1, 0, 2, 3), "unbekannte Art": pak(9, 9, 9, 9), "Teil 5 von 2": pak(2, 0, 0, 0, 2, 0, 5, 1, 1), "zu viele Teile": pak(2, 0, 0, 0xff, 0xff, 0, 0, 1),
		"sicher in sicher": pak(3, 0xff, 0xdc, 3, 0xff, 0xdd, 1, 0, 0x23), "riesig": make([]byte, 1501),
	} {
		vor := s.unsinn
		if l := s.nimm(p, jetzt); len(l) > 0 || s.unsinn == vor {
			t.Errorf("%s: %v", name, l)
		}
	}
	// Teile unter falscher Anzahl, halbe Nachrichten ohne Ende: Der Speicher bleibt klein.
	for i := range 4000 {
		s.nimm(append(pak(2, byte(i>>8), byte(i), 0x3f, 0, 0, byte(i)), make([]byte, 1000)...), jetzt)
		s.nimm(append(pak(3, byte(i>>8), byte(i), 1), make([]byte, 1000)...), jetzt)
	}
	voraus := 0
	for i := range s.k {
		voraus += s.k[i].vorausB
	}
	if s.speicher > 10<<20 || voraus > maxVorlauf {
		t.Fatal("zu viel gemerkt:", s.speicher, voraus)
	}
}

// Eine verbotene Nachricht wird bestätigt und die danach kommen trotzdem an.
func TestVerworfenesBlockiertNicht(t *testing.T) {
	_, _, lauf, sag, _ := paar(t, rand.New(rand.NewSource(1)), 0.2)
	f := neuerFilter(Regel{}, func(string) (bool, bool) { return true, true }, false)
	f.stand = spielen
	for range 50 {
		sag(nachricht{0, true, satz(tsChat, breit("hallo "+strings.Repeat("x", 400)))})
		sag(nachricht{0, true, satz(0x37, []byte{0, 1})})
	}
	n := 0
	lauf(func(_ bool, x nachricht) {
		if y, ok := f.hinaus(x, time.Now()); ok {
			if binary.BigEndian.Uint16(y.b) != 0x37 {
				t.Fatal("durchgerutscht")
			}
			n++
		}
	})
	if n != 50 {
		t.Fatal(n)
	}
}

func FuzzStrang(f *testing.F) {
	k := []byte{0x4f, 0x45, 0x74, 0x03, 0, 2, 0}
	f.Add(append(bytes.Clone(k), 3, 0xff, 0xdc, 1, 0, 2, 9, 9), true)
	f.Add(append(bytes.Clone(k), 2, 0, 1, 0, 2, 0, 1, 1, 1), true)
	f.Add(append(bytes.Clone(k), 0, 1, 0, 7), false)
	f.Fuzz(func(t *testing.T, b []byte, host bool) {
		jetzt := time.Unix(1000, 0)
		s := neuerStrang(host, 1400, 64, maxHinaus, jetzt, func([]byte) {})
		x := neuerFilter(Regel{}, func(string) (bool, bool) { return true, true }, false)
		s.melde(jetzt)
		for len(b) > 0 { // mehrere Pakete aus einem Wurf, je mit gültigem Kopf
			n := min(int(b[0])+1, len(b))
			p := append([]byte{0x4f, 0x45, 0x74, 0x03, 0, 1, b[0] % 3}, b[:n]...)
			if host {
				p[5] = 2
			}
			for _, m := range s.nimm(p, jetzt) {
				if len(m.b) < 2 {
					t.Fatal("zu kurz")
				}
				if host {
					x.hinaus(m, jetzt)
				} else {
					x.herein(m, jetzt)
				}
			}
			b = b[n:]
			jetzt = jetzt.Add(time.Millisecond)
		}
		s.takt(jetzt)
	})
}

// ---- Regel

func darf(name string) func(string) (bool, bool) {
	return func(n string) (bool, bool) { return n == name || n == "eigenes", n == name }
}
func geht(t *testing.T, ok bool, name string, d bool) {
	t.Helper()
	if ok != d {
		t.Errorf("%s: durchgelassen=%v", name, ok)
	}
}
func hin(f *filter, n nachricht) bool { _, ok := f.hinaus(n, time.Now()); return ok }
func her(f *filter, n nachricht) bool { _, ok := f.herein(n, time.Now()); return ok }
func verfahren(f *filter, v uint32) uint32 {
	n, ok := f.herein(hallo(v), time.Now())
	if !ok {
		return 0
	}
	return binary.BigEndian.Uint32(n.b[7:])
}

func TestAnmelden(t *testing.T) {
	f := neuerFilter(Regel{}, darf("spieler-1"), false)
	geht(t, hin(f, erstes), "Konto vor HELLO", false)
	geht(t, her(f, hallo(4)), "HELLO vor INIT", false)
	geht(t, hin(f, initSatz("spieler-1")), "INIT", true)
	geht(t, hin(f, initSatz("eigenes")), "Name gewechselt", false)
	geht(t, her(f, ja), "angenommen ohne Anmeldung", false)
	if v := verfahren(f, 4|8|64); v != 4 {
		t.Error("Verfahren", v)
	}
	geht(t, her(f, hallo(4)), "zweites HELLO", false)
	geht(t, hin(f, srpM), "M ohne A", false)
	geht(t, hin(f, nachricht{1, true, satz(tsErstesSRP, kurz("s"), kurz("v"), []byte{1})}), "leeres Passwort", false)
	geht(t, hin(f, nachricht{0, true, erstes.b}), "falscher Kanal", false)
	geht(t, hin(f, nachricht{1, false, erstes.b}), "unsicher", false)
	geht(t, hin(f, erstes), "Konto anlegen", true)
	geht(t, hin(f, erstes), "noch einmal", false)
	n, ok := f.herein(ja, time.Now())
	if !ok || binary.BigEndian.Uint32(n.b[26:]) != 0 || f.stand != laden {
		t.Error("angenommen:", n, ok)
	}
	geht(t, hin(f, erstes), "Passwort ändern beim Laden", false)
	geht(t, hin(f, bereit), "bereit", true)
	for _, x := range []nachricht{erstes, srpA, srpM, initSatz("spieler-1")} {
		geht(t, hin(f, x), "Anmeldung im Spiel", false)
	}
	for _, x := range []uint16{0x04, 0x05, tcHallo, tcAngenommen, tcSRPSB} {
		geht(t, her(f, nachricht{0, true, satz(x, make([]byte, 40))}), "Anmeldung vom Server im Spiel", false)
	}
}

func TestAnmeldenMitPasswort(t *testing.T) {
	f := neuerFilter(Regel{}, darf("a"), false)
	hin(f, initSatz("a"))
	if v := verfahren(f, 7); v != 2 {
		t.Error("Wer ein Konto hat, legt keins an:", v)
	}
	geht(t, hin(f, erstes), "anlegen trotz Konto", false)
	geht(t, hin(f, nachricht{1, true, satz(tsSRPA, kurz("A"), []byte{0})}), "altes Verfahren, das niemand angeboten hat", false)
	geht(t, hin(f, srpA), "A", true)
	geht(t, her(f, ja), "zu früh angenommen", false)
	geht(t, her(f, nachricht{0, true, satz(tcSRPSB, kurz("s"), kurz("B"))}), "B", true)
	geht(t, hin(f, srpM), "M", true)
	geht(t, her(f, ja), "angenommen", true)
}

// Konten, die der Betreiber mit /setpassword angelegt hat.
func TestAltesKonto(t *testing.T) {
	alt := nachricht{1, true, satz(tsSRPA, kurz("A"), []byte{0})}
	f := neuerFilter(Regel{}, darf("a"), false)
	hin(f, initSatz("a"))
	if v := verfahren(f, 1|4); v != 1 {
		t.Error("Verfahren", v)
	}
	geht(t, hin(f, erstes), "anlegen trotz Konto", false)
	geht(t, hin(f, srpA), "nicht angeboten", false)
	geht(t, hin(f, nachricht{1, true, satz(tsSRPA, kurz("A"), []byte{2})}), "unbekannt", false)
	geht(t, hin(f, alt), "A", true)
	geht(t, hin(f, alt), "noch einmal", false)
}

func TestKeinKonto(t *testing.T) {
	for name, x := range map[string]struct {
		r    Regel
		name string
		v    uint32
	}{"nur Unbekanntes": {Regel{}, "a", 8}, "Registrierung gesperrt": {Regel{OhneRegistrierung: true}, "a", 4}, "selbst eingetippt": {Regel{}, "eigenes", 4}} {
		f := neuerFilter(x.r, darf("a"), false)
		geht(t, hin(f, initSatz(x.name)), name, true)
		if verfahren(f, x.v) != 0 || f.nein == nil || f.nein.Code != CodeKeinKonto {
			t.Error(name)
		}
		geht(t, hin(f, erstes), name, false)
	}
	f := neuerFilter(Regel{}, darf("a"), false)
	for _, n := range []string{"b", "", "singleplayer", "Zwei Worte", "zulangzulangzulangzulang", "ä"} {
		geht(t, hin(f, initSatz(n)), "Name "+n, false)
	}
	if !f.fremd {
		t.Error("fremder Name nicht bemerkt")
	}
}

func imSpiel(befehle bool) *filter {
	f := neuerFilter(Regel{}, darf("a"), befehle)
	f.stand = spielen
	return f
}

func TestChat(t *testing.T) {
	kind, chef := imSpiel(false), imSpiel(true)
	z := func(t string) nachricht { return nachricht{0, true, satz(tsChat, breit(t))} }
	for _, x := range []string{"Hallo", "/spawn", " /spawn", "/password neu"} {
		geht(t, hin(kind, z(x)), "Kind: "+x, false)
	}
	for art := range byte(4) {
		geht(t, her(kind, chat(art, "Hallo")), "Chat an Kind", false)
	}
	geht(t, her(chef, chat(3, "Wetter")), "Chat ohne Befehl", false)
	for x, d := range map[string]bool{"Hallo": false, "/": false, "/time 6000": true, "/grant a fly": true, "/setpassword a b": false, "/SetPassword\ta b": false, "/ setpassword a b": false} {
		geht(t, hin(chef, z(x)), "Leitung: "+x, d)
	}
	geht(t, her(chef, chat(0, "Zeit gesetzt")), "Antwort", true)
	geht(t, her(chef, chat(1, "Geplauder")), "Geplauder", false)
	if _, ok := chef.herein(chat(0, "später"), time.Now().Add(time.Minute)); ok {
		t.Error("Antwort nach einer Minute")
	}
}

func TestUnbekanntesFaelltWeg(t *testing.T) {
	f, g := imSpiel(true), imSpiel(true)
	for t0 := range 0x10000 {
		t1 := uint16(t0)
		if _, da := hinaus[t1]; !da && hin(f, nachricht{0, true, satz(t1, make([]byte, 20))}) {
			t.Fatalf("hinaus %#x", t1)
		}
		if herein[t1] == 0 && her(g, nachricht{0, true, satz(t1, make([]byte, 20))}) {
			t.Fatalf("herein %#x", t1)
		}
	}
	for _, x := range []uint16{0x17, 0x18, 0x19} {
		if _, da := hinaus[x]; da {
			t.Error("Modkanal")
		}
	}
	for _, x := range []uint16{0x04, 0x05, 0x56, 0x57, 0x58} {
		if herein[x] != 0 {
			t.Errorf("%#x", x)
		}
	}
	if len(f.weg) > 1000 {
		t.Error("Zähler wächst", len(f.weg))
	}
}

func TestVerschaerfen(t *testing.T) {
	z, err := LiesZiele("bau | Bauwelt | luanti.example.org | ohne-registrierung, sperre-herein=0x2c+0x3f, sperre-hinaus=0x3c")
	if err != nil || len(z) != 1 || z[0].Adresse != "luanti.example.org:30000" || z[0].Intern {
		t.Fatal(z, err)
	}
	f := neuerFilter(z[0].Regel, darf("a"), false)
	f.stand = spielen
	geht(t, her(f, nachricht{0, true, satz(0x2c)}), "Medien im Spiel", false)
	geht(t, her(f, nachricht{0, true, satz(0x40)}), "anderes", true)
	geht(t, hin(f, nachricht{0, true, satz(0x3c, kurz(""), kurz(""))}), "Felder", false)
	for _, x := range []string{"a|b", "a|b|c|unfug", "A|b|c", "a||c", "a|b|c|sperre-herein=0x02", "a|b|c|sperre-hinaus=0x17", "a|b|c|erlaube=0x17", "a|b|http://c/", "a|b|c:99999", "a|b|c;a|d|e", "a|b|c|d|e"} {
		if _, err := LiesZiele(x); err == nil {
			t.Error("angenommen:", x)
		}
	}
	if z, err := LiesZiele("\n# Bemerkung\na|A|10.0.0.5:1|intern;\nb|B|[::1]:30001|intern\n"); err != nil || len(z) != 2 {
		t.Error(z, err)
	}
}

func TestAblehnung(t *testing.T) {
	f := imSpiel(false)
	n, ok := f.herein(nachricht{0, true, satz(tcAbgelehnt, []byte{10}, kurz("Weg \x1b(c@#ff0000)hier\n"+strings.Repeat("ä", 500)), []byte{1})}, time.Now())
	if !ok || f.nein.Code != 10 || !strings.HasPrefix(f.nein.Text, "Weg hier ä") || len([]rune(f.nein.Text)) > 201 || n.b[len(n.b)-1] != 0 {
		t.Fatal(f.nein, ok)
	}
	f = imSpiel(false)
	if f.herein(nachricht{0, true, satz(tcAbgelehntAlt, breit("alt"))}, time.Now()); f.nein == nil || f.nein.Text != "alt" {
		t.Fatal(f.nein)
	}
}

func TestAdressenInFormularen(t *testing.T) {
	for ein, aus := range map[string]string{
		"size[5,5]button_url[1,2;3,4;n;Los;https://boese.example]label[0,0;hallo]": "size[5,5]button[1,2;3,4;n;Los]label[0,0;hallo]",
		" button_url_exit [1,2;3,4;n;L\\]os\\;;https://boese.example]":             "button_exit[1,2;3,4;n;L\\]os\\;]",
		"hypertext[0,0;5,5;h;<action name=a url=http://boese.example>x</action>]":  "hypertext[0,0;5,5;h;<action name=a xrl=http://boese.example>x</action>]",
		"hypertext[0,0;5,5;h;<action U\\R\\L = http://boese.example>x</action>]":   "hypertext[0,0;5,5;h;<action x\\R\\L = http://boese.example>x</action>]",
		"label[0,0;meine url=5]": "label[0,0;meine url=5]",
	} {
		f := imSpiel(false)
		n, ok := f.herein(nachricht{0, true, satz(tcForm, lang(ein), kurz("name"))}, time.Now())
		if want := satz(tcForm, lang(aus), kurz("name")); !ok || !bytes.Equal(n.b, want) {
			t.Errorf("%q\n wird %q", ein, n.b)
		}
		if n, _ := f.herein(nachricht{0, true, satz(tcFormvorsatz, kurz(ein))}, time.Now()); !bytes.Equal(n.b, satz(tcFormvorsatz, kurz(aus))) {
			t.Errorf("Vorsatz %q", n.b)
		}
	}
	f := imSpiel(false)
	geht(t, her(f, nachricht{0, true, satz(tcForm, []byte{0xff, 0xff, 0xff, 0xff, 'a'})}), "gelogene Länge", false)
	m := satz(tcMedien, lang("namen"), bytes.Repeat([]byte("httpX"), 4), kurz("http://boese.example,https://noch.example"))
	n, _ := f.herein(nachricht{0, true, m}, time.Now())
	if !bytes.Equal(n.b, satz(tcMedien, lang("namen"), bytes.Repeat([]byte("httpX"), 4), kurz(""))) {
		t.Errorf("%q", n.b)
	}
}

func FuzzRegel(f *testing.F) {
	f.Add(uint16(tcForm), lang("button_url[1;1;a;b;c]"), true)
	f.Add(uint16(tsChat), breit("/hallo"), false)
	f.Fuzz(func(t *testing.T, art uint16, b []byte, ab bool) {
		for _, st := range []stand{anmelden, laden, spielen} {
			x := neuerFilter(Regel{}, func(string) (bool, bool) { return true, true }, false)
			x.stand = st
			if !ab {
				n, ok := x.herein(nachricht{0, true, satz(art, b)}, time.Now())
				if ok && (art == tcChat || st != anmelden && art == tcHallo) {
					t.Fatal("durchgerutscht")
				}
				if ok && art == tcForm && bytes.Contains(n.b, []byte("]button_url[")) {
					t.Fatalf("%q", n.b)
				}
				continue
			}
			for k := range byte(3) {
				if _, ok := x.hinaus(nachricht{k, true, satz(art, b)}, time.Now()); ok && (art == tsChat || st != anmelden && art >= 0x50 && art <= 0x52 || k != hinaus[art].kanal) {
					t.Fatal("durchgerutscht")
				}
			}
		}
	})
}

// ---- Ziele

func TestAdresse(t *testing.T) {
	for ip, d := range map[string][2]bool{ // ohne und mit „intern“
		"93.184.216.34": {true, true}, "127.0.0.1": {false, true}, "10.1.2.3": {false, true}, "192.168.1.1": {false, true}, "169.254.169.254": {false, true}, "100.64.1.1": {false, true}, "::1": {false, true}, "fd00::1": {false, true}, "::ffff:127.0.0.1": {false, true},
		"224.0.0.1": {false, false}, "255.255.255.255": {false, false}, "0.0.0.0": {false, false}, "::": {false, false}, "ff02::1": {false, false}, "64:ff9b::7f00:1": {false, true},
	} {
		a := netip.MustParseAddr(ip).Unmap()
		if erlaubt(a, false) != d[0] || erlaubt(a, true) != d[1] {
			t.Error(ip)
		}
	}
	v := Neu([]Ziel{{Id: "a", Adresse: "luanti.example.org:5"}})
	v.loese = func(_ context.Context, n string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("2606:2800::1"), netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("93.184.216.34")}, nil
	}
	if a, err := v.adresse(context.Background(), v.ziele[0]); err != nil || a.String() != "93.184.216.34:5" {
		t.Error(a, err)
	}
	v.loese = func(_ context.Context, n string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	if _, err := v.Oeffne(context.Background(), "a", Auftrag{}); err != ErrAdresse {
		t.Error("Name zeigt auf diesen Rechner:", err)
	}
	if _, err := v.Oeffne(context.Background(), "b", Auftrag{}); err != ErrUnbekannt {
		t.Error(err)
	}
	if v.anzahl != 0 {
		t.Error("Platz nicht frei")
	}
}

// ---- Eine ganze Sitzung mit einem nachgemachten Luanti-Server

type falscherServer struct {
	c    *net.UDPConn
	mu   sync.Mutex
	s    *strang
	an   *net.UDPAddr
	da   []nachricht
	sagt func(s *falscherServer, n nachricht)
}

func starteFalschen(t *testing.T, sagt func(*falscherServer, nachricht)) *falscherServer {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	x := &falscherServer{c: c, sagt: sagt}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 2000)
		for {
			n, an, err := c.ReadFromUDP(b)
			if err != nil {
				return
			}
			x.mu.Lock()
			if x.an == nil || x.an.String() != an.String() {
				x.an = an
				x.s = neuerStrang(true, 512, 64, maxHinaus, time.Now(), func(p []byte) { c.WriteToUDP(p, an) })
				x.s.melde(time.Now())
			}
			for _, n := range x.s.nimm(b[:n], time.Now()) {
				x.da = append(x.da, n)
				x.sagt(x, n)
			}
			x.s.takt(time.Now())
			x.mu.Unlock()
		}
	}()
	return x
}
func (x *falscherServer) sende(n nachricht) { x.s.sende(n, time.Now()) }

func freundlich(x *falscherServer, n nachricht) {
	switch binary.BigEndian.Uint16(n.b) {
	case tsInit:
		x.sende(hallo(4))
	case tsErstesSRP:
		x.sende(ja)
		x.sende(chat(0, "Willkommen"))
		x.sende(nachricht{2, true, satz(0x38, bytes.Repeat([]byte("medien"), 200_000))})
	}
}

type gast struct {
	mu   sync.Mutex
	s    *strang
	da   []nachricht
	ende chan Ende
	si   *Sitzung
}

func (g *gast) tu(f func()) { g.mu.Lock(); defer g.mu.Unlock(); f() }
func (g *gast) hat(t uint16) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, n := range g.da {
		if binary.BigEndian.Uint16(n.b) == t {
			return true
		}
	}
	return false
}
func warte(t *testing.T, was string, f func() bool) {
	t.Helper()
	for range 500 {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("kam nie:", was)
}

func starteGast(t *testing.T, v *Vermittler, id string) *gast {
	g := &gast{ende: make(chan Ende, 1)}
	raus := make(chan []byte, 10000)
	g.s = neuerStrang(false, 1400, 128, maxHerein, time.Now(), func(p []byte) { raus <- p })
	var err error
	g.si, err = v.Oeffne(context.Background(), id, Auftrag{Konto: darf("spieler-1"), Frei: func() bool { return true }, Ende: func(e Ende) { g.ende <- e },
		Raus: func(l [][]byte) {
			g.tu(func() {
				for _, p := range l {
					g.da = append(g.da, g.s.nimm(p, time.Now())...)
				}
			})
		}})
	if err != nil {
		t.Fatal(err)
	}
	halt := make(chan struct{})
	t.Cleanup(func() { close(halt); g.si.Schluss() })
	go func() {
		for {
			select {
			case p := <-raus:
				g.si.Herein([][]byte{p})
			case <-halt:
				return
			case <-time.After(20 * time.Millisecond):
				g.tu(func() { g.s.takt(time.Now()) })
			}
		}
	}()
	g.tu(func() { g.s.melde(time.Now()) })
	warte(t, "Nummer", func() (ok bool) { g.tu(func() { ok = g.s.ich != 0 }); return })
	return g
}

func ziel(x *falscherServer, r Regel) *Vermittler {
	return Neu([]Ziel{{Id: "bau", Name: "Bauwelt", Adresse: x.c.LocalAddr().String(), Intern: true, Regel: r}})
}

func TestSitzung(t *testing.T) {
	x := starteFalschen(t, freundlich)
	v := ziel(x, Regel{})
	if l := v.Erreichbar(); len(l) != 1 || !l[0].Offen || l[0].Name != "Bauwelt" {
		t.Fatal(l)
	}
	g := starteGast(t, v, "bau")
	g.tu(func() { g.s.sende(initSatz("spieler-1"), time.Now()) })
	warte(t, "HELLO", func() bool { return g.hat(tcHallo) })
	g.tu(func() { g.s.sende(erstes, time.Now()) })
	warte(t, "Medien", func() bool { return g.hat(0x38) })
	if g.hat(tcChat) {
		t.Error("Chat kam an")
	}
	g.tu(func() {
		g.s.sende(bereit, time.Now())
		g.s.sende(erstes, time.Now()) // Passwort ändern
		g.s.sende(nachricht{0, true, satz(tsChat, breit("hallo"))}, time.Now())
		g.s.sende(nachricht{0, true, satz(0x37, []byte{0, 3})}, time.Now())
	})
	warte(t, "PLAYERITEM", func() (ok bool) {
		x.mu.Lock()
		defer x.mu.Unlock()
		for _, n := range x.da {
			ok = ok || binary.BigEndian.Uint16(n.b) == 0x37
		}
		return
	})
	x.mu.Lock()
	neu := 0
	for _, n := range x.da {
		switch binary.BigEndian.Uint16(n.b) {
		case tsErstesSRP:
			neu++
		case tsChat:
			t.Error("Chat ging hinaus")
		}
	}
	x.mu.Unlock()
	if neu != 1 {
		t.Error("FIRST_SRP kam", neu, "mal an")
	}
	g.si.Schluss()
	if e := <-g.ende; e.Grund != GrundGetrennt {
		t.Error(e)
	}
	warte(t, "Abschied", func() (ok bool) {
		x.mu.Lock()
		defer x.mu.Unlock()
		return x.s.zu
	})
	if v.anzahl != 0 {
		t.Error("Platz nicht frei")
	}
}

func TestAusfallUndStumm(t *testing.T) {
	x := starteFalschen(t, freundlich)
	v := ziel(x, Regel{})
	g := starteGast(t, v, "bau")
	x.c.Close()
	if e := <-g.ende; e.Grund != GrundAusfall {
		t.Error(e)
	}
	v.probe = map[string]*probe{}
	if l := v.Erreichbar(); len(l) != 0 {
		t.Error("tot, aber gelistet:", l)
	}
	// Etwas, das antwortet, aber kein Luanti ist
	c, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer c.Close()
	go func() {
		b := make([]byte, 2000)
		for {
			n, an, err := c.ReadFromUDP(b)
			if err != nil {
				return
			}
			c.WriteToUDP(b[:n], an)
		}
	}()
	if l := Neu([]Ziel{{Id: "e", Name: "Echo", Adresse: c.LocalAddr().String(), Intern: true}}).Erreichbar(); len(l) != 0 {
		t.Error("Echo gelistet")
	}
}

func TestFremderName(t *testing.T) {
	x := starteFalschen(t, freundlich)
	g := starteGast(t, ziel(x, Regel{}), "bau")
	g.tu(func() { g.s.sende(initSatz("jemand"), time.Now()) })
	if e := <-g.ende; e.Grund != GrundFremd {
		t.Error(e)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.da) != 0 {
		t.Error("Der Name kam an")
	}
}

// Ein bösartiger Server flutet mit allem Möglichen: Die Sitzung hält und merkt sich nicht zu viel.
func TestBoeserServer(t *testing.T) {
	z := rand.New(rand.NewSource(3))
	x := starteFalschen(t, func(x *falscherServer, n nachricht) {
		for range 3000 {
			b := make([]byte, 7+z.Intn(900))
			z.Read(b)
			copy(b, []byte{0x4f, 0x45, 0x74, 0x03, 0, 1, byte(z.Intn(3)), byte(z.Intn(4))})
			x.c.WriteToUDP(b, x.an)
		}
		freundlich(x, n)
	})
	g := starteGast(t, ziel(x, Regel{}), "bau")
	g.tu(func() { g.s.sende(initSatz("spieler-1"), time.Now()) })
	select {
	case <-g.ende: // Abschied kann im Unsinn stecken
	case <-time.After(3 * time.Second):
	}
	if g.hat(tcChat) || g.hat(0x38) {
		t.Error("ohne Anmeldung kam etwas durch")
	}
}
