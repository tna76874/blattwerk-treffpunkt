package gruppen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func umzugServer(t *testing.T) (*Server, func() *rohr, string) {
	t.Helper()
	d := filepath.Join(t.TempDir(), "gruppen.json")
	s, err := Oeffne(d, domain)
	if err != nil {
		t.Fatal(err)
	}
	return s, func() *rohr {
		k := &rohr{hin: make(chan []byte, 50), her: make(chan []byte, 50), zu: make(chan struct{}), echt: true}
		go s.Bediene(k)
		t.Cleanup(func() { k.Schliesse() })
		k.hoer(t, "frage")
		return k
	}, d
}

type zug map[string]any

func will(t *testing.T, k *rohr, was string) meldung {
	t.Helper()
	m := k.hoer(t, "umzug")
	if m.Was != was {
		t.Fatalf("erwartet %s, bekam %s", was, m.Was)
	}
	return m
}

// abgelehnt wartet auf „nein“ und das Ende der Verbindung.
func abgelehnt(t *testing.T, k *rohr) {
	t.Helper()
	for {
		select {
		case b := <-k.her:
			var m meldung
			json.Unmarshal(b, &m)
			if m.T == "nein" {
				return
			}
		case <-time.After(4 * time.Second):
			t.Fatal("wurde nicht abgelehnt")
		}
	}
}

func TestUmzug(t *testing.T) {
	s, neu, datei := umzugServer(t)
	alt := neu()
	alt.sag(zug{"t": "umzug", "was": "auf"})
	tuer := will(t, alt, "tuer").Id
	if len(tuer) != umzugTuerlaenge {
		t.Fatal(tuer)
	}
	handy := neu()
	handy.sag(zug{"t": "umzug", "was": "an", "id": tuer})
	will(t, handy, "da")
	will(t, alt, "da")
	handy.sag(zug{"t": "umzug", "was": "p", "d": "hin"})
	if d := string(will(t, alt, "p").D); d != `"hin"` {
		t.Fatal(d)
	}
	alt.sag(zug{"t": "umzug", "was": "p", "d": "her"})
	if d := string(will(t, handy, "p").D); d != `"her"` {
		t.Fatal(d)
	}
	dritter := neu() // solange eines da ist, kommt kein zweites dazu
	dritter.sag(zug{"t": "umzug", "was": "an", "id": tuer})
	abgelehnt(t, dritter)
	alt.sag(zug{"t": "umzug", "was": "raus"})
	abgelehnt(t, handy)
	alt.Schliesse()
	for i := 0; ; i++ {
		s.mu.Lock()
		n := len(s.umzuege)
		s.mu.Unlock()
		if n == 0 {
			break
		}
		if i > 100 {
			t.Fatal("die Tür ist noch da")
		}
		time.Sleep(20 * time.Millisecond)
	}
	spaet := neu()
	spaet.sag(zug{"t": "umzug", "was": "an", "id": tuer})
	abgelehnt(t, spaet)
	if _, err := os.Stat(datei); err == nil {
		t.Fatal("vom Umzug steht etwas auf der Platte")
	}
}

func TestUmzugVersuche(t *testing.T) {
	_, neu, _ := umzugServer(t)
	alt := neu()
	alt.sag(zug{"t": "umzug", "was": "auf"})
	tuer := will(t, alt, "tuer").Id
	for range umzugGaeste {
		k := neu()
		k.sag(zug{"t": "umzug", "was": "an", "id": tuer})
		will(t, k, "da")
		will(t, alt, "da")
		alt.sag(zug{"t": "umzug", "was": "raus"})
		abgelehnt(t, k)
	}
	k := neu()
	k.sag(zug{"t": "umzug", "was": "an", "id": tuer})
	abgelehnt(t, k)
}

// Wer umzieht, hat keinen Ausweis und kommt damit in keine Gruppe und an keine Tür.
func TestUmzugKommtNirgendsHinein(t *testing.T) {
	s, neu, _ := umzugServer(t)
	k := neu()
	k.sag(zug{"t": "umzug", "was": "auf"})
	will(t, k, "tuer")
	k.sag(zug{"t": "hallo", "gruppe": "x", "id": "0123456789abcdef"})
	abgelehnt(t, k)
	if s.Offene() != 0 {
		t.Fatal("Gruppe?")
	}
	k = neu()
	k.sag(zug{"t": "umzug", "was": "p", "d": "ins Leere"})
	select {
	case <-k.zu:
	case <-time.After(8 * time.Second):
		t.Fatal("bleibt offen")
	}
}

// Ein Gerät, das nicht mitliest, füllt den Speicher nicht: weder während des Umzugs noch danach.
func TestUmzugHaeltKeinenSpeicherFest(t *testing.T) {
	s, _, _ := umzugServer(t)
	vorher := belegt()
	for range 15 {
		alt, neu := &rohr{hin: make(chan []byte), her: make(chan []byte, 3), zu: make(chan struct{}), echt: true}, &rohr{hin: make(chan []byte), her: make(chan []byte, 50), zu: make(chan struct{}), echt: true}
		go s.Bediene(alt)
		alt.hoer(t, "frage")
		alt.sag(zug{"t": "umzug", "was": "auf"})
		tuer := will(t, alt, "tuer").Id
		go s.Bediene(neu)
		neu.hoer(t, "frage")
		neu.sag(zug{"t": "umzug", "was": "an", "id": tuer})
		will(t, neu, "da")
		will(t, alt, "da")
		for i := 0; i < 12; i++ { // alt liest nicht mehr
			b, _ := json.Marshal(zug{"t": "umzug", "was": "p", "d": strings.Repeat("x", 1_000_000)})
			select {
			case neu.hin <- b:
			case <-neu.zu:
				i = 99
			case <-time.After(3 * time.Second):
				i = 99
			}
		}
		alt.Schliesse()
		neu.Schliesse()
	}
	for range 100 {
		s.mu.Lock()
		n := len(s.umzuege)
		s.mu.Unlock()
		if n == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(3 * time.Second) // so lange wartet das Rohr der Tests auf einen Leser
	if n := belegt() - vorher; n > 5_000_000 {
		t.Errorf("%d Bytes bleiben belegt", n)
	}
}

func belegt() int64 {
	var m runtime.MemStats
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&m)
	return int64(m.HeapAlloc)
}
