package jobs

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWorkerPanicIsIsolated114(t *testing.T) {
	dir := t.TempDir()
	m, e := Open(dir, func(string) bool { return true }, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { m.Stop(); m.Wait() }()
	id := strings.Repeat("a", 32)
	_, done, e := m.Launch(context.Background(), id, "a", "shell", "panic", time.Second, func(context.Context, Handle) (string, *int, string) { panic("private detail") })
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker stuck")
	}
	r, _, _ := m.Get("a", id)
	if r.Status != "interrupted" || !strings.Contains(r.Output, "unknown") || strings.Contains(r.Output, "private detail") {
		t.Fatal(r)
	}
	if m.CountActive("a") != 0 {
		t.Fatal("quota leaked")
	}
	n, e := Open(dir, func(string) bool { return true }, nil)
	if e != nil {
		t.Fatal(e)
	}
	r, _, _ = n.Get("a", id)
	if r.Status != "interrupted" {
		t.Fatal(r)
	}
}
