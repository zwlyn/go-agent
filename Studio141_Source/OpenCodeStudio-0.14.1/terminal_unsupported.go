//go:build !windows && !linux

package main

import "errors"

func startTerminalProcess(dir, shell string, cols, rows int, command ...string) (terminalProcess, error) {
	return nil, errors.New("PTY unavailable on this platform")
}
