//go:build !windows

package internet

import (
	"net/url"
	"os/exec"
)

// systemProxy: Linux über die GNOME-Einstellungen. Fehlen sie, geht es direkt.
func systemProxy(u *url.URL) (*url.URL, error) {
	lauf := func(n string, a ...string) string { b, _ := exec.Command(n, a...).Output(); return string(b) }
	return ausGnome(lauf("gsettings", "list-recursively", "org.gnome.system.proxy"), u.Hostname(), holePac), nil
}

func versteckt(*exec.Cmd) {}
