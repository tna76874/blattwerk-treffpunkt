//go:build !windows

package internet

import (
	"net/url"
	"os/exec"
	"runtime"
)

// systemProxy: macOS über scutil, Linux über die GNOME-Einstellungen. Fehlt beides, geht es direkt.
func systemProxy(u *url.URL) (*url.URL, error) {
	lauf := func(n string, a ...string) string { b, _ := exec.Command(n, a...).Output(); return string(b) }
	if runtime.GOOS == "darwin" {
		return ausScutil(lauf("scutil", "--proxy"), u.Hostname(), holePac), nil
	}
	return ausGnome(lauf("gsettings", "list-recursively", "org.gnome.system.proxy"), u.Hostname(), holePac), nil
}

func versteckt(*exec.Cmd) {}
