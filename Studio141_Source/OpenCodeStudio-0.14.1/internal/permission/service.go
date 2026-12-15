// Package permission owns pending interactive decisions. It does not determine
// resource access policy; the application must authorize registration first.
package permission

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
)

var ErrNotPending = errors.New("request is no longer pending")

type Request struct {
	ID        string           `json:"id"`
	SessionID string           `json:"sessionID"`
	Action    string           `json:"action"`
	Resources []string         `json:"resources"`
	Message   string           `json:"message"`
	Questions []QuestionPrompt `json:"questions,omitempty"`
}
type Decision struct {
	Granted, Cancelled bool
	Answers            [][]string
}
type pending struct {
	request  Request
	ctx      context.Context
	done     chan struct{}
	decision Decision
	stop     func() bool
}
type Service struct {
	mu     sync.Mutex
	items  map[string]*pending
	closed bool
}
type Ticket struct {
	service *Service
	p       *pending
}

func clone(r Request) Request {
	r.Resources = slices.Clone(r.Resources)
	if r.Questions != nil {
		r.Questions = slices.Clone(r.Questions)
		for i := range r.Questions {
			r.Questions[i].Options = slices.Clone(r.Questions[i].Options)
		}
	}
	return r
}
func (s *Service) Register(ctx context.Context, r Request) (Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || ctx.Err() != nil {
		return Ticket{}, ErrNotPending
	}
	if r.ID == "" || r.SessionID == "" {
		return Ticket{}, errors.New("invalid permission identity")
	}
	if r.Action == "question" {
		if e := ValidateQuestions(r.Questions); e != nil {
			return Ticket{}, e
		}
	}
	if s.items == nil {
		s.items = map[string]*pending{}
	}
	if s.items[r.ID] != nil {
		return Ticket{}, errors.New("duplicate permission ID")
	}
	p := &pending{request: clone(r), ctx: ctx, done: make(chan struct{})}
	s.items[r.ID] = p
	p.stop = context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.items[r.ID] == p {
			s.finish(p, Decision{Cancelled: true})
		}
	})
	return Ticket{s, p}, nil
}
func (s *Service) finish(p *pending, d Decision) {
	delete(s.items, p.request.ID)
	if p.stop != nil {
		p.stop()
	}
	p.decision = d
	close(p.done)
}
func (t Ticket) Wait() Decision {
	select {
	case <-t.p.ctx.Done():
		t.service.mu.Lock()
		if t.service.items[t.p.request.ID] == t.p {
			t.service.finish(t.p, Decision{Cancelled: true})
		}
		t.service.mu.Unlock()
	case <-t.p.done:
	}
	<-t.p.done
	if t.p.ctx.Err() != nil {
		return Decision{Cancelled: true}
	}
	d := t.p.decision
	if d.Answers != nil {
		d.Answers = slices.Clone(d.Answers)
		for i := range d.Answers {
			d.Answers[i] = slices.Clone(d.Answers[i])
		}
	}
	return d
}
func (s *Service) List(owner string) []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Request{}
	for _, p := range s.items {
		if (owner == "" || p.request.SessionID == owner) && p.ctx.Err() == nil {
			out = append(out, clone(p.request))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (s *Service) Resolve(owner, id, decision string, answers [][]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.items[id]
	if p == nil || p.request.SessionID != owner {
		return ErrNotPending
	}
	if p.ctx.Err() != nil {
		s.finish(p, Decision{Cancelled: true})
		return ErrNotPending
	}
	d := Decision{}
	if p.request.Action == "question" {
		if decision != "answer" && decision != "reject" {
			return errors.New("无效回答")
		}
		if decision == "answer" {
			if e := ValidateAnswers(p.request.Questions, answers); e != nil {
				return e
			}
			d.Answers = make([][]string, len(answers))
			for i, a := range answers {
				d.Answers[i] = append([]string(nil), a...)
			}
			d.Granted = true
		} else {
			d.Cancelled = true
		}
	} else {
		if decision != "once" && decision != "reject" {
			return errors.New("无效审批")
		}
		d.Granted = decision == "once"
	}
	s.finish(p, d)
	return nil
}
func (s *Service) CancelSession(owner string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.items {
		if p.request.SessionID == owner {
			s.finish(p, Decision{Cancelled: true})
		}
	}
}
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, p := range s.items {
		s.finish(p, Decision{Cancelled: true})
	}
}

func (s *Service) Pending(owner, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.items[id]
	return p != nil && p.request.SessionID == owner && p.ctx.Err() == nil
}
