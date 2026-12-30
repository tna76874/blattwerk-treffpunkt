package gruppen

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const domain = "server.example"

type rohr struct {
	hin, her chan []byte
	zu       chan struct{}
	echt     bool
}

func (k *rohr) Echt() bool { return k.echt }

func (k *rohr) Lies() ([]byte, error) {
	select {
	case b := <-k.hin:
		return b, nil
	case <-k.zu:
		return nil, io.EOF
	}
}
func (k *rohr) Schreib(b []byte) error {
	select {
	case k.her <- b:
		return nil
	case <-time.After(2 * time.Second):
		return io.ErrClosedPipe
	}
}
func (k *rohr) Schliesse() error {
	select {
	case <-k.zu:
	default:
		close(k.zu)
	}
	return nil
}

func (k *rohr) sag(x any) { b, _ := json.Marshal(x); k.hin <- b }
func (k *rohr) hoer(t *testing.T, art string) meldung {
	t.Helper()
	for {
		select {
		case b := <-k.her:
			var m meldung
			json.Unmarshal(b, &m)
			if m.T == art {
				return m
			}
			if m.T == "nein" || m.T == "fehler" {
				t.Fatalf("erwartet %s, bekam %s: %s", art, m.T, m.F)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s kam nicht", art)
		}
	}
}

func schluessel(b byte) ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(bytes.Repeat([]byte{b}, 32))
}
func zeichne(k ed25519.PrivateKey, zweck string, teile ...string) []byte {
	l := [][]byte{[]byte("blattwerk server v1 " + zweck)}
	for _, t := range teile {
		l = append(l, []byte(t))
	}
	return ed25519.Sign(k, Satz(l...))
}
func pub(k ed25519.PrivateKey) []byte { return k.Public().(ed25519.PublicKey) }

func aufbau(t *testing.T) (*Server, string) {
	datei := filepath.Join(t.TempDir(), "gruppen.json")
	r, err := Oeffne(datei, domain)
	if err != nil {
		t.Fatal(err)
	}
	return r, datei
}

func wahl(r *Server) *rohr {
	return wahlAls(r, true)
}
func wahlAls(r *Server, echt bool) *rohr {
	k := &rohr{make(chan []byte), make(chan []byte, 100), make(chan struct{}), echt}
	go r.Bediene(k)
	return k
}

func hallo(wurzel, ich ed25519.PrivateKey, g, id, nonce string) map[string]any {
	return map[string]any{"t": "hallo", "gruppe": g, "id": id, "pub": pub(ich), "pass": zeichne(wurzel, "pass", g, id, string(pub(ich))), "zeichen": zeichne(ich, "beweis", domain, nonce, g, id)}
}
func rein(t *testing.T, r *Server, wurzel, ich ed25519.PrivateKey, g, id string) (*rohr, meldung, string) {
	t.Helper()
	k := wahl(r)
	n := k.hoer(t, "frage").Nonce
	k.sag(hallo(wurzel, ich, g, id, n))
	return k, k.hoer(t, "da"), n
}

const anna, ben = "anna567890123456", "ben4567890123456"

// Dieselben Werte rechnet blattwerk/tests/gruppe.test.ts.
func TestPruefwerte(t *testing.T) { // Dieselben Werte rechnet blattwerk/tests/gruppe.test.ts.
	w := schluessel(7)
	if g, z := Kennung(pub(w)), hex.EncodeToString(zeichne(w, "pass", "G", "i", "ä"))[:32]; g != "tQo_mT4EdSpMvfI_oNqUyw" || z != "9f1f63579c68455a8f7086422b21fca7" {
		t.Fatal(g, z)
	}
}

func TestVermittelt(t *testing.T) {
	r, _ := aufbau(t)
	w, a, b := schluessel(1), schluessel(2), schluessel(3)
	g, err := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	if err != nil {
		t.Fatal(err)
	}
	ka, da, _ := rein(t, r, w, a, g, anna)
	kb, db, _ := rein(t, r, w, b, g, ben)
	if len(db.Wer) != 1 || db.Wer[0].Id != anna || ka.hoer(t, "kommt").Id != ben {
		t.Fatal("Anwesende stimmen nicht")
	}
	kb.sag(map[string]any{"t": "an", "an": da.Nr, "d": "geheim"})
	if m := ka.hoer(t, "von"); m.Nr != db.Nr || string(m.D) != `"geheim"` {
		t.Fatal("Paket stimmt nicht", m)
	}
	kb.Schliesse()
	if ka.hoer(t, "geht").Nr != db.Nr {
		t.Fatal("Abgang fehlt")
	}
}

func TestOhnePassKeinEinlass(t *testing.T) {
	r, _ := aufbau(t)
	w, a, fremd := schluessel(1), schluessel(2), schluessel(9)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	faelle := map[string]func(string) map[string]any{
		"selbst gemachter Pass": func(n string) map[string]any { return hallo(fremd, a, g, anna, n) },
		"fremde Nonce":          func(string) map[string]any { return hallo(w, a, g, anna, "alt") },
		"Pass von jemand anderem": func(n string) map[string]any {
			h := hallo(w, a, g, anna, n)
			h["zeichen"] = zeichne(fremd, "beweis", domain, n, g, anna)
			return h
		},
		"andere Kennung": func(n string) map[string]any {
			h := hallo(w, a, g, anna, n)
			h["id"], h["zeichen"] = ben, zeichne(a, "beweis", domain, n, g, ben)
			return h
		},
		"anderer Server": func(n string) map[string]any {
			h := hallo(w, a, g, anna, n)
			h["zeichen"] = zeichne(a, "beweis", "boese.example", n, g, anna)
			return h
		},
		"ohne hallo": func(string) map[string]any { return map[string]any{"t": "an", "an": 1, "d": 1} },
	}
	for name, f := range faelle {
		k := wahl(r)
		k.sag(f(k.hoer(t, "frage").Nonce))
		if k.hoer2(t); r.Liste("lehrer", false)[0].Da != 0 {
			t.Error(name, "kam herein")
		}
	}
}

func (k *rohr) hoer2(t *testing.T) {
	t.Helper()
	select {
	case b := <-k.her:
		if !bytes.Contains(b, []byte(`"t":"nein"`)) {
			t.Fatalf("erwartet nein, bekam %s", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("keine Antwort")
	}
}

func TestAuf(t *testing.T) {
	r, _ := aufbau(t)
	w := schluessel(1)
	if _, err := r.Auf("dieb", pub(w), zeichne(schluessel(2), "auf", domain)); err == nil {
		t.Error("fremder Schlüssel wurde angenommen")
	}
	if _, err := r.Auf("dieb", pub(w), zeichne(w, "auf", "anderswo.example")); err == nil {
		t.Error("Unterschrift für ein anderer Server wurde angenommen")
	}
	g, err := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	if err != nil {
		t.Fatal(err)
	}
	if h, err := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain)); err != nil || h != g {
		t.Error("noch einmal öffnen muss gehen")
	}
	if len(r.Liste("anderer", false)) != 0 || len(r.Liste("anderer", true)) != 1 {
		t.Error("Liste zeigt das Falsche")
	}
}

func TestLoeschenErreichtAlle(t *testing.T) {
	for _, weg := range []string{"lehrer", "lehrer mit quittung", "aufsicht", "schluessel"} {
		t.Run(weg, func(t *testing.T) {
			r, x := aufbau(t)
			w, a := schluessel(1), schluessel(2)
			g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
			k, _, n := rein(t, r, w, a, g, anna)
			if r.Loesche("fremder", false, g, nil) == nil {
				t.Fatal("Fremde dürfen nicht löschen")
			}
			quittung, endgueltig := append(slices.Clone(pub(w)), zeichne(w, "geloescht", g)...), strings.Contains("lehrer mit quittung schluessel", weg) && weg != "lehrer"
			for _, q := range [][]byte{quittung[:40], append(slices.Clone(pub(a)), zeichne(a, "geloescht", g)...), append(slices.Clone(pub(w)), zeichne(w, "geloescht", "andere")...)} {
				if r.Loesche("lehrer", false, g, q) == nil {
					t.Fatal("falsche Quittung angenommen")
				}
			}
			k.sag(map[string]any{"t": "loesche", "zeichen": zeichne(a, "loesche", domain, n, g)})
			if m := <-k.her; !bytes.Contains(m, []byte("fehler")) {
				t.Fatal("Ein Mitglied konnte löschen", string(m))
			}
			switch weg {
			case "lehrer":
				r.Loesche("lehrer", false, g, nil)
			case "lehrer mit quittung":
				r.Loesche("lehrer", false, g, quittung)
			case "aufsicht":
				r.Loesche("chefin", true, g, nil)
			case "schluessel":
				k.sag(map[string]any{"t": "loesche", "zeichen": zeichne(w, "loesche", domain, n, g), "quittung": quittung})
			}
			stimmt := func(q []byte) {
				t.Helper()
				if endgueltig != bytes.Equal(q, quittung) || !endgueltig && q != nil {
					t.Errorf("Quittung %x", q)
				}
			}
			stimmt(k.hoer(t, "geloescht").Quittung)
			r2, err := Oeffne(x, domain) // nach einem Neustart
			if err != nil {
				t.Fatal(err)
			}
			if r2.Stand(g) != "weg" || r2.Stand("nie gehoert") != "unbekannt" {
				t.Fatal("Stand stimmt nicht")
			}
			spaet := wahl(r2)
			spaet.sag(hallo(w, a, g, anna, spaet.hoer(t, "frage").Nonce))
			stimmt(spaet.hoer(t, "geloescht").Quittung)
			nur := wahl(r2)
			nur.hoer(t, "frage")
			nur.sag(map[string]any{"t": "stand", "gruppe": g})
			stimmt(nur.hoer(t, "stand").Quittung)
			if y := r2.alle[g]; y.Pub != nil || (y.Wer != "") != (weg == "lehrer") || y.Gesperrt != nil {
				t.Fatal("Nach dem Löschen bleibt zu viel übrig")
			}
			// Wieder öffnen kann nur, wer selbst ohne Unterschrift geschlossen hat.
			if _, err := r2.Auf("anderer", pub(w), zeichne(w, "auf", domain)); err == nil {
				t.Fatal("Jemand anderes hat sie wieder geöffnet")
			}
			if _, err := r2.Auf("lehrer", pub(w), zeichne(w, "auf", domain)); (err == nil) != (weg == "lehrer") {
				t.Fatal("Wieder öffnen", err)
			}
		})
	}
}

func TestSperren(t *testing.T) {
	r, x := aufbau(t)
	w, a, l := schluessel(1), schluessel(2), schluessel(3)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	ka, _, na := rein(t, r, w, a, g, anna)
	kl, _, nl := rein(t, r, w, l, g, "leitung890123456")
	ka.sag(map[string]any{"t": "sperre", "ids": []string{"leitung890123456"}, "zeichen": zeichne(a, "sperre", domain, na, g, "leitung890123456")})
	kl.sag(map[string]any{"t": "sperre", "ids": []string{anna}, "zeichen": zeichne(w, "sperre", domain, nl, g, anna)})
	if kl.hoer(t, "geht").Nr == 0 {
		t.Fatal("Anna ist noch da")
	}
	r2, _ := Oeffne(x, domain)
	k := wahl(r2)
	k.sag(hallo(w, a, g, anna, k.hoer(t, "frage").Nonce))
	k.hoer2(t)
}

// Was auf der Platte steht, darf weder Paketinhalte noch die Lehrkraft verraten; auch entschlüsselt nicht.
func TestSpeichertNichtsWeiter(t *testing.T) {
	r, x := aufbau(t)
	w, a, b := schluessel(1), schluessel(2), schluessel(3)
	g, _ := r.Auf("https://oidc.example|name@schule.example", pub(w), zeichne(w, "auf", domain))
	ka, da, _ := rein(t, r, w, a, g, anna)
	kb, _, _ := rein(t, r, w, b, g, ben)
	kb.sag(map[string]any{"t": "an", "an": da.Nr, "d": "PAKETINHALT"})
	ka.hoer(t, "von")
	b2, _ := os.ReadFile(x)
	for _, s := range []string{"PAKETINHALT", "schule.example", anna, ben} {
		if bytes.Contains(b2, []byte(s)) {
			t.Errorf("%s steht in der Datei", s)
		}
	}
}

func TestLangsameWerdenGetrennt(t *testing.T) {
	r, _ := aufbau(t)
	l := neueLeitung()
	for range 20 {
		l.sag(meldung{T: "von", D: json.RawMessage(`"` + strings.Repeat("x", 1_000_000) + `"`)})
	}
	select {
	case <-l.zu:
	default:
		t.Error("Stau wird nicht begrenzt")
	}
	_ = r
}

// Mit der PIN-Nummer spricht ein Gast nur mit der Leitung, die die Tür geöffnet hat, und mit sonst niemandem.
func TestTuer(t *testing.T) {
	r, _ := aufbau(t)
	w, l, a := schluessel(1), schluessel(2), schluessel(3)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	kl, _, n := rein(t, r, w, l, g, "leitung890123456")
	ka, da, na := rein(t, r, w, a, g, anna)
	ka.sag(map[string]any{"t": "tuer", "zeichen": zeichne(a, "tuer", domain, na, g)})
	if m := <-ka.her; !bytes.Contains(m, []byte("fehler")) {
		t.Fatal("Ein Mitglied öffnet eine Tür", string(m))
	}
	auf := func(id string) string {
		kl.sag(map[string]any{"t": "tuer", "id": id, "zeichen": zeichne(w, "tuer", domain, n, g)})
		return kl.hoer(t, "tuer").Id
	}
	nr := auf("")
	if auf(nr) != nr || auf("47") != "47" {
		t.Fatal("Die gewünschte Nummer war frei")
	}
	gast := wahlAls(r, false) // über das allgemein bekannte Zertifikat
	gast.hoer(t, "frage")
	gast.sag(map[string]any{"t": "klopf", "id": "47", "d": "eins"})
	m := kl.hoer(t, "klopf")
	kl.sag(map[string]any{"t": "an", "an": m.Nr, "d": "zwei"})
	if x := gast.hoer(t, "klopf"); string(m.D) != `"eins"` || string(x.D) != `"zwei"` {
		t.Fatal(string(m.D), string(x.D))
	}
	ka.sag(map[string]any{"t": "an", "an": m.Nr, "d": "Anna kommt nicht an den Gast"})
	gast.sag(map[string]any{"t": "an", "an": da.Nr, "d": "Gast kommt nicht an Anna"})
	select {
	case <-gast.zu:
	case b := <-gast.her:
		t.Fatal("Gast bekam", string(b))
	case <-time.After(3 * time.Second):
		t.Fatal("Gast darf bleiben")
	}
	falsch := wahl(r)
	falsch.hoer(t, "frage")
	falsch.sag(map[string]any{"t": "klopf", "id": "46", "d": "x"})
	falsch.hoer2(t)
	zweiter := wahl(r)
	zweiter.hoer(t, "frage")
	zweiter.sag(map[string]any{"t": "klopf", "id": "47", "d": "x"})
	kl.hoer(t, "klopf")
	kl.sag(map[string]any{"t": "tuer", "id": "zu", "zeichen": zeichne(w, "tuer", domain, n, g)})
	zweiter.hoer2(t)
	unecht := wahlAls(r, false)
	unecht.sag(hallo(w, a, g, anna, unecht.hoer(t, "frage").Nonce))
	select {
	case <-unecht.zu:
	case b := <-unecht.her:
		t.Fatal("ohne geprüften Server herein", string(b))
	case <-time.After(3 * time.Second):
		t.Fatal("bleibt offen")
	}
}

func TestStandOhneAusweis(t *testing.T) {
	r, _ := aufbau(t)
	w := schluessel(1)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	k := wahl(r)
	k.hoer(t, "frage")
	frage := func(id, soll string) {
		k.sag(map[string]any{"t": "stand", "gruppe": id})
		if m := k.hoer(t, "stand"); m.F != soll {
			t.Error(id, m.F)
		}
	}
	frage(g, "da")
	frage("nie", "unbekannt")
	r.Loesche("lehrer", false, g, nil)
	frage(g, "weg")
}

// Wer sich nicht ausweist, darf vorher nichts Großes schicken.
func TestGrossesOhneAusweis(t *testing.T) {
	r, _ := aufbau(t)
	k := wahl(r)
	k.hoer(t, "frage")
	k.sag(map[string]any{"t": "stand", "gruppe": strings.Repeat("x", fremdPaket)})
	select {
	case <-k.zu:
	case <-time.After(3 * time.Second):
		t.Fatal("Verbindung blieb offen")
	}
}
