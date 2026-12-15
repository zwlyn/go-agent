package repomap

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestCacheFreshness133(t *testing.T) {
	c := NewCache(2, 1<<20)
	a := []byte("package p\nfunc Alpha() {}\n")
	b := []byte("package p\nfunc Bravo() {}\n")
	f, hit := c.Extract("root/a.go", "a.go", a)
	if hit || f.Defs[0].Name != "Alpha" {
		t.Fatal(f, hit)
	}
	g, hit := c.Extract("root/a.go", "a.go", a)
	if !hit || !reflect.DeepEqual(f, g) {
		t.Fatal(g, hit)
	}
	g, hit = c.Extract("root/a.go", "a.go", b)
	if hit || g.Defs[0].Name != "Bravo" {
		t.Fatal(g, hit)
	}
	_, hit = c.Extract("other/a.go", "a.go", b)
	if hit {
		t.Fatal("cross-root hit")
	}
	_, _ = c.Extract("root/a.go", "a.go", b)
	_, _ = c.Extract("root/c.go", "c.go", b)
	_, hit = c.Extract("other/a.go", "a.go", b)
	if hit {
		t.Fatal("LRU not evicted")
	}
	small := NewCache(10, 1)
	_, _ = small.Extract("x", "a.go", a)
	if len(small.entries) != 0 {
		t.Fatal("oversize cached")
	}
}
func TestCacheConcurrency133(t *testing.T) {
	c := NewCache(8, 1<<20)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				name := fmt.Sprintf("V%d", i)
				f, _ := c.Extract(fmt.Sprintf("%d", j%10), "a.go", []byte("package p\nfunc "+name+"(){}"))
				if f.Defs[0].Name != name {
					t.Errorf("stale %v", f)
				}
			}
		}(i)
	}
	wg.Wait()
	if len(c.entries) > 8 || c.used > c.maxBytes {
		t.Fatal("cache bounds")
	}
}
func BenchmarkTagCache133(b *testing.B) {
	const n = 180
	data := make([][]byte, n)
	names := make([]string, n)
	for i := range data {
		names[i] = fmt.Sprintf("p%03d.go", i)
		var s strings.Builder
		s.WriteString("package p\n")
		for j := 0; j < 100; j++ {
			fmt.Fprintf(&s, "func F%d_%d() { SettleInvoice() }\n", i, j)
		}
		data[i] = []byte(s.String())
	}
	b.Run("uncached", func(b *testing.B) {
		b.ReportAllocs()
		for k := 0; k < b.N; k++ {
			for i := range data {
				Extract(names[i], string(data[i]))
			}
		}
	})
	b.Run("warm", func(b *testing.B) {
		c := NewCache(800, 16<<20)
		for i := range data {
			c.Extract(names[i], names[i], data[i])
		}
		b.ResetTimer()
		b.ReportAllocs()
		for k := 0; k < b.N; k++ {
			for i := range data {
				if _, ok := c.Extract(names[i], names[i], data[i]); !ok {
					b.Fatal("not warm")
				}
			}
		}
	})
	b.Run("one_changed", func(b *testing.B) {
		c := NewCache(800, 16<<20)
		for i := range data {
			c.Extract(names[i], names[i], data[i])
		}
		b.ResetTimer()
		b.ReportAllocs()
		for k := 0; k < b.N; k++ {
			for i := range data {
				d := data[i]
				if i == 0 {
					d = append(append([]byte(nil), d...), []byte(fmt.Sprintf("// change %d", k))...)
				}
				c.Extract(names[i], names[i], d)
			}
		}
	})
}
