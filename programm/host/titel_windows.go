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
