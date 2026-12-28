package luanti

import (
	"bytes"
	"encoding/binary"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

// Die Regel ist eine Erlaubnisliste: Was hier nicht steht, kommt nicht durch. Die Gründe stehen in docs/LUANTI.md.
// Vor der Anmeldung geht nur die Anmeldung, danach nie wieder.

type stand byte

const (
	anmelden stand = 1 << iota // bis der Server AUTH_ACCEPT schickt
	laden                      // bis der Browser CLIENT_READY schickt
	spielen
	danach = laden | spielen
)

// typ sagt, wann eine Art Nachricht durchdarf. Vom Browser müssen auch Kanal, Zuverlässigkeit und Größe stimmen.
type typ struct {
	wann   stand
	kanal  byte
	sicher bool
	max    int
}

// hinaus: vom Browser zum Luanti-Server
var hinaus = map[uint16]typ{
	tsInit:      {anmelden, 1, false, 64},
	tsErstesSRP: {anmelden, 1, true, 2000},
	tsSRPA:      {anmelden, 1, true, 2000},
	tsSRPM:      {anmelden, 1, true, 200},
	0x11:        {laden, 1, true, 64},               // INIT2, Sprache
	0x23:        {danach, 0, false, 64},             // PLAYERPOS
	0x24:        {danach, 2, true, 4 + 255*6},       // GOTBLOCKS
	0x25:        {danach, 2, true, 4 + 255*6},       // DELETEDBLOCKS
	0x31:        {spielen, 0, true, 4096},           // INVENTORY_ACTION
	tsChat:      {spielen, 0, true, 2 + 2*maxZeile}, // nur Befehle der Leitung
	0x35:        {spielen, 0, true, 8},              // DAMAGE
	0x37:        {spielen, 0, true, 8},              // PLAYERITEM
	0x38:        {spielen, 0, true, 8},              // RESPAWN
	0x39:        {spielen, 0, true, 512},            // INTERACT
	0x3a:        {danach, 2, true, 2 + 4*65535},     // REMOVED_SOUNDS
	0x3b:        {spielen, 0, true, 256 << 10},      // NODEMETA_FIELDS
	0x3c:        {spielen, 0, true, 256 << 10},      // INVENTORY_FIELDS
	0x40:        {danach, 1, true, maxHinaus},       // REQUEST_MEDIA
	0x41:        {danach, 2, true, 2 + 4*255},       // HAVE_MEDIA
	tsBereit:    {laden, 1, true, 256},
	0x53:        {danach, 2, true, 64}, // UPDATE_CLIENT_INFO
}

// herein: vom Luanti-Server zum Browser
var herein = map[uint16]stand{
	tcHallo: anmelden, tcAngenommen: anmelden, tcSRPSB: anmelden,
	tcAbgelehnt: anmelden | danach, tcAbgelehntAlt: anmelden | danach,
	0x20: danach, 0x21: danach, 0x22: danach, // Blöcke
	0x27: danach, 0x29: danach, tcCSM: danach, 0x2B: danach, 0x2C: danach, // Inventar, Tageszeit, Tempo, Medien im Spiel
	tcChat: danach, // nur Antworten auf Befehle der Leitung
	0x31:   danach, 0x32: danach, 0x33: danach, 0x34: danach, 0x36: danach, 0x37: danach,
	0x38: danach, 0x3a: danach, tcMedien: danach, 0x3d: danach, 0x3f: danach, 0x40: danach, 0x41: danach,
	tcInventarform: danach, 0x43: danach, tcForm: danach, 0x45: danach, 0x46: danach, 0x47: danach, 0x48: danach,
	0x49: danach, 0x4a: danach, 0x4b: danach, 0x4c: danach, 0x4d: danach, 0x4e: danach, 0x4f: danach,
	0x50: danach, 0x51: danach, 0x52: danach, 0x53: danach, 0x54: danach, 0x55: danach, 0x59: danach,
	0x5a: danach, 0x5b: danach, 0x5c: danach, 0x5d: danach, tcFormvorsatz: danach, 0x62: danach, 0x63: danach, 0x64: danach,
}

const (
	tsInit, tsChat, tsBereit, tsErstesSRP, tsSRPA, tsSRPM = 0x02, 0x32, 0x43, 0x50, 0x51, 0x52

	tcHallo, tcAngenommen, tcAbgelehnt, tcCSM, tcChat, tcAbgelehntAlt, tcMedien        = 0x02, 0x03, 0x0A, 0x2A, 0x2F, 0x35, 0x3c
	tcInventarform, tcForm, tcSRPSB, tcFormvorsatz                              uint16 = 0x42, 0x44, 0x60, 0x61

	verfahrenAlt, verfahrenSRP, verfahrenNeu = 1, 2, 4

	maxZeile    = 500
	maxHinaus   = 1 << 20
	maxHerein   = 24 << 20
	antwortzeit = 5 * time.Second
)

// noetig lässt sich nicht sperren, sonst käme niemand mehr hinein.
var noetig = map[bool][]uint16{true: {tsInit, tsSRPA, tsSRPM, 0x11, tsBereit}, false: {tcHallo, tcAngenommen, tcSRPSB, tcAbgelehnt}}

// Regel ist, was der Betreiber zusätzlich verbietet. Mehr erlauben kann er nicht.
type Regel struct {
	OhneRegistrierung bool
	SperreHinaus      map[uint16]bool
	SperreHerein      map[uint16]bool
}

// Ablehnung ist ein Nein des Luanti-Servers.
type Ablehnung struct {
	Code byte   `json:"code"`
	Text string `json:"text"`
}

// filter prüft die ganzen Nachrichten einer Sitzung.
type filter struct {
	regel    Regel
	konto    func(name string) (darf, neu bool) // Darf diese Person mit diesem Namen hinein, darf sie ihn anlegen?
	befehle  bool                               // Leitung
	stand    stand
	name     string
	geht     uint32 // Verfahren, die der Server angeboten hat
	neu      bool   // Das Konto darf angelegt werden und der Server hat es angeboten.
	hallo    bool
	schritte map[uint16]bool // Schritte der Anmeldung, jeder nur einmal
	befehl   time.Time       // letzter Befehl der Leitung
	nein     *Ablehnung
	fremd    bool // jemand wollte unter fremdem Namen hinein
	weg      map[uint32]int
}

func neuerFilter(r Regel, konto func(string) (bool, bool), befehle bool) *filter {
	return &filter{regel: r, konto: konto, befehle: befehle, stand: anmelden, schritte: map[uint16]bool{}, weg: map[uint32]int{}}
}

func (f *filter) wirf(ab bool, t uint16) (nachricht, bool) {
	k := uint32(t)
	if ab {
		k |= 1 << 16
	}
	if len(f.weg) < 1000 || f.weg[k] > 0 {
		f.weg[k]++
	}
	return nachricht{}, false
}

func (f *filter) einmal(t uint16) bool {
	if f.schritte[t] {
		return false
	}
	f.schritte[t] = true
	return true
}

// hinaus prüft, was der Browser schickt.
func (f *filter) hinaus(n nachricht, jetzt time.Time) (nachricht, bool) {
	t := binary.BigEndian.Uint16(n.b)
	r, da := hinaus[t]
	l := leser{b: n.b[2:]}
	if !da || r.wann&f.stand == 0 || r.kanal != n.kanal || r.sicher != n.sicher || len(l.b) > r.max || f.regel.SperreHinaus[t] {
		return f.wirf(true, t)
	}
	ok := true
	switch t {
	case tsInit:
		l.weiter(7)
		name := l.kurz()
		if !l.leer() || !Name(name) || f.hallo || f.name != "" && f.name != name {
			ok = false
			break
		}
		darf, neu := f.konto(name)
		if !darf {
			f.fremd, ok = true, false
			break
		}
		f.name, f.neu = name, neu
	case tsErstesSRP: // legt ein Konto an, später würde es das Passwort ändern
		salz, pruef := l.kurz(), l.kurz()
		ok = f.hallo && f.neu && len(salz) > 0 && len(pruef) > 0 && l.byte() == 0 && l.leer() && !f.schritte[tsSRPA] && f.einmal(t)
	case tsSRPA:
		a := l.kurz()
		// 0: Das Konto stammt von /setpassword oder aus alter Zeit. Auch dann läuft SRP, nur rechnet der Browser vorher mit einem alten Hash.
		// Weder er noch das Passwort gehen je hinaus, unterwegs ist nur A.
		v := map[byte]uint32{0: verfahrenAlt, 1: verfahrenSRP}[l.byte()]
		ok = f.hallo && len(a) > 0 && f.geht&v != 0 && l.leer() && !f.schritte[tsErstesSRP] && f.einmal(t)
	case tsSRPM:
		m := l.kurz()
		ok = f.schritte[tsSRPA] && len(m) > 0 && l.leer() && f.einmal(t)
	case tsBereit:
		f.stand = spielen
	case tsChat:
		z := l.breit()
		ok = f.befehle && l.leer() && befehl(z)
		if ok {
			f.befehl = jetzt
		}
	}
	if !ok {
		return f.wirf(true, t)
	}
	return n, true
}

// befehl: Die Leitung darf Befehle schicken, aber weder plaudern noch ein Passwort im Klartext verraten.
func befehl(z string) bool {
	if !strings.HasPrefix(z, "/") || strings.ContainsAny(z, "\r\n\x00") {
		return false
	}
	w := strings.ToLower(z[1:])
	if i := strings.IndexFunc(w, func(r rune) bool { return r <= ' ' }); i >= 0 {
		w = w[:i]
	}
	return w != "" && !strings.Contains(w, "password") && !strings.Contains(w, "passwort")
}

// herein prüft, was der Luanti-Server schickt.
func (f *filter) herein(n nachricht, jetzt time.Time) (nachricht, bool) {
	t := binary.BigEndian.Uint16(n.b)
	if herein[t]&f.stand == 0 || f.regel.SperreHerein[t] {
		return f.wirf(false, t)
	}
	l := leser{b: n.b[2:]}
	b := append(make([]byte, 0, len(n.b)), n.b[:2]...)
	switch t {
	case tcHallo:
		if f.hallo || f.name == "" || len(l.b) < 9 {
			return f.wirf(false, t)
		}
		v := binary.BigEndian.Uint32(l.b[5:])
		f.neu = f.neu && !f.regel.OhneRegistrierung && v&verfahrenNeu != 0
		v &= verfahrenAlt | verfahrenSRP | verfahrenNeu
		if v&verfahrenSRP != 0 { // das bessere, wenn es eines gibt
			v = verfahrenSRP
		} else if v&verfahrenAlt != 0 {
			v = verfahrenAlt
		} else if !f.neu {
			v = 0
		}
		f.neu, f.geht = v == verfahrenNeu, v
		if f.hallo = true; v == 0 { // Es gibt keinen Weg hinein. Das soll der Mensch erfahren und nicht der Zeitablauf.
			f.nein = &Ablehnung{CodeKeinKonto, ""}
			return f.wirf(false, t)
		}
		b = append(b, l.b[:5]...)
		b = binary.BigEndian.AppendUint32(b, v)
		b = append(b, 0, 0)
	case tcSRPSB:
		if !f.schritte[tsSRPA] || !f.einmal(0xff60) {
			return f.wirf(false, t)
		}
		return n, true
	case tcAngenommen:
		if !f.schritte[tsErstesSRP] && !f.schritte[tsSRPM] || len(l.b) < 24 {
			return f.wirf(false, t)
		}
		f.stand = laden
		b = append(b, l.b[:24]...)
		b = append(b, 0, 0, 0, 0) // Verfahren zum Ändern des Passworts: keines
	case tcAbgelehnt, tcAbgelehntAlt:
		a := Ablehnung{Code: 10}
		if t == tcAbgelehnt {
			a.Code = l.byte()
			a.Text = l.kurz()
		} else {
			a.Text = l.breit()
		}
		a.Text = saubererText(a.Text, 200)
		if f.nein == nil {
			f.nein = &a
		}
		b = append([]byte{0, tcAbgelehnt, a.Code, byte(len(a.Text) >> 8), byte(len(a.Text))}, a.Text...)
		b = append(b, 0) // nicht von selbst wiederkommen
	case tcCSM:
		if len(l.b) != 12 {
			return f.wirf(false, t)
		}
		b = append(b, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xff)
		b = append(b, l.b[8:]...)
	case tcChat:
		l.byte()
		art := l.byte()
		if !f.befehle || art == 1 || f.befehl.IsZero() || jetzt.Sub(f.befehl) > antwortzeit {
			return f.wirf(false, t)
		}
		return n, true
	case tcMedien:
		return nachricht{n.kanal, n.sicher, ohneMedienserver(n.b)}, true
	case tcForm:
		x := ohneAdressen(l.lang())
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(x))), x...)
		b = append(b, l.b...)
	case tcInventarform:
		x := ohneAdressen(l.lang())
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(x))), x...)
	case tcFormvorsatz:
		x := ohneAdressen(l.kurz())
		if len(x) > 0xffff {
			return f.wirf(false, t)
		}
		b = append(binary.BigEndian.AppendUint16(b, uint16(len(x))), x...)
	default:
		return n, true
	}
	if l.falsch {
		return f.wirf(false, t)
	}
	return nachricht{n.kanal, n.sicher, b}, true
}

// CodeKeinKonto kommt vom Treffpunkt: Zu diesem Namen gibt es kein Konto und anlegen geht nicht.
const CodeKeinKonto = 100

// Name prüft einen Benutzernamen nach den Regeln von Luanti.
func Name(n string) bool {
	if n == "" || len(n) > 20 || strings.EqualFold(n, "singleplayer") {
		return false
	}
	for _, c := range []byte(n) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

var farbe = regexp.MustCompile(`\x1b(\([^)]*\)|.)?`)

func saubererText(t string, max int) string {
	t = farbe.ReplaceAllString(strings.ToValidUTF8(t, ""), "")
	t = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, t)
	if r := []rune(t); len(r) > max {
		t = string(r[:max]) + "…"
	}
	return strings.TrimSpace(t)
}

// ohneMedienserver leert die Liste fremder Webserver am Ende der Medienliste. Unser Client fragt dort ohnehin nie.
func ohneMedienserver(b []byte) []byte {
	i := bytes.LastIndex(b, []byte("http"))
	for ; i >= 2; i = bytes.LastIndex(b[:i], []byte("http")) {
		if int(binary.BigEndian.Uint16(b[i-2:])) == len(b)-i {
			return append(append(make([]byte, 0, i), b[:i-2]...), 0, 0)
		}
	}
	return b
}

// Zwischen den Buchstaben dürfen Zeichen stehen, die Luanti beim Lesen weglässt.
const luecke = `(?:\\|\x1b(?:\\?\([^)]*\)|\\?.)?)*`

var adressattribut = regexp.MustCompile(`(?i)u(` + luecke + `r` + luecke + `l(?:\s|\\|\x1b)*=)`)

// ohneAdressen macht aus Knöpfen, die Webseiten öffnen, gewöhnliche Knöpfe und nimmt Verweisen in Texten die Adresse.
func ohneAdressen(form string) string {
	if !strings.Contains(form, "url") && !adressattribut.MatchString(form) {
		return form
	}
	var aus strings.Builder
	for i, e := range teile(form, ']') {
		if i > 0 {
			aus.WriteByte(']')
		}
		art, rest, _ := strings.Cut(e, "[")
		switch a := strings.TrimSpace(art); {
		case strings.HasPrefix(a, "button_url"):
			if t := teile(rest, ';'); len(t) > 4 {
				rest = strings.Join(t[:4], ";")
			}
			aus.WriteString(strings.Replace(a, "button_url", "button", 1) + "[" + rest)
		case a == "hypertext":
			aus.WriteString(adressattribut.ReplaceAllString(e, "x$1"))
		default:
			aus.WriteString(e)
		}
	}
	return aus.String()
}

// teile trennt wie Luanti: Nach einem \ zählt das nächste Zeichen nicht.
func teile(t string, z byte) (l []string) {
	von := 0
	for i := 0; i < len(t); i++ {
		if t[i] == '\\' {
			i++
		} else if t[i] == z {
			l = append(l, t[von:i])
			von = i + 1
		}
	}
	return append(l, t[von:])
}

// leser liest Felder und merkt sich, wenn etwas fehlt.
type leser struct {
	b      []byte
	falsch bool
}

func (l *leser) weiter(n int) []byte {
	if l.falsch || n < 0 || n > len(l.b) {
		l.falsch, l.b = true, nil
		return nil
	}
	b := l.b[:n]
	l.b = l.b[n:]
	return b
}
func (l *leser) leer() bool { return !l.falsch && len(l.b) == 0 }
func (l *leser) byte() byte {
	if b := l.weiter(1); b != nil {
		return b[0]
	}
	return 0
}
func (l *leser) zahl() int {
	if b := l.weiter(2); b != nil {
		return int(binary.BigEndian.Uint16(b))
	}
	return 0
}
func (l *leser) kurz() string { return string(l.weiter(l.zahl())) }
func (l *leser) lang() string {
	if b := l.weiter(4); b != nil {
		return string(l.weiter(int(binary.BigEndian.Uint32(b))))
	}
	return ""
}
func (l *leser) breit() string {
	b := l.weiter(2 * l.zahl())
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}
