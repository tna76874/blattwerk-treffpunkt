package main

import (
	"syscall"
	"unsafe"
)

func setzeTitel(t string) {
	if p, err := syscall.UTF16PtrFromString(t); err == nil {
		syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleTitleW").Call(uintptr(unsafe.Pointer(p)))
	}
}

func frageWindows(text string) (bool, error) {
	t, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return false, err
	}
	k, _ := syscall.UTF16PtrFromString(titel)
	const jaNein, frage, zweiterKnopf, vorn = 0x4, 0x20, 0x100, 0x40000 | 0x10000
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(k)), jaNein|frage|zweiterKnopf|vorn)
	return r == 6, nil
}
