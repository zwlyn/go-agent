package runcontrol

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestOrderedBatchAdmissionAndOrdering(t *testing.T) {
	flags := []bool{true, true, true, true, true, false, true, true}
	want := []int{4, 5, 6, 8}
	at := 0
	for _, w := range want {
		end := BatchEnd(at, len(flags), 4, func(i int) bool { return flags[i] })
		if end != w {
			t.Fatalf("end %d want %d", end, w)
		}
		at = end
	}
	ready := make(chan int, 4)
	release := make(chan struct{})
	done := make(chan []int, 1)
	go func() { done <- OrderedBatch(0, 4, func(i int) int { ready <- i; <-release; return i * i }) }()
	seen := map[int]bool{}
	timeout := time.After(time.Second)
	for i := 0; i < 4; i++ {
		select {
		case x := <-ready:
			seen[x] = true
		case <-timeout:
			close(release)
			t.Fatal("four calls not admitted concurrently")
		}
	}
	close(release)
	out := <-done
	if len(seen) != 4 {
		t.Fatal(seen)
	}
	for i, x := range out {
		if x != i*i {
			t.Fatal(out)
		}
	}
}

func BenchmarkOrderedBatchLatency(b *testing.B) {
	for _, width := range []int{1, 4} {
		name := "sequential"
		if width == 4 {
			name = "parallel4"
		}
		b.Run(name, func(b *testing.B) {
			var executed atomic.Int64
			for n := 0; n < b.N; n++ {
				for i := 0; i < 4; {
					end := BatchEnd(i, 4, width, func(int) bool { return true })
					OrderedBatch(i, end, func(int) int { time.Sleep(20 * time.Millisecond); executed.Add(1); return 0 })
					i = end
				}
			}
			if executed.Load() != int64(4*b.N) {
				b.Fatal(executed.Load())
			}
		})
	}
}
