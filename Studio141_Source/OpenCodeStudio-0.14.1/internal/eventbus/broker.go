// Package eventbus provides bounded in-process fan-out. Slow readers disconnect and resync.
package eventbus

import "sync"

type Broker[T any] struct {
	mu     sync.Mutex
	subs   map[chan T]struct{}
	closed bool
}

func New[T any]() *Broker[T] { return &Broker[T]{subs: make(map[chan T]struct{})} }
func (b *Broker[T]) Subscribe(capacity int) (<-chan T, func()) {
	if capacity < 1 {
		capacity = 1
	}
	q := make(chan T, capacity)
	b.mu.Lock()
	if b.closed {
		close(q)
	} else {
		b.subs[q] = struct{}{}
	}
	b.mu.Unlock()
	return q, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if _, ok := b.subs[q]; ok {
			delete(b.subs, q)
			close(q)
		}
	}
}
func (b *Broker[T]) Publish(v T) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for q := range b.subs {
		select {
		case q <- v:
		default:
			delete(b.subs, q)
			close(q)
		}
	}
}
func (b *Broker[T]) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for q := range b.subs {
		delete(b.subs, q)
		close(q)
	}
}
