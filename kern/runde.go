package kern

import (
	"slices"
)

// Runde: gemeinsam oder gegeneinander üben. Aus der Saat zieht jeder Browser dieselben Aufgaben, geprüft wird dort,
// hier werden nur Punkte gezählt. Arten: battle (über Tage), live (alle zugleich, kurz), duell (zwei Personen).
type Runde struct {
	Id     string             `json:"id"`
	Art    string             `json:"art"`
	Titel  string             `json:"titel"`
	Themen []string           `json:"themen"`
	Stufe  int                `json:"stufe"` // 0: wird schwerer
	Anzahl int                `json:"anzahl"`
	Saat   string             `json:"saat"`
	Start  int64              `json:"start"`
	Ende   int64              `json:"ende"`
	Teams  int                `json:"teams"`
	Von    string             `json:"von,omitempty"`
	An     string             `json:"an,omitempty"`
	Stand  map[string]*Punkte `json:"stand"`
}

type Punkte struct {
	Team    int   `json:"team"`
	Nr      []int `json:"nr"` // je Aufgabe 0 offen, 1 richtig, 2 falsch
	Punkte  int   `json:"punkte"`
	Zuletzt int64 `json:"zuletzt"`
}

// stufeVon: Bei „wird schwerer“ kommt je ein Drittel Einstieg, Training, Knobelei.
func (x *Runde) stufeVon(nr int) int {
	if x.Stufe > 0 {
		return x.Stufe
	}
	return nr*3/x.Anzahl + 1
}

func (x *Runde) fuer(name string) bool { return x.Art != "duell" || x.Von == name || x.An == name }

func (t *Treff) neueRunde(r *raum, x Runde, minuten int) (*Runde, error) {
	x.Titel = sauberText(x.Titel, 60)
	if len(x.Themen) == 0 || len(x.Themen) > 20 {
		return nil, Nein("Wähle 1 bis 20 Themen")
	}
	for _, s := range x.Themen {
		if len(s) > 30 || s == "" {
			return nil, Nein("Unbekanntes Thema")
		}
	}
	if x.Anzahl < 3 || x.Anzahl > 60 || x.Stufe < 0 || x.Stufe > 3 {
		return nil, Nein("Eine Runde hat 3 bis 60 Aufgaben")
	}
	if minuten < 1 || minuten > 60*24*31 {
		return nil, Nein("Eine Runde dauert höchstens 31 Tage")
	}
	if x.Teams == 1 || x.Teams < 0 || x.Teams > 8 {
		return nil, Nein("Es gehen 2 bis 8 Teams")
	}
	x.Id, x.Saat, x.Start, x.Stand = wuerfle(zeichen, 10), wuerfle(zeichen, 16), t.ms(), map[string]*Punkte{}
	x.Ende = x.Start + int64(minuten)*60_000
	r.runden = append(r.runden, &x)
	for len(r.runden) > maxRunden {
		t.t.Weg("runde|"+r.Id, r.runden[0].Id)
		r.runden = r.runden[1:]
	}
	return &x, t.sichereRunde(r, &x)
}

func (t *Treff) sichereRunde(r *raum, x *Runde) error {
	for _, g := range r.da {
		if x.fuer(g.konto.Name) {
			g.melde("runde", x)
		}
	}
	r.geregt()
	return t.t.Setze("runde|"+r.Id, x.Id, x)
}

func (t *Treff) mitmachen(r *raum, id, name string) (*Runde, *Punkte, error) {
	i := slices.IndexFunc(r.runden, func(x *Runde) bool { return x.Id == id && x.fuer(name) })
	if i < 0 {
		return nil, nil, Nein("Diese Runde gibt es nicht mehr")
	}
	x := r.runden[i]
	if t.ms() > x.Ende {
		return nil, nil, Nein("Die Runde ist zu Ende")
	}
	p := x.Stand[name]
	if p == nil {
		p = &Punkte{Nr: make([]int, x.Anzahl)}
		if x.Teams > 0 { // ins kleinste Team
			z := make([]int, x.Teams)
			for _, q := range x.Stand {
				z[q.Team-1]++
			}
			p.Team = slices.Index(z, slices.Min(z)) + 1
		}
		x.Stand[name] = p
	}
	return x, p, nil
}

func (t *Treff) antworte(r *raum, id, name string, nr int, richtig bool) (*Runde, error) {
	x, p, err := t.mitmachen(r, id, name)
	if err != nil {
		return nil, err
	}
	if nr < 0 || nr >= x.Anzahl {
		return nil, Nein("Diese Aufgabe gibt es nicht")
	}
	if p.Nr[nr] == 0 { // nur der erste Versuch zählt
		p.Nr[nr] = 2
		if richtig {
			p.Nr[nr] = 1
			p.Punkte += x.stufeVon(nr)
		}
		p.Zuletzt = t.ms()
	}
	return x, t.sichereRunde(r, x)
}
