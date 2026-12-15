package permission

import (
	"context"
	"testing"
	"time"
)

func TestUnawaitedCancellationReleasesRequest114(t *testing.T) {
	var s Service
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	old, e := s.Register(ctx, Request{ID: "reused", SessionID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	until := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		n := len(s.items)
		s.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(until) {
			t.Fatal("cancelled request retained without waiter")
		}
		time.Sleep(time.Millisecond)
	}
	next, e := s.Register(context.Background(), Request{ID: "reused", SessionID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	if !old.Wait().Cancelled || !s.Pending("a", "reused") {
		t.Fatal("old ticket affected new request")
	}
	s.Close()
	if !next.Wait().Cancelled {
		t.Fatal("close")
	}
}
