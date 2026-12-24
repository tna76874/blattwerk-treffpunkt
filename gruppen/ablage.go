package gruppen

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Nein ist ein Fehler, dessen Text die Person vor dem Bildschirm lesen soll.
type Nein string

func (n Nein) Error() string { return string(n) }

// ablage ist eine kleine Datei. Geheimes steht nicht darin, deshalb braucht sie kein Passwort.
type ablage struct {
	Salz    []byte             `json:"salz"` // macht die Hashes der Lehrkräfte unvergleichbar mit anderen Servern
	Gruppen map[string]*gruppe `json:"gruppen"`
}

func lies(datei string) (a ablage, err error) {
	b, err := os.ReadFile(datei)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	} else if err == nil {
		err = json.Unmarshal(b, &a)
	}
	if a.Gruppen == nil {
		a.Gruppen = map[string]*gruppe{}
	}
	return
}

// schreib ersetzt die Datei in einem Schritt, damit ein Stromausfall nie eine halbe hinterlässt.
func (a ablage) schreib(datei string) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(datei), "gruppen-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), datei)
}
