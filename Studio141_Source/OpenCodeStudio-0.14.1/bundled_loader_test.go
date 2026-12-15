package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBundledLoader(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	p, e := resolveBundledLoader(dir, cache)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p)
	if e != nil || !bytes.Equal(b, bundledDLL) {
		t.Fatal("embedded DLL mismatch", e)
	}
	p2, e := resolveBundledLoader(dir, cache)
	if e != nil || p2 != p {
		t.Fatal("cache reuse", e)
	}
	local := filepath.Join(dir, "WebView2Loader.dll")
	if e = os.WriteFile(local, []byte("bad DLL"), 0600); e != nil {
		t.Fatal(e)
	}
	p2, e = resolveBundledLoader(dir, cache)
	if e != nil || p2 != p {
		t.Fatal("bad local DLL accepted", e)
	}
	if e = os.WriteFile(local, bundledDLL, 0600); e != nil {
		t.Fatal(e)
	}
	p2, e = resolveBundledLoader(dir, cache)
	if e != nil || p2 != local {
		t.Fatal("valid local DLL not preferred", e)
	}
}
