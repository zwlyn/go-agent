package main

import (
	"os"
	"syscall"
	"unsafe"
)

var dataLockProc = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func lockDataFile(f *os.File) error {
	var over syscall.Overlapped
	r, _, e := dataLockProc.Call(f.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&over))) // EXCLUSIVE | FAIL_IMMEDIATELY
	if r == 0 {
		return e
	}
	return nil
}
