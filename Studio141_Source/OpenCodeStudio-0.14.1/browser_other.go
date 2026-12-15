//go:build !windows

package main

import (
	"errors"
	"io"
)

func setupBrowserAutomation(r io.Reader, id string) {}

const browserSupported = false

func launchBrowser(address, bridge, dir string) error {
	return errors.New("浏览器工作区仅支持 Windows WebView2")
}
