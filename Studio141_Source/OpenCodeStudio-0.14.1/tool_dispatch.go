package main

import (
	"context"
	"opencode-studio/internal/toolengine"
)

type toolScope struct {
	ports            toolPorts
	id, root         string
	policy           RuntimePolicy
	evidence         *ToolEvidence
	child            bool
	parallelTextOnly bool
	investigation    *investigationStore
	branch           int
}
type studioResult = toolengine.Result[*Diff]
type studioHandler = toolengine.Handler[toolScope, *Diff]

func legacyResult(text string, diff *Diff) studioResult { return studioResult{Text: text, Value: diff} }
func legacyError(e error) studioResult {
	return studioResult{Text: "ERROR: " + e.Error(), Status: toolengine.Failed}
}
func makeCall(t toolengine.Call) ToolCall {
	return ToolCall{ID: t.ID, Type: "function", Function: FunctionCall{Name: t.Name, Arguments: t.Arguments}}
}
func engineCall(t ToolCall) toolengine.Call {
	return toolengine.Call{ID: t.ID, Name: t.Function.Name, Arguments: t.Function.Arguments}
}
func (c *Core) toolScope(id, root string, ev *ToolEvidence, child bool) (toolScope, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mode := effectiveMode(c.sessions[id])
	if child {
		// Child tools are pure workspace inspection. Do not inject command,
		// session, file mutation, network or other parent service ports.
		return toolScope{id: id, root: root, child: true}, modeRead
	}
	return toolScope{ports: c.toolPorts(), id: id, root: root, policy: runtimePolicy(c.sessions[id]), evidence: ev}, mode
}
func (c *Core) execute(ctx context.Context, id, root string, t ToolCall) (string, *Diff) {
	return c.executeWithEvidence(ctx, id, root, t, nil)
}

// Trusted internal adapter; model calls require an advertised snapshot.
func (c *Core) executeWithEvidence(ctx context.Context, id, root string, t ToolCall, ev *ToolEvidence) (string, *Diff) {
	s, m := c.toolScope(id, root, ev, false)
	r := studioRegistry().ExecuteTrusted(ctx, s, engineCall(t), m)
	return r.Text, r.Value
}
func successResult(text string) studioResult {
	return studioResult{Text: text, Status: toolengine.Finished}
}
