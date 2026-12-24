// Package direkt nimmt Verbindungen von Browsern im selben Netz an, ohne Vermittlung und ohne Zertifikat einer Behörde.
//
// Eine https-Seite darf keinen gewöhnlichen Server im Schulnetz ansprechen, wohl aber eine WebRTC-Verbindung öffnen.
// Der Browser baut sich die Antwort des Hosts selbst zusammen: Adresse, Port und Fingerabdruck stehen in der Einladung
// oder kommen aus der Einwahl mit PIN. Der Host erkennt neue Browser an ihrem ersten STUN-Paket. Gegenstück: blattwerk/src/treff/leitung.ts.
package direkt

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/stun/v3"
	"github.com/pion/webrtc/v4"
)

const (
	iceWort      = "blattwerkblattwerkblattwerk" // steht in jeder Einladung, schützt nichts. Das macht der Fingerabdruck.
	stueck       = 16_000
	maxGroesse   = 4_500_000
	maxGesamt    = 400
	maxJeRechner = 60 // hinter einem Schulrouter kann eine ganze Klasse dieselbe Adresse haben
)

// Mit diesem allgemein bekannten Zertifikat beginnt die Einwahl mit PIN, solange der Browser den echten Fingerabdruck noch
// nicht kennt. Darüber geht nur der PIN-Beweis (gruppen/tuer.go), sonst nichts.
//
//go:embed oeffentlich.pem
var oeffentlich []byte

// NeuerAusweis erzeugt Schlüssel und Zertifikat des Hosts. Er bleibt auf diesem Rechner, damit Einladungen gültig bleiben.
func NeuerAusweis() ([]byte, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	v := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Treffpunkt"}, NotBefore: time.Now().Add(-48 * time.Hour), NotAfter: time.Now().AddDate(30, 0, 0)}
	d, err := x509.CreateCertificate(rand.Reader, &v, &v, &k.PublicKey, k)
	if err != nil {
		return nil, err
	}
	p, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p})...), nil
}

func liesAusweis(b []byte) (*webrtc.Certificate, string, error) {
	z, rest := pem.Decode(b)
	s, _ := pem.Decode(rest)
	if z == nil || s == nil {
		return nil, "", errors.New("Ausweis unlesbar")
	}
	x, err := x509.ParseCertificate(z.Bytes)
	if err != nil {
		return nil, "", err
	}
	k, err := x509.ParsePKCS8PrivateKey(s.Bytes)
	if err != nil {
		return nil, "", err
	}
	f, c := sha256.Sum256(z.Bytes), webrtc.CertificateFromX509(k.(crypto.PrivateKey), x)
	return &c, base64.RawURLEncoding.EncodeToString(f[:]), nil
}

// Finger ist der Fingerabdruck eines Ausweises. Er ist der Name des Servers.
func Finger(ausweis []byte) (string, error) { _, f, err := liesAusweis(ausweis); return f, err }

// Host lauscht auf einem UDP-Port.
type Host struct {
	Finger string // Fingerabdruck für Einladungen
	pc     net.PacketConn
	mux    ice.UDPMux
	eigen  *webrtc.Certificate
	allen  *webrtc.Certificate
	mu     sync.Mutex
	da     map[string]string // ICE-Name → Rechner
	bedien func(*Kanal)
	zu     bool
	offen  map[*webrtc.PeerConnection]bool
}

type lauscher struct {
	net.PacketConn
	neu func(server, client, rechner string)
}

func (l lauscher) ReadFrom(p []byte) (int, net.Addr, error) {
	n, a, err := l.PacketConn.ReadFrom(p)
	if err == nil && stun.IsMessage(p[:n]) {
		m := &stun.Message{Raw: append([]byte{}, p[:n]...)}
		var u stun.Username
		if m.Decode() == nil && m.Type == stun.BindingRequest && u.GetFrom(m) == nil && stun.NewShortTermIntegrity(iceWort).Check(m) == nil {
			if s, c, ok := strings.Cut(string(u), ":"); ok && len(s) <= 64 && len(c) <= 256 && sauber(s) && sauber(c) {
				r, _, _ := net.SplitHostPort(a.String())
				l.neu(s, c, r)
			}
		}
	}
	return n, a, err
}

func sauber(s string) bool { // kommt in die Verbindungsbeschreibung
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '/') {
			return false
		}
	}
	return len(s) >= 4
}

// Starte öffnet den Port (adresse zum Beispiel „:8766“) und gibt jeden Browser an bediene weiter.
func Starte(adresse string, ausweis []byte, bediene func(*Kanal)) (*Host, error) {
	h := &Host{da: map[string]string{}, bedien: bediene, offen: map[*webrtc.PeerConnection]bool{}}
	var err error
	if h.eigen, h.Finger, err = liesAusweis(ausweis); err != nil {
		return nil, err
	}
	if h.allen, _, err = liesAusweis(oeffentlich); err != nil {
		return nil, err
	}
	if h.pc, err = net.ListenPacket("udp4", adresse); err != nil {
		return nil, err
	}
	still := logging.NewDefaultLoggerFactory()
	still.DefaultLogLevel = logging.LogLevelDisabled
	h.mux = ice.NewUDPMuxDefault(ice.UDPMuxParams{UDPConn: lauscher{h.pc, h.neu}, Logger: still.NewLogger("ice")})
	return h, nil
}

func (h *Host) Schliesse() {
	h.mu.Lock()
	h.zu = true
	l := h.offen
	h.offen = map[*webrtc.PeerConnection]bool{}
	h.mu.Unlock()
	for p := range l {
		p.Close()
	}
	h.mux.Close()
	h.pc.Close()
}

func (h *Host) neu(server, client, rechner string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, da := h.da[server]; da || h.zu || len(h.da) >= maxGesamt {
		return
	}
	n := 0
	for _, r := range h.da {
		if r == rechner {
			n++
		}
	}
	if n >= maxJeRechner {
		return
	}
	h.da[server] = rechner
	p, err := h.verbinde(server, client, rechner)
	if err != nil {
		delete(h.da, server)
		return
	}
	h.offen[p] = true
}

func (h *Host) verbinde(server, client, rechner string) (*webrtc.PeerConnection, error) {
	echt := !strings.HasPrefix(server, "pin")
	z := h.eigen
	if !echt {
		z = h.allen
	}
	still := logging.NewDefaultLoggerFactory()
	still.DefaultLogLevel = logging.LogLevelDisabled
	s := webrtc.SettingEngine{LoggerFactory: still}
	s.SetLite(true)
	s.SetICEUDPMux(h.mux)
	s.SetICECredentials(server, iceWort)
	s.DisableCertificateFingerprintVerification(true) // Wer der Gast ist, klärt die Anmeldung, nicht sein Zertifikat.
	s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	s.SetIncludeLoopbackCandidate(true)
	s.SetSCTPMaxReceiveBufferSize(4_000_000)
	s.SetICETimeouts(8*time.Second, 25*time.Second, 2*time.Second)
	p, err := webrtc.NewAPI(webrtc.WithSettingEngine(s)).NewPeerConnection(webrtc.Configuration{Certificates: []webrtc.Certificate{*z}})
	if err != nil {
		return nil, err
	}
	ja, id := true, uint16(0)
	d, err := p.CreateDataChannel("b", &webrtc.DataChannelInit{Negotiated: &ja, ID: &id})
	if err != nil {
		p.Close()
		return nil, err
	}
	k := &Kanal{p: p, d: d, da: make(chan []byte, 4), zu: make(chan struct{}), platz: make(chan struct{}, 1), echt: echt}
	var einmal sync.Once
	weg := func() {
		einmal.Do(func() {
			close(k.zu)
			h.mu.Lock()
			delete(h.offen, p)
			h.mu.Unlock()
			go func() {
				p.Close()
				h.mu.Lock()
				delete(h.da, server)
				h.mu.Unlock()
			}()
		})
	}
	k.weg = weg
	d.SetBufferedAmountLowThreshold(500_000)
	d.OnBufferedAmountLow(func() {
		select {
		case k.platz <- struct{}{}:
		default:
		}
	})
	d.OnMessage(func(m webrtc.DataChannelMessage) { k.nimm(m.Data) })
	d.OnClose(weg)
	d.OnOpen(func() { go h.bedien(k) })
	p.OnConnectionStateChange(func(z webrtc.PeerConnectionState) {
		if z == webrtc.PeerConnectionStateFailed || z == webrtc.PeerConnectionStateClosed || z == webrtc.PeerConnectionStateDisconnected {
			weg()
		}
	})
	time.AfterFunc(20*time.Second, func() { // nie zustande gekommen
		if d.ReadyState() != webrtc.DataChannelStateOpen {
			weg()
		}
	})
	angebot := "v=0\r\no=- 1 1 IN IP4 0.0.0.0\r\ns=-\r\nt=0 0\r\na=group:BUNDLE 0\r\nm=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\nc=IN IP4 0.0.0.0\r\na=mid:0\r\na=ice-ufrag:" + client + "\r\na=ice-pwd:" + iceWort + "\r\na=fingerprint:sha-256 " + strings.TrimSuffix(strings.Repeat("00:", 32), ":") + "\r\na=setup:active\r\na=sctp-port:5000\r\na=max-message-size:65536\r\n"
	if err = p.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: angebot}); err == nil {
		var a webrtc.SessionDescription
		if a, err = p.CreateAnswer(nil); err == nil {
			err = p.SetLocalDescription(a)
		}
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

// Kanal ist die Verbindung zu einem Browser. Er setzt lange Nachrichten aus Stücken zusammen: erstes Byte 1 heißt „letztes Stück“, 0 „es kommt noch mehr“.
type Kanal struct {
	p     *webrtc.PeerConnection
	d     *webrtc.DataChannel
	da    chan []byte
	zu    chan struct{}
	platz chan struct{}
	halb  []byte
	echt  bool
	weg   func()
}

func (k *Kanal) nimm(b []byte) {
	if len(b) == 0 || len(k.halb)+len(b) > maxGroesse {
		k.weg()
		return
	}
	k.halb = append(k.halb, b[1:]...)
	if b[0] == 1 {
		select {
		case k.da <- k.halb:
		case <-k.zu:
		}
		k.halb = nil
	}
}

func (k *Kanal) Lies() ([]byte, error) {
	select {
	case b := <-k.da:
		return b, nil
	case <-k.zu:
		return nil, io.EOF
	}
}

func (k *Kanal) Schreib(b []byte) error {
	for {
		n := min(len(b), stueck)
		s := make([]byte, n+1)
		if copy(s[1:], b); n == len(b) {
			s[0] = 1
		}
		for k.d.BufferedAmount() > 1_000_000 {
			select {
			case <-k.platz:
			case <-k.zu:
				return io.EOF
			case <-time.After(20 * time.Second):
				k.weg()
				return io.EOF
			}
		}
		if err := k.d.Send(s); err != nil {
			return err
		}
		if b = b[n:]; len(b) == 0 {
			return nil
		}
	}
}

func (k *Kanal) Schliesse() error { k.weg(); return nil }
func (k *Kanal) Echt() bool       { return k.echt }
