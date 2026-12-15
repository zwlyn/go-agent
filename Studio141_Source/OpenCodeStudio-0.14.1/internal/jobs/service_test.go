package jobs

import (
	"context"
	"fmt"
	"opencode-studio/internal/storage"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManagerLifecycle(t *testing.T) {
	dir := t.TempDir()
	m, e := Open(dir, func(string) bool { return true }, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { m.Stop(); m.Wait() }()
	id := strings.Repeat("a", 32)
	ready := make(chan struct{})
	r, done, e := m.Launch(context.Background(), id, "owner", "shell", "test", time.Minute, func(ctx context.Context, h Handle) (string, *int, string) {
		if e := h.SetLog("log"); e != nil {
			t.Error(e)
		}
		close(ready)
		<-ctx.Done()
		n := 7
		return "output", &n, "failed"
	})
	if e != nil || r.Status != "running" {
		t.Fatal(r, e)
	}
	<-ready
	if _, _, ok := m.Get("other", id); ok || m.Cancel("other", id) {
		t.Fatal("cross-owner access")
	}
	if m.DeleteOwner("owner") == nil {
		t.Fatal("deleted active job")
	}
	if !m.Cancel("owner", id) {
		t.Fatal("cancel")
	}
	<-done
	r, _, ok := m.Get("owner", id)
	if !ok || r.Status != "cancelled" || r.LogID != "log" || r.ExitCode == nil || *r.ExitCode != 7 {
		t.Fatal(r)
	}
	*r.ExitCode = 0
	r, _, _ = m.Get("owner", id)
	if *r.ExitCode != 7 {
		t.Fatal("mutable snapshot")
	}
	m.Stop()
	m.Wait()
	next, e := Open(dir, func(string) bool { return true }, nil)
	if e != nil {
		t.Fatal(e)
	}
	r, _, _ = next.Get("owner", id)
	if r.Status != "cancelled" {
		t.Fatal(r)
	}
	if e = next.DeleteOwner("owner"); e != nil {
		t.Fatal(e)
	}
	if _, _, ok = next.Get("owner", id); ok {
		t.Fatal("not deleted")
	}
}
func TestJobLimitsAndNoReplay(t *testing.T) {
	dir := t.TempDir()
	old := strings.Repeat("f", 32)
	if e := storage.WriteJSON(filepath.Join(dir, old+".json"), Record{ID: old, Owner: "a", Status: "running"}); e != nil {
		t.Fatal(e)
	}
	m, e := Open(dir, func(id string) bool { return id == "a" }, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { m.Stop(); m.Wait() }()
	r, done, _ := m.Get("a", old)
	<-done
	if r.Status != "interrupted" {
		t.Fatal(r)
	}
	work := func(ctx context.Context, h Handle) (string, *int, string) { <-ctx.Done(); return "", nil, "finished" }
	for i := 1; i <= 4; i++ {
		if _, _, e = m.Launch(context.Background(), fmt.Sprintf("%032x", i), "a", "shell", "test", time.Minute, work); e != nil {
			t.Fatal(e)
		}
	}
	if _, _, e = m.Launch(context.Background(), fmt.Sprintf("%032x", 5), "b", "shell", "test", time.Minute, work); e == nil {
		t.Fatal("exceeded global limit")
	}
	m.Stop()
	m.Wait()
	if m.CountActive("a") != 0 {
		t.Fatal("active jobs after stop")
	}
	if _, _, e = m.Launch(context.Background(), fmt.Sprintf("%032x", 6), "a", "shell", "test", time.Minute, work); e == nil {
		t.Fatal("launch after stop")
	}
}
