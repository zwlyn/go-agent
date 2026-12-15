package permission

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOnceAndOwnerIsolation(t *testing.T) {
	var s Service
	r := Request{ID: "p", SessionID: "a", Action: "write", Resources: []string{"file"}}
	ticket, e := s.Register(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	r.Resources[0] = "mutated"
	v := s.List("a")
	v[0].Resources[0] = "changed"
	if s.List("a")[0].Resources[0] != "file" {
		t.Fatal("aliased request")
	}
	if e = s.Resolve("b", "p", "once", nil); !errors.Is(e, ErrNotPending) {
		t.Fatal(e)
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.Resolve("a", "p", "once", nil) == nil {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 1 || !ticket.Wait().Granted || len(s.List("a")) != 0 {
		t.Fatal("decision not one-shot", won.Load())
	}
}
func TestCancelAndClose(t *testing.T) {
	var s Service
	ctx, cancel := context.WithCancel(context.Background())
	p, e := s.Register(ctx, Request{ID: "p", SessionID: "a"})
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	if s.Resolve("a", "p", "once", nil) == nil || !p.Wait().Cancelled {
		t.Fatal("late approval accepted")
	}
	a, _ := s.Register(context.Background(), Request{ID: "a", SessionID: "a"})
	b, _ := s.Register(context.Background(), Request{ID: "b", SessionID: "b"})
	s.CancelSession("a")
	if !a.Wait().Cancelled || len(s.List("b")) != 1 {
		t.Fatal("cancel crossed session")
	}
	s.Close()
	if !b.Wait().Cancelled {
		t.Fatal("close did not cancel")
	}
	if _, e = s.Register(context.Background(), Request{ID: "new", SessionID: "b"}); e == nil {
		t.Fatal("register after close")
	}
}
func TestQuestionValidationAndSnapshot(t *testing.T) {
	var s Service
	q := []QuestionPrompt{{Header: "选择", Question: "选择?", Options: []QuestionOption{{Label: "one"}}}}
	p, e := s.Register(context.Background(), Request{ID: "p", SessionID: "a", Action: "question", Questions: q})
	if e != nil {
		t.Fatal(e)
	}
	q[0].Options[0].Label = "mutated"
	if s.List("a")[0].Questions[0].Options[0].Label != "one" {
		t.Fatal("alias")
	}
	if s.Resolve("a", "p", "answer", [][]string{{"one", "two"}}) == nil {
		t.Fatal("invalid answer consumed request")
	}
	a := [][]string{{"one"}}
	if e = s.Resolve("a", "p", "answer", a); e != nil {
		t.Fatal(e)
	}
	a[0][0] = "changed"
	d := p.Wait()
	if !d.Granted || d.Answers[0][0] != "one" {
		t.Fatal(d)
	}
	d.Answers[0][0] = "changed again"
	if p.Wait().Answers[0][0] != "one" {
		t.Fatal("decision alias")
	}
}
