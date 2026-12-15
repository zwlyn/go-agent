package eventbus

import (
	"sync"
	"testing"
)

func TestOverflowIsolatedAndClose(t *testing.T) {
	b := New[int]()
	slow, dropSlow := b.Subscribe(1)
	defer dropSlow()
	fast, dropFast := b.Subscribe(4)
	defer dropFast()
	b.Publish(1)
	b.Publish(2)
	if <-slow != 1 {
		t.Fatal("lost buffered event")
	}
	if _, ok := <-slow; ok {
		t.Fatal("slow subscriber not disconnected")
	}
	if <-fast != 1 || <-fast != 2 {
		t.Fatal("ordering or isolation failed")
	}
	b.Close()
	b.Close()
	b.Publish(3)
	if _, ok := <-fast; ok {
		t.Fatal("not closed")
	}
	late, dropLate := b.Subscribe(1)
	defer dropLate()
	if _, ok := <-late; ok {
		t.Fatal("late subscription not closed")
	}
}
func TestConcurrentPublishUnsubscribeClose(t *testing.T) {
	b := New[int]()
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q, unsub := b.Subscribe(2)
			b.Publish(1)
			unsub()
			for range q {
			}
		}()
	}
	b.Close()
	wg.Wait()
}
