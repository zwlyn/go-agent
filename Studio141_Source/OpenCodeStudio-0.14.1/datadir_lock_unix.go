//go:build linux || darwin || freebsd

package main

import (
	"os"
	"syscall"
)

func lockDataFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
