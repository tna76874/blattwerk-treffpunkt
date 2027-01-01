package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
	"github.com/tna76874/blattwerk-treffpunkt/tresor"
)

// materialOrt ist das öffentliche Repo mit dem verschlüsselten Material. TREFF_MATERIAL_QUELLE ersetzt es.
const materialOrt = "https://raw.githubusercontent.com/tna76874/blattwerk-material/main/"

const (
	nachsehen   = 10 * time.Minute // so oft fragt der Server nach einem neuen Stand
	nochmal     = time.Minute      // wenn er noch gar kein Material hat
	maxStaende  = 4 << 20
	gleichViele = 4 // Dateien zugleich im Arbeitsspeicher
)

// quelle holt Material aus dem Repo blattwerk-material: das Verzeichnis beim Start, jede Datei erst, wenn sie jemand haben will. Was einmal
// da war, bleibt verschlüsselt in <Ordner>/materialrepo liegen.
type quelle struct {
	ort    string // endet mit /
	ordner string
	zugang *tresor.Zugang
	netz   *http.Client
	platz  chan struct{}

	mu       sync.Mutex
	schein   *tresor.Schein
	staende  []tresor.Stand       // die sich öffnen lassen, der neueste zuerst
	material map[string]*material // je Verzeichnis
	holt     map[string]*sync.Mutex
}

var errGibtsNicht = errors.New("gibt es dort nicht")

func neueQuelle(ort, ordner, schluessel string) (*quelle, error) {
	z, err := tresor.LiesZugang(schluessel)
	if err != nil {
		return nil, err
	}
	if ort == "" {
		ort = materialOrt
	}
	u, err := url.Parse(strings.TrimRight(ort, "/") + "/")
	if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1")) {
		return nil, errors.New("TREFF_MATERIAL_QUELLE muss eine Adresse mit https:// sein")
	}
	q := &quelle{ort: u.String(), ordner: filepath.Join(ordner, "materialrepo"), zugang: z, netz: &http.Client{Timeout: 5 * time.Minute}, platz: make(chan struct{}, gleichViele), material: map[string]*material{}, holt: map[string]*sync.Mutex{}}
	return q, os.MkdirAll(q.ordner, 0o700)
}

func (q *quelle) lade(ctx context.Context, pfad string, hoechstens int64) ([]byte, error) {
	r, err := http.NewRequestWithContext(ctx, "GET", q.ort+pfad, nil)
	if err != nil {
		return nil, err
	}
	a, err := q.netz.Do(r)
	if err != nil {
		return nil, errors.New("das Material-Repo antwortet nicht") // ohne Adresse, sonst stünde sie in Meldungen an die Website
	}
	defer a.Body.Close()
	if a.StatusCode == 404 {
		return nil, errGibtsNicht
	}
	if a.StatusCode != 200 {
		return nil, fmt.Errorf("das Material-Repo antwortet mit %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, hoechstens+1))
	if err == nil && int64(len(b)) > hoechstens {
		err = errors.New("die Datei im Material-Repo ist zu groß")
	}
	return b, err
}

// lege schreibt erst daneben und benennt dann um: Unter dem richtigen Namen liegt nie eine halbe Datei.
func (q *quelle) lege(name string, b []byte) error {
	f, err := os.CreateTemp(q.ordner, "teil-")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(q.ordner, name))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// objekt gibt ein Objekt geöffnet zurück, vom eigenen Speicher oder aus dem Repo. Wollen mehrere dasselbe, lädt es nur einer.
func (q *quelle) objekt(ctx context.Context, o tresor.Objekt) ([]byte, error) {
	q.mu.Lock()
	s := q.holt[o.Name]
	if s == nil {
		s = &sync.Mutex{}
		q.holt[o.Name] = s
	}
	q.mu.Unlock()
	s.Lock()
	defer s.Unlock()
	ort := filepath.Join(q.ordner, o.Name)
	if b, err := os.ReadFile(ort); err == nil {
		if o.Echt(b) {
			return o.Oeffne(b)
		}
		os.Remove(ort)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	b, err := q.lade(ctx, o.Pfad(), sammlung.MaxDatei)
	if err != nil {
		return nil, err
	}
	klar, err := o.Oeffne(b)
	if err != nil {
		return nil, err
	}
	if err := q.lege(o.Name, b); err != nil { // volle Platte: ausliefern geht trotzdem
		fmt.Println("Material lässt sich nicht aufheben:", err)
	}
	return klar, nil
}

// pdf öffnet eine Datei und trägt ein, für wen sie ausgestellt ist und wer sie lädt.
func (q *quelle) pdf(ctx context.Context, m *material, e sammlung.Eintrag, wer abruf) ([]byte, error) {
	select {
	case q.platz <- struct{}{}:
		defer func() { <-q.platz }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	b, err := q.objekt(ctx, m.objekte[e.Summe])
	if err != nil {
		return nil, err
	}
	if s := sha256.Sum256(b); hex.EncodeToString(s[:]) != e.Summe {
		return nil, errors.New("die Datei passt nicht zum Verzeichnis")
	}
	return tresor.Kennzeichne(b, pdfTitel(e), tresor.Ausgabe{Schule: m.fuer, ID: q.zugang.ID(), Lehrkraft: wer.name, Zeit: wer.zeit})
}

// frische holt Stände und Schein, notfalls die zuletzt aufgehobenen, und öffnet das neueste Verzeichnis.
func (q *quelle) frische(ctx context.Context) error {
	id := q.zugang.ID()
	sb, err := q.lade(ctx, "stand.json", maxStaende)
	netz := err
	var cb []byte
	if err == nil {
		cb, err = q.lade(ctx, "schluessel/"+id+".json", maxStaende)
		if errors.Is(err, errGibtsNicht) {
			q.mu.Lock()
			q.schein, q.staende, q.material = nil, nil, map[string]*material{}
			q.mu.Unlock()
			os.Remove(filepath.Join(q.ordner, "schein.json"))
			return errors.New("zu diesem Schlüssel gibt es keinen Schein im Material-Repo. Entweder ist er noch nicht hochgeladen oder der Schlüssel ist gesperrt")
		}
		netz = err
	}
	if netz != nil {
		q.mu.Lock()
		da := q.schein != nil
		q.mu.Unlock()
		if da {
			return netz
		}
		var e1, e2 error
		sb, e1 = os.ReadFile(filepath.Join(q.ordner, "stand.json"))
		cb, e2 = os.ReadFile(filepath.Join(q.ordner, "schein.json"))
		if e1 != nil || e2 != nil {
			return netz
		}
	}
	st, err := tresor.LiesStaende(q.zugang.Wer, sb)
	if err != nil {
		return fmt.Errorf("stand.json: %w", err)
	}
	schein, err := q.zugang.LiesSchein(cb)
	if err != nil {
		return err
	}
	var auf []tresor.Stand
	for _, s := range st.Staende {
		if len(schein.Verzeichnisse[s.Verzeichnis]) == 32 {
			auf = append(auf, s)
		}
	}
	if len(auf) == 0 {
		return errors.New("der Schlüssel öffnet noch keinen Stand des Materials")
	}
	q.mu.Lock()
	if len(q.staende) > 0 && auf[0].Nr < q.staende[0].Nr { // ein Zwischenspeicher liefert noch den alten Stand
		q.mu.Unlock()
		return nil
	}
	q.mu.Unlock()
	if _, err := q.oeffne(ctx, schein, auf[0]); err != nil {
		return err
	}
	q.mu.Lock()
	neu := len(q.staende) == 0 || q.staende[0].Nr != auf[0].Nr
	q.schein, q.staende = schein, auf
	q.mu.Unlock()
	if netz == nil {
		if err := errors.Join(q.lege("stand.json", sb), q.lege("schein.json", cb)); err != nil {
			fmt.Println("Material lässt sich nicht aufheben:", err)
		}
		if neu {
			q.raeume()
		}
	}
	if neu {
		fmt.Printf("Material, Stand %d vom %s, ausgestellt für %s\n", auf[0].Nr, auf[0].Tag, schein.Name)
	}
	return nil
}

func (q *quelle) oeffne(ctx context.Context, schein *tresor.Schein, s tresor.Stand) (*material, error) {
	q.mu.Lock()
	m := q.material[s.Verzeichnis]
	q.mu.Unlock()
	if m != nil && m.fuer == schein.Name {
		return m, nil
	}
	o := tresor.Objekt{Name: s.Verzeichnis, Schluessel: schein.Verzeichnisse[s.Verzeichnis]}
	ort := filepath.Join(q.ordner, o.Name)
	b, err := os.ReadFile(ort)
	if err != nil || !o.Echt(b) {
		if b, err = q.lade(ctx, o.Pfad(), sammlung.MaxDatei); err != nil {
			return nil, err
		}
	}
	v, err := o.OeffneVerzeichnis(b)
	if err != nil {
		return nil, fmt.Errorf("das Verzeichnis lässt sich nicht öffnen: %w", err)
	}
	if err := q.lege(o.Name, b); err != nil {
		fmt.Println("Material lässt sich nicht aufheben:", err)
	}
	if m, err = neuesMaterial(v.Inhalt, filepath.Dir(q.ordner)); err != nil {
		return nil, err
	}
	m.quelle, m.objekte, m.fuer = q, v.Objekte, schein.Name
	k := sha256.Sum256([]byte(m.kennung + "\n" + m.fuer))
	m.kennung = hex.EncodeToString(k[:])
	q.mu.Lock()
	q.material[s.Verzeichnis] = m
	q.mu.Unlock()
	return m, nil
}

// fuer gibt das Material, das zu diesem Commit von Blattwerk gehört. Kennt die Quelle ihn nicht, gilt der neueste Stand.
func (q *quelle) fuer(ctx context.Context, commit string) *material {
	q.mu.Lock()
	st, schein := q.staende, q.schein
	q.mu.Unlock()
	if schein == nil || len(st) == 0 {
		return nil
	}
	if commit != "" {
		for _, s := range st {
			if s.Blattwerk == commit {
				if m, err := q.oeffne(ctx, schein, s); err == nil {
					return m
				}
				break
			}
		}
	}
	m, err := q.oeffne(ctx, schein, st[0])
	if err != nil {
		return nil
	}
	return m
}

// raeume löscht aufgehobene Objekte, die in keinem geladenen Stand mehr vorkommen, und vergisst Verzeichnisse alter Stände.
func (q *quelle) raeume() {
	q.mu.Lock()
	gilt := map[string]bool{"stand.json": true, "schein.json": true}
	for _, s := range q.staende {
		gilt[s.Verzeichnis] = true
	}
	for n, m := range q.material {
		if !gilt[n] {
			delete(q.material, n)
			continue
		}
		for _, o := range m.objekte {
			gilt[o.Name] = true
		}
	}
	for n := range q.holt {
		if !gilt[n] {
			delete(q.holt, n)
		}
	}
	q.mu.Unlock()
	l, _ := os.ReadDir(q.ordner)
	for _, d := range l {
		if i, err := d.Info(); err == nil && !gilt[d.Name()] && time.Since(i.ModTime()) > time.Hour { // was gerade erst kam, gehört vielleicht zu einem älteren Stand
			os.Remove(filepath.Join(q.ordner, d.Name()))
		}
	}
}

// laufe hält das Material frisch, bis der Server endet.
func (q *quelle) laufe(ctx context.Context) {
	letzter := ""
	for {
		err := q.frische(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil && err.Error() != letzter { // dieselbe Meldung nur einmal
			fmt.Println("Material:", err)
		}
		if letzter = ""; err != nil {
			letzter = err.Error()
		}
		w := nachsehen
		if q.fuer(ctx, "") == nil {
			w = nochmal
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w):
		}
	}
}

func leser(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }
