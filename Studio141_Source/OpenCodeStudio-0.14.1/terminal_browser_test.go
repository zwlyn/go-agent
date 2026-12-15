package main

import (
	"bytes"
	"testing"
)

func TestTerminalByteCursorAndRetention(t *testing.T) {
	s := &terminalSession{cols: 80, rows: 24, running: true}
	b := bytes.Repeat([]byte("中"), terminalBuffer/3+10)
	s.appendOutput(b)
	if len(s.output) > terminalBuffer || s.base <= 0 {
		t.Fatal("retention failed")
	}
	r := s.readAt(0)
	if r["reset"] != true || !bytes.Equal(r["data"].([]byte), b[s.base:s.base+terminalChunk]) {
		t.Fatal("cursor result")
	}
	next := r["next"].(int64)
	r = s.readAt(next)
	if r["reset"] == true || !bytes.Equal(r["data"].([]byte), b[next:next+terminalChunk]) {
		t.Fatal("cursor continuation")
	}
	if s.readAt(-9)["reset"] != true || s.readAt(1 << 40)["reset"] != true {
		t.Fatal("invalid cursor accepted")
	}
}
func TestBrowserAddressIsolation(t *testing.T) {
	bridge := "127.0.0.1:52184"
	for _, v := range []string{"https://example.com/", "http://localhost:5173/", "http://127.0.0.1:8080/a", "https://example.com/path?q=x#y"} {
		if _, e := browserAddress(v, bridge); e != nil {
			t.Fatalf("valid address %s: %v", v, e)
		}
	}
	for _, v := range []string{"file:///C:/Windows", "javascript:alert(1)", "data:text/html,x", "https://alice:password@example.com/", "http://localhost:52184/", "http://127.0.0.1:52184/#secret", "http://[::1]:52184/", "http://example.com:52184/", "http://example.com\\@localhost", "http://example.com\n" + "bad", "https:example.com"} {
		if _, e := browserAddress(v, bridge); e == nil {
			t.Fatalf("accepted %q", v)
		}
	}
}
