package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed third_party/webview2/WebView2Loader.dll
var bundledDLL []byte

// resolveBundledLoader prefers the exact SDK DLL beside the EXE, then
// atomically installs the identical embedded DLL into a versioned cache.
// No network requests are made.
func resolveBundledLoader(dir, cache string) (string, error) {
	if err := checkLoader(bundledDLL); err != nil {
		return "", fmt.Errorf("bundled SDK: %w", err)
	}
	matches := func(path string) bool { b, err := os.ReadFile(path); return err == nil && bytes.Equal(b, bundledDLL) }
	local := filepath.Join(dir, "WebView2Loader.dll")
	if matches(local) {
		return local, nil
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(bundledDLL))
	target := filepath.Join(cache, loaderVersion+"-"+hash[:16], "WebView2Loader.dll")
	if matches(target) {
		return target, nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(target), "loader-*.tmp")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(bundledDLL)
	closeErr := f.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err = os.Rename(f.Name(), target); err != nil && !matches(target) {
		return "", err
	}
	if !matches(target) {
		return "", fmt.Errorf("bundled SDK cache verification failed")
	}
	return target, nil
}
