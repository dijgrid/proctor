package ui

import (
	"os"
	"syscall"
)

var setConsoleMode = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")

// enableANSI turns on escape sequences, which older consoles leave off.
func enableANSI(f *os.File) bool {
	const virtualTerminal = 0x0004
	h := syscall.Handle(f.Fd())
	var mode uint32
	if syscall.GetConsoleMode(h, &mode) != nil {
		return false
	}
	ok, _, _ := setConsoleMode.Call(uintptr(h), uintptr(mode|virtualTerminal))
	return ok != 0
}
