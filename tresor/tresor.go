// Package tresor beschreibt das Repo blattwerk-material: Material für Lehrkräfte, verschlüsselt und deshalb öffentlich lesbar abgelegt.
//
//	stand.json              unterschriebene Liste der Stände: welches Verzeichnis zu welchem Commit von Blattwerk und Lernmodell gehört
//	schluessel/<id>.json    je ausgestelltem Zugang: für wen, und die Schlüssel der Verzeichnisse. Nur dieser Zugang kann das öffnen
//	objekte/ab/<name>       je Datei ein Objekt mit eigenem Schlüssel. Der Name ist die Prüfsumme des Verschlüsselten
//
// Ein Verzeichnis ist selbst ein Objekt. Darin stehen alle Angaben und die Schlüssel der Dateien. Dieselbe Datei ergibt immer dasselbe
// Objekt, so lädt niemand Unverändertes noch einmal. Der Herausgeber hat den geheimen Schlüssel (blattwerk-inhalt), jeder Server einen Zugang.
package tresor

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/tna76874/blattwerk-treffpunkt/sammlung"
)

const (
	Format         = 1
	MaxVerzeichnis = 256 << 20
	vorsatz        = "bwm1_"
)

func leite(geheim []byte, zweck string) []byte {
	k, err := hkdf.Key(sha256.New, geheim, nil, "blattwerk-material/"+zweck, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func summe(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// ---- Herausgeber

// Herausgeber hat den geheimen Schlüssel. Er verschlüsselt, unterschreibt und stellt Zugänge aus.
type Herausgeber struct{ geheim []byte }

func NeuerHerausgeber() *Herausgeber { b := make([]byte, 32); rand.Read(b); return &Herausgeber{b} }

func (h *Herausgeber) String() string { return hex.EncodeToString(h.geheim) }

func LiesHerausgeber(s string) (*Herausgeber, error) {
	b, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != 32 {
		return nil, errors.New("das ist kein Schlüssel eines Herausgebers")
	}
	return &Herausgeber{b}, nil
}

func (h *Herausgeber) stift() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed(leite(h.geheim, "unterschrift"))
}

// ---- Objekte

// Objekt sagt, wo etwas liegt und womit es aufgeht.
type Objekt struct {
	Name       string `json:"o"`
	Schluessel []byte `json:"k"`
}

func (o Objekt) Pfad() string { return "objekte/" + o.Name[:2] + "/" + o.Name }

func siegel(k []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Verschliesse macht aus Klartext ein Objekt. Der Schlüssel hängt vom Inhalt ab und kommt deshalb nur mit diesem Inhalt vor, der feste
// Startwert ist damit unbedenklich.
func (h *Herausgeber) Verschliesse(klar []byte) (Objekt, []byte) {
	s := sha256.Sum256(klar)
	m := hmac.New(sha256.New, leite(h.geheim, "objekte"))
	m.Write(s[:])
	k := m.Sum(nil)
	a, err := siegel(k)
	if err != nil {
		panic(err)
	}
	b := a.Seal(nil, make([]byte, a.NonceSize()), klar, nil)
	return Objekt{summe(b), k}, b
}

// Echt prüft, ob das Geladene wirklich dieses Objekt ist.
func (o Objekt) Echt(b []byte) bool { return summe(b) == o.Name }

func (o Objekt) Oeffne(b []byte) ([]byte, error) {
	if !o.Echt(b) {
		return nil, errors.New("das Objekt ist beschädigt")
	}
	a, err := siegel(o.Schluessel)
	if err != nil {
		return nil, err
	}
	return a.Open(nil, make([]byte, a.NonceSize()), b, nil)
}

// ---- Verzeichnis

// Verzeichnis ist die Sammlung ohne PDFs, dazu je Prüfsumme das Objekt.
type Verzeichnis struct {
	*sammlung.Inhalt
	Objekte map[string]Objekt `json:"objekte"`
}

func (h *Herausgeber) VerschliesseVerzeichnis(v Verzeichnis) (Objekt, []byte, error) {
	j, err := json.Marshal(v)
	if err != nil {
		return Objekt{}, nil, err
	}
	var b bytes.Buffer
	z, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	z.Write(j)
	z.Close()
	o, c := h.Verschliesse(b.Bytes())
	return o, c, nil
}

func (o Objekt) OeffneVerzeichnis(b []byte) (*Verzeichnis, error) {
	klar, err := o.Oeffne(b)
	if err != nil {
		return nil, err
	}
	z, err := gzip.NewReader(bytes.NewReader(klar))
	if err != nil {
		return nil, err
	}
	j, err := io.ReadAll(io.LimitReader(z, MaxVerzeichnis+1))
	if err != nil {
		return nil, err
	}
	if len(j) > MaxVerzeichnis {
		return nil, errors.New("das Verzeichnis ist zu groß")
	}
	var x struct {
		Objekte map[string]Objekt `json:"objekte"`
	}
	if err := json.Unmarshal(j, &x); err != nil {
		return nil, err
	}
	i, err := sammlung.LiesAngaben(j)
	if err != nil {
		return nil, err
	}
	for _, d := range i.Dateien {
		if o, da := x.Objekte[d.Summe]; !da || !o.gueltig() {
			return nil, fmt.Errorf("%q hat kein Objekt", d.Pfad)
		}
	}
	return &Verzeichnis{i, x.Objekte}, nil
}

func (o Objekt) gueltig() bool { return sammlung.IstSumme(o.Name) && len(o.Schluessel) == 32 }

// ---- Stände

// Stand gehört zu genau einem Commit von Blattwerk. Die übrigen Commits stehen zum Nachsehen dabei.
type Stand struct {
	Nr          int    `json:"nr"`
	Tag         string `json:"tag"`
	Blattwerk   string `json:"blattwerk"`
	Lernmodell  string `json:"lernmodell"`
	Treffpunkt  string `json:"treffpunkt"`
	Inhalt      string `json:"inhalt"`
	Verzeichnis string `json:"verzeichnis"` // Name des Objekts
}

type Staende struct {
	Format  int     `json:"format"`
	Staende []Stand `json:"staende"` // der neueste zuerst
}

// unterschrieben ist der Aufbau von stand.json und schluessel/<id>.json.
type unterschrieben struct {
	Inhalt       []byte `json:"inhalt"`
	Unterschrift []byte `json:"unterschrift"`
}

func (h *Herausgeber) unterschreibe(zweck string, b []byte) []byte {
	j, _ := json.Marshal(unterschrieben{b, ed25519.Sign(h.stift(), append([]byte("blattwerk-material/"+zweck+"\n"), b...))})
	return append(j, '\n')
}

func pruefe(wer ed25519.PublicKey, zweck string, b []byte) ([]byte, error) {
	var u unterschrieben
	if err := json.Unmarshal(b, &u); err != nil {
		return nil, err
	}
	if len(wer) != ed25519.PublicKeySize || !ed25519.Verify(wer, append([]byte("blattwerk-material/"+zweck+"\n"), u.Inhalt...), u.Unterschrift) {
		return nil, errors.New("die Unterschrift stimmt nicht")
	}
	return u.Inhalt, nil
}

func (h *Herausgeber) SchreibStaende(s Staende) []byte {
	j, _ := json.Marshal(s)
	return h.unterschreibe("staende", j)
}

func LiesStaende(wer ed25519.PublicKey, b []byte) (*Staende, error) {
	j, err := pruefe(wer, "staende", b)
	if err != nil {
		return nil, err
	}
	s := &Staende{}
	if err := json.Unmarshal(j, s); err != nil {
		return nil, err
	}
	if s.Format != Format {
		return nil, fmt.Errorf("das Material hat Format %d, dieses Programm versteht %d", s.Format, Format)
	}
	for _, x := range s.Staende {
		if !sammlung.IstSumme(x.Verzeichnis) {
			return nil, errors.New("ein Stand ist beschädigt")
		}
	}
	return s, nil
}

func (h *Herausgeber) Wer() ed25519.PublicKey { return h.stift().Public().(ed25519.PublicKey) }

// ---- Zugänge

// Zugang ist der Schlüssel, den man im Treffpunkt einträgt. Er enthält auch, wessen Unterschrift gilt.
type Zugang struct {
	Wer    ed25519.PublicKey
	geheim *ecdh.PrivateKey
}

// NeuerZugang erzeugt einen Zugang. Der Herausgeber merkt sich nur den öffentlichen Teil, den Zugang selbst gibt es genau einmal.
func (h *Herausgeber) NeuerZugang() (*Zugang, []byte) {
	g, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return &Zugang{h.Wer(), g}, g.PublicKey().Bytes()
}

func (z *Zugang) String() string {
	b := append(append([]byte{}, z.Wer...), z.geheim.Bytes()...)
	s := sha256.Sum256(b)
	return vorsatz + base64.RawURLEncoding.EncodeToString(append(b, s[:4]...))
}

func LiesZugang(s string) (*Zugang, error) {
	fehler := errors.New("der Schlüssel für das Material ist unvollständig oder falsch abgeschrieben")
	r, ok := strings.CutPrefix(strings.TrimSpace(s), vorsatz)
	b, err := base64.RawURLEncoding.DecodeString(r)
	if !ok || err != nil || len(b) != 68 {
		return nil, fehler
	}
	if p := sha256.Sum256(b[:64]); !bytes.Equal(p[:4], b[64:]) {
		return nil, fehler
	}
	g, err := ecdh.X25519().NewPrivateKey(b[32:64])
	if err != nil {
		return nil, fehler
	}
	return &Zugang{ed25519.PublicKey(b[:32]), g}, nil
}

// ID ist der Dateiname des Scheins. Aus ihm lässt sich nicht ablesen, wem der Zugang gehört.
func ID(oeffentlich []byte) string { return summe(oeffentlich)[:32] }

func (z *Zugang) ID() string { return ID(z.geheim.PublicKey().Bytes()) }

// Schein sagt, für wen ein Zugang ausgestellt ist, und öffnet die Verzeichnisse.
type Schein struct {
	Name          string            `json:"name"`
	ID            string            `json:"id"`
	Ausgestellt   string            `json:"ausgestellt"`
	Verzeichnisse map[string][]byte `json:"verzeichnisse"` // Name des Objekts und sein Schlüssel
}

type umschlag struct {
	Kurz  []byte `json:"kurz"` // öffentlicher Teil eines Schlüssels, den es nur für diesen Umschlag gibt
	Daten []byte `json:"daten"`
}

func umschlagSchluessel(gemeinsam, kurz, an []byte) []byte {
	return leite(append(append(append([]byte{}, gemeinsam...), kurz...), an...), "schein")
}

// SchreibSchein verschließt einen Schein für genau einen Zugang.
func (h *Herausgeber) SchreibSchein(oeffentlich []byte, s Schein) ([]byte, error) {
	an, err := ecdh.X25519().NewPublicKey(oeffentlich)
	if err != nil {
		return nil, err
	}
	s.ID = ID(oeffentlich)
	kurz, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	g, err := kurz.ECDH(an)
	if err != nil {
		return nil, err
	}
	a, err := siegel(umschlagSchluessel(g, kurz.PublicKey().Bytes(), oeffentlich))
	if err != nil {
		return nil, err
	}
	j, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	u, _ := json.Marshal(umschlag{kurz.PublicKey().Bytes(), a.Seal(nil, make([]byte, a.NonceSize()), j, nil)})
	return h.unterschreibe("schein/"+s.ID, u), nil
}

func (z *Zugang) LiesSchein(b []byte) (*Schein, error) {
	j, err := pruefe(z.Wer, "schein/"+z.ID(), b)
	if err != nil {
		return nil, err
	}
	var u umschlag
	if err := json.Unmarshal(j, &u); err != nil {
		return nil, err
	}
	kurz, err := ecdh.X25519().NewPublicKey(u.Kurz)
	if err != nil {
		return nil, err
	}
	g, err := z.geheim.ECDH(kurz)
	if err != nil {
		return nil, err
	}
	a, err := siegel(umschlagSchluessel(g, u.Kurz, z.geheim.PublicKey().Bytes()))
	if err != nil {
		return nil, err
	}
	klar, err := a.Open(nil, make([]byte, a.NonceSize()), u.Daten, nil)
	if err != nil {
		return nil, errors.New("der Schein gehört nicht zu diesem Schlüssel")
	}
	s := &Schein{}
	if err := json.Unmarshal(klar, s); err != nil {
		return nil, err
	}
	if s.Name == "" || s.ID != z.ID() {
		return nil, errors.New("der Schein ist unvollständig")
	}
	return s, nil
}
