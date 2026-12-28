//go:build !windows

package main

import "fmt"

func setzeTitel(t string) { fmt.Printf("\x1b]0;%s\x07", t) }

func frageWindows(string) (bool, error) { return false, errKeinFenster }
