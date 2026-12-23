package kern

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"

	"github.com/gtank/ristretto255"
)

// Einwahl mit PIN: ein PAKE nach dem Muster von CPace über ristretto255. Beide Seiten beweisen einander, dass sie die PIN
// kennen, ohne sie zu verraten. Wer sich dazwischensetzt, hat je Verbindung genau einen Rateversuch, offline raten geht nicht.
// Gegenstück im Browser: blattwerk/src/treff/pin.ts, gemeinsame Prüfwerte in pin_test.go.

const pinName = "blattwerk-treffpunkt pin v1"

func mitLaenge(teile ...[]byte) (b []byte) {
	for _, t := range teile {
		b = binary.BigEndian.AppendUint32(b, uint32(len(t)))
		b = append(b, t...)
	}
	return
}

func grundpunkt(pin, raum string, gast, host []byte) *ristretto255.Element {
	h := sha512.Sum512(mitLaenge([]byte(pinName), []byte(pin), []byte(raum), gast, host))
	return ristretto255.NewElement().FromUniformBytes(h[:])
}

type pinSeite struct {
	x *ristretto255.Scalar
	Y []byte
}

func neuePinSeite(g *ristretto255.Element, saat []byte) pinSeite {
	x := ristretto255.NewScalar().FromUniformBytes(saat)
	return pinSeite{x, ristretto255.NewElement().ScalarMult(x, g).Encode(nil)}
}

// geheimnis liefert drei Schlüssel: Beweis des Gasts, Beweis des Hosts, Umschlag.
func (p pinSeite) geheimnis(fremd, yGast, yHost, gast, host []byte) (k [3][]byte, err error) {
	e := ristretto255.NewElement()
	if err = e.Decode(fremd); err != nil {
		return
	}
	if e.Equal(ristretto255.NewElement().Zero()) == 1 {
		return k, errors.New("unzulässiger Punkt")
	}
	s := e.ScalarMult(p.x, e).Encode(nil)
	h := sha512.Sum512(mitLaenge([]byte(pinName+" schluessel"), gast, host, s, yGast, yHost))
	for i, n := range []string{"gast", "host", "umschlag"} {
		m := hmac.New(sha256.New, h[:])
		m.Write([]byte(n))
		k[i] = m.Sum(nil)
	}
	return
}

func umschlag(k, klar []byte) ([]byte, error) {
	b, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, a.NonceSize())
	rand.Read(iv)
	return a.Seal(iv, iv, klar, nil), nil
}
