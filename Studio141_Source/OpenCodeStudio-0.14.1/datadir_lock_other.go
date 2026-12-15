//go:build !windows && !linux && !darwin && !freebsd

package main

import (
	"errors"
	"os"
)

func lockDataFile(f *os.File) error { return errors.New("该平台尚未实现数据目录锁") }
