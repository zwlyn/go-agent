package main

import (
	"context"
	"fmt"
	"opencode-studio/internal/repomap"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoMapFreshness133(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "a.go")
	write := func(s string) {
		t.Helper()
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	check := func(want, unwanted string) {
		t.Helper()
		out, e := repoMap(context.Background(), root, ".", "Alpha Bravo", 10)
		if e != nil || !strings.Contains(out, want) || unwanted != "" && strings.Contains(out, unwanted) {
			t.Fatal(out, e)
		}
	}
	write("package p\nfunc Alpha(){}\n")
	info, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	check("a.go:2 Alpha", "Bravo")
	write("package p\nfunc Bravo(){}\n")
	if e = os.Chtimes(p, info.ModTime(), info.ModTime()); e != nil {
		t.Fatal(e)
	}
	check("a.go:2 Bravo", "Alpha")
	if e = os.Rename(p, filepath.Join(root, "b.go")); e != nil {
		t.Fatal(e)
	}
	check("b.go:2 Bravo", "a.go:")
	if e = os.Remove(filepath.Join(root, "b.go")); e != nil {
		t.Fatal(e)
	}
	check("0 source files", "Bravo")
	outside := filepath.Join(t.TempDir(), "x.go")
	if e = os.WriteFile(outside, []byte("package p\nfunc Outside(){}"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, p); e == nil {
		check("0 source files", "Outside")
	}
}

func BenchmarkFullRepoMap133(b *testing.B) {
	root := b.TempDir()
	for i := 0; i < 180; i++ {
		var s strings.Builder
		s.WriteString("package p\n")
		for j := 0; j < 100; j++ {
			fmt.Fprintf(&s, "func F%d_%d() { SettleInvoice() }\n", i, j)
		}
		if e := os.WriteFile(filepath.Join(root, fmt.Sprintf("p%03d.go", i)), []byte(s.String()), 0600); e != nil {
			b.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(root, "z.go"), []byte("package p\nfunc SettleInvoice(){}\n"), 0600); e != nil {
		b.Fatal(e)
	}
	ctx := context.Background()
	oracle, e := repoMapWithCache(ctx, root, ".", "SettleInvoice", 10, nil)
	if e != nil || !strings.Contains(oracle, "z.go:2 SettleInvoice") {
		b.Fatal(oracle, e)
	}
	for _, mode := range []string{"uncached", "cold", "warm"} {
		b.Run(mode, func(b *testing.B) {
			c := repomap.NewCache(800, 16<<20)
			if mode == "uncached" {
				c = nil
			}
			if mode == "warm" {
				if _, e := repoMapWithCache(ctx, root, ".", "SettleInvoice", 10, c); e != nil {
					b.Fatal(e)
				}
			}
			b.ResetTimer()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if mode == "cold" {
					c = repomap.NewCache(800, 16<<20)
				}
				got, e := repoMapWithCache(ctx, root, ".", "SettleInvoice", 10, c)
				if e != nil || got != oracle {
					b.Fatal(got, e)
				}
			}
		})
	}
}
