package internet

import (
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

// Auswerten der Systemangaben, getrennt vom Aufruf, damit es sich überall testen lässt.

var scutilZeile = regexp.MustCompile(`(?m)^\s*(\w+) : (.*?)\s*$`)

func ausScutil(t, host string, pac func(string) string) *url.URL {
	m := map[string]string{}
	for _, z := range scutilZeile.FindAllStringSubmatch(t, -1) {
		m[z[1]] = z[2]
	}
	if i := strings.Index(t, "ExceptionsList"); i >= 0 {
		b, _, _ := strings.Cut(t[i:], "}")
		for _, z := range regexp.MustCompile(`(?m)^\s*\d+ : (.*?)\s*$`).FindAllStringSubmatch(b, -1) {
			if ausnahme(z[1], host) {
				return nil
			}
		}
	}
	if m["HTTPSEnable"] == "1" && m["HTTPSProxy"] != "" {
		return proxyVon(m["HTTPSProxy"], m["HTTPSPort"])
	}
	if m["ProxyAutoConfigEnable"] == "1" {
		return ausPac(pac(m["ProxyAutoConfigURLString"]))
	}
	return nil
}

var gnomeZeile = regexp.MustCompile(`(?m)^(org\.gnome\.system\.proxy\S*) (\S+) (.*?)\s*$`)

func ausGnome(t, host string, pac func(string) string) *url.URL {
	m := map[string]string{}
	for _, z := range gnomeZeile.FindAllStringSubmatch(t, -1) {
		m[strings.TrimPrefix(z[1], "org.gnome.system.proxy")+" "+z[2]] = strings.Trim(z[3], "'")
	}
	switch m[" mode"] {
	case "manual":
		for _, a := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(m[" ignore-hosts"], -1) {
			if ausnahme(a[1], host) {
				return nil
			}
		}
		if m[".https host"] != "" {
			return proxyVon(m[".https host"], m[".https port"])
		}
	case "auto":
		return ausPac(pac(m[" autoconfig-url"]))
	}
	return nil
}

func ausnahme(muster, host string) bool {
	muster, host = strings.ToLower(strings.TrimPrefix(muster, ".")), strings.ToLower(host)
	ok, _ := path.Match(muster, host)
	return ok || host == muster || strings.HasSuffix(host, "."+strings.TrimPrefix(muster, "*."))
}

func proxyVon(host, port string) *url.URL {
	if port != "" && port != "0" {
		host += ":" + port
	}
	u, err := leseProxy(host)
	if err != nil {
		return nil
	}
	return u
}

// ausPac nimmt aus einem Proxy-Skript den ersten genannten Proxy. Das Skript wird nicht ausgeführt;
// passt das Ergebnis nicht, hilft im Fenster „proxy ADRESSE:PORT“. Unter Windows wertet das System selbst aus.
func ausPac(skript string) *url.URL {
	m := regexp.MustCompile(`(?:PROXY|HTTPS)\s+([\w.-]+:\d+)`).FindStringSubmatch(regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(skript, ""))
	if m == nil {
		return nil
	}
	return proxyVon(m[1], "")
}

func holePac(adresse string) string {
	if !strings.HasPrefix(adresse, "http://") && !strings.HasPrefix(adresse, "https://") {
		return ""
	}
	a, err := (&http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}}).Get(adresse)
	if err != nil {
		return ""
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(a.Body, 1<<20))
	return string(b)
}
