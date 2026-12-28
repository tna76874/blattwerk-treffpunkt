package gruppen

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/luanti"
)

func um(t *testing.T, wann string) time.Time {
	t.Helper()
	ort, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	z, err := time.ParseInLocation("2006-01-02 15:04", wann, ort)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

func TestSpielzeitRechnen(t *testing.T) {
	const zone = "Europe/Berlin"
	schule := []zeitfenster{{1, 14 * 60, 16 * 60}, {5, 22 * 60, 1440}, {6, 0, 60}, {0, 60, 5 * 60}}
	for _, f := range []struct {
		name  string
		z     *zeiten
		h     heute
		wann  string
		rest  int
		grund string
	}{
		{"keine Regel", nil, heute{Sekunden: 9999}, "2027-01-04 12:00", -1, ""},
		{"nur Zone", &zeiten{Zone: zone}, heute{}, "2027-01-04 12:00", -1, ""},
		{"vor dem Fenster", &zeiten{Zone: zone, Fenster: schule}, heute{}, "2027-01-04 13:59", 0, "fenster"},
		{"im Fenster", &zeiten{Zone: zone, Fenster: schule}, heute{}, "2027-01-04 15:00", 3600, "fenster"},
		{"am Ende", &zeiten{Zone: zone, Fenster: schule}, heute{}, "2027-01-04 16:00", 0, "fenster"},
		{"über Mitternacht", &zeiten{Zone: zone, Fenster: schule}, heute{}, "2027-01-08 23:00", 2 * 3600, "fenster"},
		{"Uhr wird vorgestellt", &zeiten{Zone: zone, Fenster: schule}, heute{}, "2027-03-28 01:30", 5 * 1800, "fenster"},
		{"Tageszeit", &zeiten{Zone: zone, Minuten: 30}, heute{Sekunden: 600}, "2027-01-04 12:00", 1200, "tag"},
		{"persönlich weniger", &zeiten{Zone: zone, Minuten: 30, Person: map[string]int{ben: 5}}, heute{Sekunden: 600}, "2027-01-04 12:00", 0, "tag"},
		{"persönlich ohne Grenze", &zeiten{Zone: zone, Minuten: 30, Person: map[string]int{ben: 0}}, heute{Sekunden: 6000}, "2027-01-04 12:00", -1, ""},
		{"erste Runde frei", &zeiten{Zone: zone, Aufgaben: 10, Je: 20}, heute{}, "2027-01-04 12:00", 1200, "aufgaben"},
		{"zuerst üben", &zeiten{Zone: zone, Aufgaben: 10, Je: 20, Zuerst: true}, heute{Aufgaben: 9}, "2027-01-04 12:00", 0, "aufgaben"},
		{"geübt", &zeiten{Zone: zone, Aufgaben: 10, Je: 20, Zuerst: true}, heute{Aufgaben: 10, Sekunden: 60}, "2027-01-04 12:00", 1140, "aufgaben"},
		{"das Engste gilt", &zeiten{Zone: zone, Aufgaben: 10, Je: 20, Minuten: 10, Fenster: schule}, heute{}, "2027-01-04 15:58", 120, "fenster"},
	} {
		if a := f.z.steht(ben, f.h, um(t, f.wann)); a.Rest != f.rest || a.Grund != f.grund {
			t.Errorf("%s: %+v", f.name, a)
		}
	}
	if a := (&zeiten{Zone: zone, Fenster: schule}).steht(ben, heute{}, um(t, "2027-01-04 17:00")); a.Wieder != um(t, "2027-01-08 22:00").UnixMilli() {
		t.Error("nächstes Fenster", time.UnixMilli(a.Wieder))
	}
	// So viele Aufgaben, wie angekündigt sind, reichen auch.
	z := &zeiten{Zone: zone, Aufgaben: 7, Je: 10}
	for _, h := range []heute{{Sekunden: 600}, {Sekunden: 600, Aufgaben: 3}, {Sekunden: 4000, Aufgaben: 8}, {Sekunden: 1200}} {
		a := z.steht(ben, h, um(t, "2027-01-04 12:00"))
		davor, danach := h, h
		davor.Aufgaben += a.Fehlen - 1
		danach.Aufgaben += a.Fehlen
		if x, y := z.steht(ben, davor, um(t, "2027-01-04 12:00")), z.steht(ben, danach, um(t, "2027-01-04 12:00")); a.Rest != 0 || x.Rest != 0 || y.Rest == 0 {
			t.Error(h, a, x, y)
		}
	}
	for _, roh := range []string{`{}`, `{"zone":"Local"}`, `{"zone":"../../etc/passwd"}`, `{"zone":"Europe/Berlin","minuten":-1}`, `{"zone":"Europe/Berlin","aufgaben":5}`, `{"zone":"Europe/Berlin","fenster":[{"tag":7,"von":0,"bis":5}]}`, `{"zone":"Europe/Berlin","fenster":[{"tag":1,"von":9,"bis":5}]}`} {
		var x zeiten
		if json.Unmarshal([]byte(roh), &x); x.ok() == nil {
			t.Error("angenommen:", roh)
		}
	}
}

func TestAufgabenNichtSchnellerAlsEinMensch(t *testing.T) {
	h, j := &heute{}, um(t, "2027-01-04 12:00")
	if h.melde(400, j); h.Aufgaben != maxAufVorrat {
		t.Error(h.Aufgaben)
	}
	if h.melde(400, j.Add(time.Minute)); h.Aufgaben != maxAufVorrat+10 {
		t.Error(h.Aufgaben)
	}
	if h.melde(3, j.Add(time.Hour)); h.Aufgaben != maxAufVorrat+10 {
		t.Error("weniger geworden", h.Aufgaben)
	}
}

func TestSpielzeitTrennt(t *testing.T) {
	r, datei := aufbau(t)
	var mu sync.Mutex
	jetzt := um(t, "2027-01-04 14:00")
	r.Jetzt = func() time.Time { mu.Lock(); defer mu.Unlock(); return jetzt }
	w, a, b := schluessel(1), schluessel(2), schluessel(3)
	g, _ := r.Auf("lehrer", pub(w), zeichne(w, "auf", domain))
	chef, _, nonce := rein(t, r, w, a, g, anna)
	kind, _, _ := rein(t, r, w, b, g, ben)
	r.Spiele(luanti.Neu([]luanti.Ziel{{Id: "bau", Name: "Bauwelt", Adresse: horcher(t), Intern: true}}))
	setze := func(z string) meldung {
		i := `{"server":"bau","an":true,"zeiten":` + z + `}`
		chef.sag(map[string]any{"t": "luanti", "was": "setze", "inhalt": i, "zeichen": zeichne(w, "luanti", domain, nonce, g, "setze", i)})
		return chef.antwort(t, "setze")
	}
	if m := setze(`{"zone":"Mond"}`); m.Ok {
		t.Error("Unsinn angenommen")
	}
	if m := setze(`{"zone":"Europe/Berlin","aufgaben":10,"je":20}`); !m.Ok || !strings.Contains(string(m.D), `"zeiten":true`) {
		t.Fatal(m)
	}
	auf := func(k *rohr, x map[string]any) meldung {
		x["t"], x["was"], x["frage"] = "luanti", "auf", "1"
		k.sag(x)
		return k.antwort(t, "auf")
	}
	zeit := func(n int) (x auskunft) {
		kind.sag(map[string]any{"t": "luanti", "was": "zeit", "frage": "z", "nr": n})
		m := kind.antwort(t, "zeit")
		if json.Unmarshal(m.D, &x); !m.Ok {
			t.Fatal(m)
		}
		return
	}
	if m := auf(kind, map[string]any{}); !m.Ok {
		t.Fatal(m)
	}
	if m := auf(chef, map[string]any{"zeichen": zeichne(w, "luanti", domain, nonce, g, "auf")}); !m.Ok {
		t.Fatal(m)
	}
	r.zaehleZeit(16 * time.Minute)
	if m := kind.antwort(t, "zeit"); !strings.Contains(string(m.D), `"rest":240`) {
		t.Error("kein Hinweis vor Schluss", string(m.D))
	}
	r.zaehleZeit(4 * time.Minute)
	if m := kind.antwort(t, "zeit"); !strings.Contains(string(m.D), `"rest":0`) {
		t.Error(string(m.D))
	}
	kind.antwort(t, "zu")
	if len(r.alle[g].spieler) != 1 {
		t.Error("Die Leitung hat keine Grenze", len(r.alle[g].spieler))
	}
	if m := auf(kind, map[string]any{}); m.Ok || !strings.Contains(string(m.D), `"fehlen":10`) {
		t.Error("ohne Aufgaben weitergespielt", m)
	}
	if x := zeit(9); x.Rest != 0 || x.Fehlen != 1 {
		t.Error(x)
	}
	r.SichereZeiten()
	if r2, err := Oeffne(datei, domain); err != nil || r2.alle[g].Heute[ben].Sekunden != 1200 || r2.alle[g].Heute[ben].Aufgaben != 9 {
		t.Error("Ein Neustart schenkt Spielzeit", err)
	}
	if x := zeit(10); x.Rest != 1200 {
		t.Error(x)
	}
	if m := auf(kind, map[string]any{}); !m.Ok {
		t.Error(m)
	}
	kind.sag(map[string]any{"t": "luanti", "was": "zeiten"})
	if m := kind.antwort(t, "zeiten"); m.Ok {
		t.Error("Spielzeiten der anderen gehen nur die Leitung etwas an")
	}
	chef.sag(map[string]any{"t": "luanti", "was": "zeiten", "zeichen": zeichne(w, "luanti", domain, nonce, g, "zeiten")})
	if m := chef.antwort(t, "zeiten"); !strings.Contains(string(m.D), `"`+ben+`":{"rest":1200`) {
		t.Error(string(m.D))
	}
	mu.Lock()
	jetzt = um(t, "2027-01-05 00:01")
	mu.Unlock()
	if x := zeit(0); x.Gespielt != 0 || x.Aufgaben != 0 || x.Rest != 1200 {
		t.Error("neuer Tag", x)
	}
}
