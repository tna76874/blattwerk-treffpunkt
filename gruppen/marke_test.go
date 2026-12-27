package gruppen

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const welt = "welt-abc"

func zettel(t string) string { return base64.StdEncoding.EncodeToString([]byte(t)) }
func (k *rohr) marke(t *testing.T, x map[string]any) meldung {
	t.Helper()
	x["t"], x["frage"] = "marke", "f"
	if x["name"] == nil {
		x["name"] = welt
	}
	k.sag(x)
	for {
		m := k.hoer(t, "marke")
		if m.Frage == "f" {
			return m
		}
	}
}

func TestMarke(t *testing.T) {
	r, datei := aufbau(t)
	jetzt := time.Now()
	var mu sync.Mutex
	r.Jetzt = func() time.Time { mu.Lock(); defer mu.Unlock(); return jetzt }
	vor := func(d time.Duration) { mu.Lock(); jetzt = jetzt.Add(d); mu.Unlock() }
	w, a, b := schluessel(1), schluessel(2), schluessel(3)
	g, err := r.Auf("lk", pub(w), zeichne(w, "auf", domain))
	if err != nil {
		t.Fatal(err)
	}
	ka, _, na := rein(t, r, w, a, g, anna)
	kb, _, nb := rein(t, r, w, b, g, ben)
	chef := func(nonce, d string, nr int64) []byte {
		return zeichne(w, "marke", domain, nonce, g, welt, fmt.Sprint(nr), d)
	}
	if m := ka.marke(t, map[string]any{"nr": 0, "marke": zettel("x")}); m.Ok || m.F != "fehlt" {
		t.Fatal("Anlegen darf nur die Leitung", m)
	}
	if m := ka.marke(t, map[string]any{"nr": 0, "marke": zettel("1"), "frei": true, "zeichen": chef(na, zettel("1"), 0)}); !m.Ok || m.Nr != 1 {
		t.Fatal(m)
	}
	// Beide nennen Nummer 1, genau einer gewinnt.
	if m := ka.marke(t, map[string]any{"nr": 1, "marke": zettel("2a")}); !m.Ok || m.Nr != 2 {
		t.Fatal(m)
	}
	if m := kb.marke(t, map[string]any{"nr": 1, "marke": zettel("2b")}); m.Ok || m.Nr != 2 || m.Marke != zettel("2a") || m.F != "alt" {
		t.Fatal(m)
	}
	// Wer führt, wird nicht verdrängt, solange er sich meldet.
	if m := kb.marke(t, map[string]any{"nr": 2, "marke": zettel("3b")}); m.Ok || m.F != "gehalten" {
		t.Fatal(m)
	}
	vor(15 * time.Second)
	if m := ka.marke(t, map[string]any{"nr": 2, "halt": true}); !m.Ok || m.Nr != 2 {
		t.Fatal(m)
	}
	if m := kb.marke(t, map[string]any{"nr": 2, "halt": true}); m.Ok {
		t.Fatal("Nur der Halter hält")
	}
	vor(15 * time.Second)
	if m := kb.marke(t, map[string]any{"nr": 2, "marke": zettel("3b")}); m.Ok {
		t.Fatal("noch gehalten")
	}
	vor(10 * time.Second)
	if m := kb.marke(t, map[string]any{"nr": 2, "marke": zettel("3b")}); !m.Ok || m.Nr != 3 {
		t.Fatal(m)
	}
	// Anna war kurz weg und schreibt mit alter Nummer: abgewiesen.
	if m := ka.marke(t, map[string]any{"nr": 2, "marke": zettel("3a")}); m.Ok || m.Marke != zettel("3b") {
		t.Fatal(m)
	}
	// Die Leitung darf immer, aber auch nur mit der jetzigen Nummer und echter Unterschrift.
	ka.sag(map[string]any{"t": "marke", "name": welt, "nr": 3, "marke": zettel("4"), "zeichen": chef(nb, zettel("4"), 3)})
	for {
		m := ka.hoerRoh(t)
		if m.T == "fehler" {
			break
		} else if m.T == "marke" && m.Nr == 4 {
			t.Fatal("falsche Unterschrift angenommen")
		}
	}
	if m := ka.marke(t, map[string]any{"nr": 3, "marke": zettel("4"), "frei": true, "zeichen": chef(na, zettel("4"), 3)}); !m.Ok || m.Nr != 4 {
		t.Fatal(m)
	}
	// Wer eine Marke gesetzt hat, steht nirgends auf der Platte.
	if b, _ := os.ReadFile(datei); !strings.Contains(string(b), zettel("4")) || strings.Contains(string(b), anna) || strings.Contains(string(b), ben) {
		t.Fatal("unerwartet gespeichert", string(b))
	}
	// Nach einem Neustart gilt dieselbe Nummer.
	r2, err := Oeffne(datei, domain)
	if err != nil {
		t.Fatal(err)
	}
	kc, _, nc := rein(t, r2, w, b, g, ben)
	if m := kc.marke(t, map[string]any{"nr": -1}); m.Nr != 4 || m.Marke != zettel("4") || m.Id != "" {
		t.Fatal(m)
	}
	if m := kc.marke(t, map[string]any{"nr": 4, "marke": "", "zeichen": chef(nc, "", 4)}); !m.Ok || m.Nr != 0 {
		t.Fatal(m)
	}
	if m := kc.marke(t, map[string]any{"nr": -1}); m.Nr != 0 {
		t.Fatal(m)
	}
}

func (k *rohr) hoerRoh(t *testing.T) (m meldung) {
	t.Helper()
	select {
	case b := <-k.her:
		_ = json.Unmarshal(b, &m)
	case <-time.After(3 * time.Second):
		t.Fatal("keine Antwort")
	}
	return
}

// Viele wollen zugleich: Jede Nummer bekommt genau einer.
func TestMarkeWettlauf(t *testing.T) {
	r, _ := aufbau(t)
	w := schluessel(1)
	g, _ := r.Auf("lk", pub(w), zeichne(w, "auf", domain))
	k, _, n := rein(t, r, w, schluessel(9), g, "leitung890123456")
	k.marke(t, map[string]any{"nr": 0, "marke": zettel("0"), "frei": true, "zeichen": zeichne(w, "marke", domain, n, g, welt, "0", zettel("0"))})
	var wg sync.WaitGroup
	var mu sync.Mutex
	sieger := map[int64]int{}
	for i := range 6 {
		kk, _, _ := rein(t, r, w, schluessel(byte(20+i)), g, fmt.Sprintf("mitglied%08d", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			nr := int64(1)
			for range 40 {
				m := kk.marke(t, map[string]any{"nr": nr, "marke": zettel(fmt.Sprint(i, nr)), "frei": true})
				if m.Ok {
					mu.Lock()
					sieger[m.Nr]++
					mu.Unlock()
				}
				nr = m.Nr
			}
		}()
	}
	go func() {
		for range k.her {
		}
	}()
	wg.Wait()
	if len(sieger) < 40 {
		t.Fatal("zu wenig ging durch", len(sieger))
	}
	for nr, n := range sieger {
		if n != 1 {
			t.Fatal("zwei Sieger bei", nr)
		}
	}
}
