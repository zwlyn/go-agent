//go:build windows && amd64

package main

import (
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWindowsConPTYIntegration(t *testing.T) {
	p, e := startTerminalProcess(t.TempDir(), "powershell", 80, 24)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Stop()
	var mu sync.Mutex
	var out strings.Builder
	go func() {
		b := make([]byte, 4096)
		for {
			n, e := p.Read(b)
			if n > 0 {
				mu.Lock()
				out.Write(b[:n])
				mu.Unlock()
			}
			if e != nil {
				return
			}
		}
	}()
	done := make(chan int, 1)
	go func() { code, _ := p.Wait(); done <- code }()
	if e = p.Resize(100, 30); e != nil {
		t.Fatal(e)
	}
	if _, e = p.Write([]byte("$v=Read-Host 'READY'; Write-Output ('GOT_'+$v); exit 7\r")); e != nil {
		t.Fatal(e)
	}
	time.Sleep(time.Second)
	if _, e = p.Write([]byte("conpty\r")); e != nil {
		t.Fatal(e)
	}
	select {
	case code := <-done:
		if code != 7 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("ConPTY did not exit")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(out.String(), "GOT_conpty") {
		t.Fatalf("unexpected output %q", out.String())
	}
}
