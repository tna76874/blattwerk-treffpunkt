package direkt

import (
	"net"
	"net/netip"
	"slices"
	"strings"
)

type Anschluss struct {
	Name    string `json:"name"`
	Adresse string `json:"adresse"`
}

// Adressen nennt die IPv4-Adressen dieses Rechners im eigenen Netz, die wahrscheinlichste zuerst.
func Adressen() []Anschluss {
	l := []Anschluss{}
	k, _ := net.Interfaces()
	for _, i := range k {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Is4() && !p.Addr().IsLinkLocalUnicast() {
				l = append(l, Anschluss{i.Name, p.Addr().String()})
			}
		}
	}
	slices.SortStableFunc(l, func(a, b Anschluss) int { return virtuell(a.Name) - virtuell(b.Name) })
	return l
}

func virtuell(n string) int { // Docker, VirtualBox und Ähnliches nach hinten
	n = strings.ToLower(n)
	for _, v := range []string{"docker", "podman", "br-", "veth", "virbr", "vbox", "virtualbox", "vmnet", "vmware", "vethernet", "tun", "tap", "zt"} {
		if strings.HasPrefix(n, v) {
			return 1
		}
	}
	return 0
}
