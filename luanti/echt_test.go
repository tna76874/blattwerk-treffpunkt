package luanti

import (
	"os"
	"testing"
)

// TestEcht fragt einen wirklichen Luanti-Server: LUANTI_ECHT="a | A | 127.0.0.1:5310 | intern" go test -run Echt -v ./luanti
func TestEcht(t *testing.T) {
	if os.Getenv("LUANTI_ECHT") == "" {
		t.Skip("kein Luanti-Server genannt")
	}
	z, err := LiesZiele(os.Getenv("LUANTI_ECHT"))
	if err != nil {
		t.Fatal(err)
	}
	v := Neu(z)
	l := v.Erreichbar()
	t.Logf("%+v", l)
	if len(l) == 0 || !v.Antwortet(l[0].Id) {
		t.Fatal("niemand antwortet")
	}
}
