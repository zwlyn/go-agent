package main

import (
	"context"
	"opencode-studio/internal/toolengine"
)

type approvalDecision uint8

const (
	approvalDeny approvalDecision = iota
	approvalAsk
	approvalAllow
)

// approvalPolicy is evaluated for every resource-level approval. Full access
// applies to all registered, mode-available tools, not a second name allowlist.
// Dynamic MCP handlers share one canonical action after binding/schema checks.
// Questions use their separate answer flow and are not authorization requests.
func approvalPolicy(mode, action string, network bool) approvalDecision {
	p, known := studioRegistry().Policy(action)
	if action == "mcp_call" {
		p, known = toolengine.Policy{}, true
	}
	if !known || action == "question" || !validMode(mode) || !p.AllowsMode(mode) || (p.Network && !network) {
		return approvalDeny
	}
	switch mode {
	case modeFull:
		return approvalAllow
	case modeEdit:
		if p.WorkspaceWrite {
			return approvalAllow
		}
	case modeRead, modePlan:
		if !p.Network || p.Browser {
			return approvalDeny
		}
	}
	return approvalAsk
}

// Caller holds c.mu. A missing, archived, or closed session can never authorize.
func (c *Core) approvalDecisionLocked(ctx context.Context, id, action string) approvalDecision {
	s := c.sessions[id]
	if c.closed || ctx.Err() != nil || s == nil || s.Time.Archived != 0 {
		return approvalDeny
	}
	return approvalPolicy(effectiveMode(s), action, networkEnabled(c.preferences))
}

func (c *Core) approve(ctx context.Context, id, action string, resources []string, detail string) bool {
	c.mu.Lock()
	switch c.approvalDecisionLocked(ctx, id, action) {
	case approvalDeny:
		c.mu.Unlock()
		return false
	case approvalAllow:
		c.mu.Unlock()
		return true
	}
	p := Permission{ID: uid(), SessionID: id, Action: action, Resources: resources, Message: detail}
	ticket, e := c.permissions.Register(ctx, p)
	if e != nil {
		c.mu.Unlock()
		return false
	}
	c.emit("permission.requested", map[string]string{"sessionID": id})
	c.mu.Unlock()
	defer c.emit("permission.resolved", map[string]string{"sessionID": id})
	r := ticket.Wait()
	if !r.Granted || r.Cancelled {
		return false
	}
	// The user may have disabled networking or the session may have been closed
	// while a request waited for approval. Recheck before dispatching the action.
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.approvalDecisionLocked(ctx, id, action) != approvalDeny
}
