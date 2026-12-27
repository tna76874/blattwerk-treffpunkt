package main

import (
	"strings"
	"testing"
)

func TestHinweis(t *testing.T) {
	if webseite != "" {
		t.Error("Im Quelltext steht keine feste Adresse")
	}
	if x, a := hinweis(" "); a != "" || strings.Contains(x, "http") {
		t.Error("ohne Seite:", x, a)
	}
	if x, a := hinweis("https://blattwerk.example/"); a != "https://blattwerk.example/#/treffpunkt" || !strings.HasSuffix(x, a) {
		t.Error("mit Seite:", x, a)
	}
}
