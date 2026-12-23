// Package kern ist der gemeinsame Teil von Host (Programm auf dem eigenen Rechner) und Server: Räume, Konten,
// verschlüsselte Datenbank, Nachrichten, Runden und Verwaltung. Er kennt weder Fenster noch Netzwerk.
package kern

import (
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"
)

// Tresor ist die Datenbank. Auf der Platte steht nur Geheimtext: Fachnamen und Schlüssel als HMAC, Werte mit
// XChaCha20-Poly1305. Das Passwort der Datenbank wird nirgends gespeichert.
type Tresor struct {
	db   *bolt.DB
	aead cipher.AEAD
	mac  []byte
}

var (
	ErrPasswort = errors.New("Das Passwort der Datenbank stimmt nicht")
	ErrBelegt   = errors.New("Die Datenbank ist schon geöffnet. Läuft der Treffpunkt zweimal?")
	offen       = []byte("offen") // Salz und Prüfwert, sonst nichts
)

// OeffneTresor öffnet die Datei oder legt sie mit diesem Passwort neu an.
func OeffneTresor(datei, passwort string) (*Tresor, error) {
	db, err := bolt.Open(datei, 0o600, &bolt.Options{Timeout: time.Second})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, ErrBelegt
	}
	if err != nil {
		return nil, err
	}
	t := &Tresor{db: db}
	err = db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(offen)
		if err != nil {
			return err
		}
		salz, neu := b.Get([]byte("salz")), false
		if salz == nil {
			salz, neu = zufall(16), true
			if err := b.Put([]byte("salz"), salz); err != nil {
				return err
			}
		}
		k := argon2.IDKey([]byte(passwort), salz, 3, 64*1024, 2, 96)
		t.mac = k[32:64]
		if t.aead, err = chacha20poly1305.NewX(k[:32]); err != nil {
			return err
		}
		if neu {
			return b.Put([]byte("probe"), k[64:])
		}
		if !hmac.Equal(b.Get([]byte("probe")), k[64:]) {
			return ErrPasswort
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return t, nil
}

func (t *Tresor) Schliesse() error { return t.db.Close() }

func zufall(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func (t *Tresor) name(s string) []byte {
	m := hmac.New(sha256.New, t.mac)
	m.Write([]byte(s))
	return m.Sum(nil)
}

type satz struct {
	S string          `json:"s"`
	W json.RawMessage `json:"w"`
}

func (t *Tresor) Setze(fach, schl string, wert any) error {
	w, err := json.Marshal(wert)
	if err != nil {
		return err
	}
	klar, _ := json.Marshal(satz{schl, w})
	f, s, iv := t.name("f|"+fach), t.name("s|"+fach+"|"+schl), zufall(t.aead.NonceSize())
	return t.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(f)
		if err != nil {
			return err
		}
		return b.Put(s, t.aead.Seal(iv, iv, klar, append(f[:len(f):len(f)], s...)))
	})
}

func (t *Tresor) auf(f, s, v []byte) (satz, error) {
	var z satz
	n := t.aead.NonceSize()
	if len(v) < n {
		return z, errors.New("Datenbank beschädigt")
	}
	klar, err := t.aead.Open(nil, v[:n], v[n:], append(f[:len(f):len(f)], s...))
	if err != nil {
		return z, errors.New("Datenbank beschädigt")
	}
	return z, json.Unmarshal(klar, &z)
}

// Lies meldet false, wenn es den Eintrag nicht gibt.
func (t *Tresor) Lies(fach, schl string, wert any) (bool, error) {
	f, s := t.name("f|"+fach), t.name("s|"+fach+"|"+schl)
	var v []byte
	t.db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(f); b != nil {
			v = append(v, b.Get(s)...)
		}
		return nil
	})
	if v == nil {
		return false, nil
	}
	z, err := t.auf(f, s, v)
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(z.W, wert)
}

func (t *Tresor) Weg(fach, schl string) error {
	return t.db.Update(func(tx *bolt.Tx) error {
		if b := tx.Bucket(t.name("f|" + fach)); b != nil {
			return b.Delete(t.name("s|" + fach + "|" + schl))
		}
		return nil
	})
}

func (t *Tresor) FachWeg(fach string) error {
	return t.db.Update(func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket(t.name("f|" + fach)); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
			return err
		}
		return nil
	})
}

func (t *Tresor) Alle(fach string, tu func(schl string, wert json.RawMessage) error) error {
	f := t.name("f|" + fach)
	var l []satz
	err := t.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(f)
		if b == nil {
			return nil
		}
		return b.ForEach(func(s, v []byte) error {
			z, err := t.auf(f, s, v)
			l = append(l, z)
			return err
		})
	})
	if err != nil {
		return err
	}
	for _, z := range l {
		if err := tu(z.S, z.W); err != nil {
			return err
		}
	}
	return nil
}
