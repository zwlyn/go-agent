package runcontrol

import "sync"

// BatchEnd returns a contiguous group of independently audited calls. Barriers
// (writes, commands, media, external tools) run alone; no reordering across them.
func BatchEnd(start, total, width int, parallel func(int) bool) int {
	end := start + 1
	if width < 2 || !parallel(start) {
		return end
	}
	for end < total && end-start < width && parallel(end) {
		end++
	}
	return end
}

// OrderedBatch joins all admitted work before a caller commits results or
// crosses a barrier. Result slots remain in original model call order.
func OrderedBatch[T any](start, end int, execute func(int) T) []T {
	out := make([]T, end-start)
	if end-start == 1 {
		out[0] = execute(start)
		return out
	}
	var wg sync.WaitGroup
	for i := start; i < end; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); out[i-start] = execute(i) }(i)
	}
	wg.Wait()
	return out
}
