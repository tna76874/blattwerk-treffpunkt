package gruppen

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

// horcher ist ein Anschluss, an dem ein Luanti-Server sitzen könnte. Er antwortet mit einer Nummer, mehr braucht es hier nicht.
func horcher(t *testing.T) string {
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		b := make([]byte, 2000)
		for {
			n, an, err := c.ReadFromUDP(b)
			if err != nil {
				return
			}
			if n > 10 && binary.BigEndian.Uint16(b[4:]) == 0 {
				c.WriteToUDP([]byte{0x4f, 0x45, 0x74, 0x03, 0, 1, 0, 3, 0xff, 0xdc, 0, 1, 0, 9}, an)
			}
			if n > 10 && b[7] == 1 && b[8] == 0 && b[9] == 2 { // INIT: mit HELLO antworten
				c.WriteToUDP([]byte{0x4f, 0x45, 0x74, 0x03, 0, 1, 0, 3, 0xff, 0xdd, 1, 0, 2, 29, 0, 0, 0, 54, 0, 0, 0, 4, 0, 0}, an)
			}
		}
	}()
	return c.LocalAddr().String()
}

func (k *rohr) antwort(t *testing.T, was string) meldung {
	t.Helper()
	for {
		if m := k.hoer(t, "luanti"); m.Was == was {
			return m
		}
	}
}

func TestLuantiServerStumm(t *testing.T) {
	r, _ := aufbau(t)
	w, a := schluessel(1), schluessel(2)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	chef, _, nonce := rein(t, r, w, a, g, anna)
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}) // hört zu und sagt nichts
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r.Spiele(luanti.Neu([]luanti.Ziel{{Id: "bau", Name: "Bauwelt", Adresse: c.LocalAddr().String(), Intern: true}}))
	ein := `{"server":"bau","an":true}`
	chef.sag(map[string]any{"t": "luanti", "was": "setze", "inhalt": ein, "zeichen": zeichne(w, "luanti", domain, nonce, g, "setze", ein)})
	chef.antwort(t, "setze")
	chef.sag(map[string]any{"t": "luanti", "was": "auf", "frage": "1"})
	time.Sleep(time.Second) // die Probe dauert so lange wie hoer wartet
	if m := chef.antwort(t, "auf"); m.Ok || m.F != luanti.ErrStumm.Error() {
		t.Error(m)
	}
}

func TestLuantiServer(t *testing.T) {
	r, datei := aufbau(t)
	w, a, b := schluessel(1), schluessel(2), schluessel(3)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	chef, _, nonce := rein(t, r, w, a, g, anna)
	kind, _, nk := rein(t, r, w, b, g, ben)
	unter := func(n, was string, teile ...string) []byte {
		return zeichne(w, "luanti", append([]string{domain, n, g, was}, teile...)...)
	}
	setze := func(inhalt string) meldung {
		chef.sag(map[string]any{"t": "luanti", "was": "setze", "inhalt": inhalt, "zeichen": unter(nonce, "setze", inhalt)})
		return chef.antwort(t, "setze")
	}
	auf := func(k *rohr, frage string) meldung {
		k.sag(map[string]any{"t": "luanti", "was": "auf", "frage": frage})
		return k.antwort(t, "auf")
	}
	if m := auf(kind, "1"); m.Ok || m.F != keinLuanti {
		t.Fatal("ohne Freigaben", m)
	}
	r.Spiele(luanti.Neu([]luanti.Ziel{{Id: "bau", Name: "Bauwelt", Adresse: horcher(t), Intern: true}}))
	if m := auf(kind, "2"); m.Ok || m.F != ausgeschaltet || m.Frage != "2" {
		t.Fatal("anfangs aus", m)
	}
	ein := `{"server":"bau","an":true,"konten":{"` + ben + `":{"name":"spieler-1","neu":true}}}`
	// Weder ohne noch mit der Unterschrift einer anderen Verbindung, eines anderen Inhalts oder eines fremden Schlüssels.
	for _, z := range [][]byte{nil, unter("alt", "setze", ein), unter(nk, "setze", "{}"), unter(nk, "raus", ein), zeichne(b, "luanti", domain, nk, g, "setze", ein)} {
		kind.sag(map[string]any{"t": "luanti", "was": "setze", "inhalt": ein, "zeichen": z})
		if m := kind.antwort(t, "setze"); m.Ok || m.F != nurLeitung {
			t.Fatal("ohne Unterschrift eingeschaltet", m)
		}
	}
	for _, was := range []string{"liste", "spielt", "raus"} {
		kind.sag(map[string]any{"t": "luanti", "was": was, "ids": []string{ben}})
		if m := kind.antwort(t, was); m.Ok {
			t.Error(was, "ohne Unterschrift")
		}
	}
	if m := setze(`{"server":"fremd","an":true}`); m.Ok {
		t.Error("nicht freigegebener Server")
	}
	if m := setze(`{"server":"bau","an":true,"konten":{"x":{"name":"zwei Worte"}}}`); m.Ok {
		t.Error("unbrauchbarer Name")
	}
	if m := setze(ein); !m.Ok {
		t.Fatal(m)
	}
	if roh, _ := os.ReadFile(datei); strings.Contains(string(roh), "spieler-1") || !strings.Contains(string(roh), `"spiel"`) {
		t.Error("Der Benutzername steht in der Datei, oder der Stand fehlt")
	}
	m := auf(kind, "3")
	if !m.Ok || m.Nr == 0 {
		t.Fatal(m)
	}
	kind.sag(map[string]any{"t": "luanti", "was": "p", "nr": m.Nr, "p": [][]byte{{0x4f, 0x45, 0x74, 0x03, 0, 0, 0, 3, 0xff, 0xdc, 1, 0, 0}}})
	if p := kind.antwort(t, "p"); len(p.P) == 0 || p.Nr != m.Nr {
		t.Error("kein Paket zurück", p)
	}
	chef.sag(map[string]any{"t": "luanti", "was": "liste", "zeichen": unter(nonce, "liste")})
	if x := chef.antwort(t, "liste"); !strings.Contains(string(x.D), ben) || !strings.Contains(string(x.D), `"name":"Bauwelt","offen":true`) || strings.Contains(string(x.D), "127.0.0.1") {
		t.Error(string(x.D))
	}
	chef.sag(map[string]any{"t": "luanti", "was": "spielt", "zeichen": unter(nonce, "spielt")})
	if x := chef.antwort(t, "spielt"); string(x.D) != `{"spielt":["`+ben+`"]}` {
		t.Error(string(x.D))
	}
	chef.sag(map[string]any{"t": "luanti", "was": "raus", "ids": []string{ben}, "zeichen": unter(nonce, "raus", ben)})
	if z := kind.antwort(t, "zu"); z.F != luanti.GrundGetrennt || z.Nr != m.Nr {
		t.Error(z)
	}
	if m := auf(kind, "4"); !m.Ok { // nur getrennt, nicht gesperrt
		t.Fatal(m)
	}
	setze(ein) // dasselbe noch einmal stört niemanden
	bis, _ := json.Marshal(time.Now().Add(time.Hour).UnixMilli())
	if m := setze(`{"server":"bau","an":true,"weg":{"` + ben + `":` + string(bis) + `},"konten":{"` + ben + `":{"name":"spieler-1","neu":true}}}`); !m.Ok {
		t.Fatal(m)
	}
	kind.antwort(t, "zu")
	if m := auf(kind, "5"); m.Ok {
		t.Error("gesperrt und trotzdem drin")
	}
	r.Jetzt = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if m := auf(kind, "6"); !m.Ok {
		t.Error("Die Auszeit ist um", m)
	}
	r2, err := Oeffne(datei, domain) // gilt auch nach einem Neustart
	if err != nil || r2.alle[g].Spiel == nil || !r2.alle[g].Spiel.An {
		t.Error("vergessen", err)
	}
	if m := setze(`{"server":"bau","an":false}`); !m.Ok {
		t.Error(m)
	}
	kind.antwort(t, "zu")
	if m := auf(kind, "7"); m.Ok {
		t.Error("ausgeschaltet und trotzdem drin")
	}
	setze(ein)
	for i := range 12 {
		if m = auf(kind, "8"); !m.Ok && i < 9 {
			t.Fatal(i, m)
		}
	}
	if m.Ok {
		t.Error("beliebig viele Versuche")
	}
	r.Spiele(luanti.Neu(nil))
	if r.PruefeSpiele(); len(r.alle[g].spieler) != 0 {
		t.Error("Freigabe weg, Sitzung nicht")
	}
}

func TestNurDieLeitungHeisstLeitung(t *testing.T) {
	for _, n := range []string{"Leitung-", "Leitung-ab3", "leitung-ab3", "LEITUNG-x"} {
		if darfHeissen(n, false) || !darfHeissen(n, true) {
			t.Error(n)
		}
	}
	for _, n := range []string{"Otter-ab3", "Leitung", "Leitungen", "x"} {
		if !darfHeissen(n, false) {
			t.Error(n)
		}
	}
}
