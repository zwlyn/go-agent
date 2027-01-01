package agent

import (
	"context"

	"reasonix/internal/contract/agentcomposition"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
)

// ForkParent is the exact execution context a forked sub-agent needs in order
// to present the same provider prefix as its parent: identical system message
// and history, tool registry (and therefore schemas), provider, model and
// reasoning effort. The conversation is cloned by value; the registry is
// cloned by the caller before any child-side restriction.
type ForkParent struct {
	Messages     []provider.Message
	SystemPrompt string
	Registry     *tool.Registry
	Provider     provider.Provider
	ModelRef     string
	Effort       string
	Composition  *agentcomposition.Binding
}

// ForkParentSource is installed on every tool-call context by the owning agent
// and materialized only when a fork actually runs, so normal tool calls do not
// pay for a transcript copy.
type ForkParentSource interface {
	ForkParentSnapshot() ForkParent
}

type forkParentKey struct{}

// WithForkParentSource binds a lazy fork-parent provider to ctx.
func WithForkParentSource(ctx context.Context, src ForkParentSource) context.Context {
	if ctx == nil || src == nil {
		return ctx
	}
	return context.WithValue(ctx, forkParentKey{}, src)
}

// ForkParentFrom returns the fork parent snapshot when ctx belongs to an agent
// that can provide one.
func ForkParentFrom(ctx context.Context) (ForkParent, bool) {
	if ctx == nil {
		return ForkParent{}, false
	}
	src, ok := ctx.Value(forkParentKey{}).(ForkParentSource)
	if !ok || src == nil {
		return ForkParent{}, false
	}
	fp := src.ForkParentSnapshot()
	return fp, fp.Provider != nil || fp.Registry != nil || len(fp.Messages) > 0
}

// ForkParentSnapshot captures the parent's exact request-visible context.
func (a *Agent) ForkParentSnapshot() ForkParent {
	if a == nil {
		return ForkParent{}
	}
	sess := a.Session()
	if sess == nil {
		return ForkParent{}
	}
	raw := sess.Snapshot()
	msgs := make([]provider.Message, len(raw))
	copy(msgs, raw)
	system := ""
	if len(msgs) > 0 && msgs[0].Role == provider.RoleSystem {
		system = msgs[0].Content
	}
	return ForkParent{
		Messages:     msgs,
		SystemPrompt: system,
		Registry:     a.svc.tools,
		Provider:     a.svc.prov,
		ModelRef:     a.ModelRef(),
		Effort:       a.effectiveRequestEffort(),
		Composition:  sess.Composition(),
	}
}
