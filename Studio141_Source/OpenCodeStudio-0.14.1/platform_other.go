//go:build !windows

package main

import (
	"fmt"
	"os/exec"
)

func launch(url, dir string, preview bool, life *pageLifecycle) error {
	return exec.Command("xdg-open", url).Run()
}
func report(s string) { fmt.Println(s) }

func launchSecondary(address, dir string) error { return exec.Command("xdg-open", address).Run() }
