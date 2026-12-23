package direkt

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/tna76874/blattwerk-treffpunkt/kern"
)

// waehle verbindet sich so wie der Browser in blattwerk/src/treff/leitung.ts: Die Antwort des Hosts ist selbst gebaut.
func waehle(t *testing.T, port int, name, finger string) (*webrtc.PeerConnection, *webrtc.DataChannel, chan bool) {
	t.Helper()
	se := webrtc.SettingEngine{}
	se.SetIncludeLoopbackCandidate(true)
	p, err := webrtc.NewAPI(webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	ja, null := true, uint16(0)
	d, err := p.CreateDataChannel("b", &webrtc.DataChannelInit{Negotiated: &ja, ID: &null})
	if err != nil {
		t.Fatal(err)
	}
	offen := make(chan bool, 1)
	d.OnOpen(func() { offen <- true })
	o, err := p.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.SetLocalDescription(o); err != nil {
		t.Fatal(err)
	}
	b, _ := base64.RawURLEncoding.DecodeString(finger)
	var f []string
	for _, x := range b {
		f = append(f, strings.ToUpper(hex.EncodeToString([]byte{x})))
	}
	sdp := fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\na=ice-lite\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 127.0.0.1\r\na=mid:0\r\na=ice-ufrag:%s\r\na=ice-pwd:%s\r\na=fingerprint:sha-256 %s\r\na=setup:passive\r\na=sctp-port:5000\r\na=max-message-size:65536\r\na=candidate:1 1 udp 2130706431 127.0.0.1 %d typ host\r\na=end-of-candidates\r\n", name, iceWort, strings.Join(f, ":"), port)
	if err = p.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp}); err != nil {
		t.Fatal(err)
	}
	return p, d, offen
}

func TestVerbindung(t *testing.T) {
	a, err := NeuerAusweis()
	if err != nil {
		t.Fatal(err)
	}
	da := make(chan kern.Kanal, 4)
	h, err := Starte("127.0.0.1:0", a, func(k kern.Kanal) { da <- k })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Schliesse()
	port := h.pc.LocalAddr().(*net.UDPAddr).Port

	_, _, offen := waehle(t, port, "bw00112233", h.Finger)
	select {
	case <-offen:
	case <-time.After(10 * time.Second):
		t.Fatal("keine Verbindung")
	}
	select {
	case k := <-da:
		if !k.Echt() {
			t.Fatal("Mit dem Fingerabdruck aus der Einladung ist die Verbindung echt")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Host hat nichts gemerkt")
	}

	_, oeff, err := liesAusweis(oeffentlich)
	if err != nil {
		t.Fatal(err)
	}
	_, _, offen = waehle(t, port, "pin00112233", oeff)
	<-offen
	if k := <-da; k.Echt() {
		t.Fatal("Die Einwahl mit PIN darf nicht als echt gelten")
	}

	// Falscher Fingerabdruck: Der Gast darf die Verbindung nicht annehmen.
	_, _, offen = waehle(t, port, "bw44556677", oeff)
	select {
	case <-offen:
		t.Fatal("Verbindung trotz falschem Fingerabdruck")
	case <-time.After(3 * time.Second):
	}
}
