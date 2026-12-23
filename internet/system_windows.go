package internet

import (
	"net/http"
	"net/url"
	"os/exec"
	"syscall"

	"github.com/mattn/go-ieproxy"
)

// systemProxy: Windows-Einstellungen, fest eingetragen, per Skript (PAC) oder automatisch gesucht (WPAD).
func systemProxy(u *url.URL) (*url.URL, error) {
	return ieproxy.GetProxyFunc()(&http.Request{URL: u})
}

func versteckt(k *exec.Cmd) { k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
