package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
)

// requestEffortState is the reasoning depth every main-loop request carries when
// the session changed it after the provider was built; empty means the effort the
// provider was built with.
type requestEffortState struct{ level atomic.Pointer[string] }

func (s *requestEffortState) set(level string) {
	if level == "" {
		s.level.Store(nil)
		return
	}
	s.level.Store(&level)
}

func (s *requestEffortState) get() string {
	if p := s.level.Load(); p != nil {
		return *p
	}
	return ""
}

// RequestEffortLevels are the depths this session's provider takes per request;
// empty when it takes only the effort it was built with.
func (a *Agent) RequestEffortLevels() []string {
	if p, ok := a.svc.prov.(provider.RequestEffortProvider); ok {
		return p.RequestEfforts()
	}
	return nil
}

// SetRequestEffort makes later main requests carry level; "" returns to the
// provider's built effort. It rides the request, never the prompt, so the cached
// prefix is unchanged. The caller checked the level against RequestEffortLevels.
func (a *Agent) SetRequestEffort(level string) {
	a.sess.effort.set(strings.ToLower(strings.TrimSpace(level)))
	// An explicit user change supersedes any host auto-escalation.
	if a != nil {
		a.autoEffort.Store(nil)
	}
}

// RequestEffort is the depth the next main request carries over the built one,
// "" when none.
func (a *Agent) RequestEffort() string { return a.sess.effort.get() }

// effectiveRequestEffort is the depth the next request carries: the host's
// auto-escalated level when it is at least as deep as the session's choice,
// otherwise the session choice.
func (a *Agent) effectiveRequestEffort() string {
	user := a.sess.effort.get()
	ptr := a.autoEffort.Load()
	if ptr == nil {
		return user
	}
	auto := *ptr
	if auto == "" {
		return user
	}
	levels := a.RequestEffortLevels()
	if effortRank(levels, auto) >= effortRank(levels, user) {
		return auto
	}
	return user
}

// noteVerificationOutcome tracks consecutive verification failures and bumps
// the request depth once two fail in a row; a passing verification restores
// the session's own effort.
func (a *Agent) noteVerificationOutcome(passed bool) {
	if a == nil {
		return
	}
	if passed {
		a.turn.verifyFailures = 0
		if a.effortEscalation {
			a.autoEffort.Store(nil)
		}
		return
	}
	a.turn.verifyFailures++
	if !a.effortEscalation || a.turn.verifyFailures < 2 {
		return
	}
	levels := a.RequestEffortLevels()
	if len(levels) == 0 {
		return
	}
	user := a.sess.effort.get()
	userRank := effortRank(levels, user)
	current := userRank
	if ptr := a.autoEffort.Load(); ptr != nil {
		current = effortRank(levels, *ptr)
	}
	// Stage the escalation when the provider exposes more than two depths:
	// two failures raise one notch below the top, further failures (4+) reach
	// the top. With two or fewer levels, or when the user is already at the
	// penultimate level, jump straight to the top.
	targetRank := len(levels) - 1
	if a.turn.verifyFailures < 4 && len(levels) > 2 && userRank < len(levels)-2 {
		targetRank = len(levels) - 2
	}
	if targetRank <= current {
		return
	}
	target := levels[targetRank]
	a.autoEffort.Store(&target)
	a.svc.sink.Emit(event.Event{
		Kind: event.Notice, Level: event.LevelInfo, Code: event.NoticeCodeReasoningGovernor,
		Text:   fmt.Sprintf("verification failed repeatedly; raising reasoning effort to %s for the next request", target),
		Detail: fmt.Sprintf("consecutive verification failures=%d", a.turn.verifyFailures),
	})
}

func effortRank(levels []string, level string) int {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "" {
		return -1
	}
	for i, lv := range levels {
		if strings.EqualFold(strings.TrimSpace(lv), level) {
			return i
		}
	}
	return -1
}

type requestEffortKey struct{}

// WithRequestEffort carries the session's switched depth into a tool call, so a
// sub-agent that inherits its parent's effort inherits the one in force now and
// not the one the parent's provider was built with.
func WithRequestEffort(ctx context.Context, level string) context.Context {
	if level == "" {
		return ctx
	}
	return context.WithValue(ctx, requestEffortKey{}, level)
}
