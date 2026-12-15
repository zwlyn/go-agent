package main

import (
	"context"
	"encoding/json"
	"errors"
	"opencode-studio/internal/toolengine"
)

func handleShell(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	var a struct{ Background bool }
	if json.Unmarshal([]byte(t.Arguments), &a) == nil && a.Background {
		return handleBackground(ctx, s, t)
	}
	return handleBasic(ctx, s, t)
}
func handleNetwork(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.network.executeNetwork(ctx, s.id, makeCall(t))
	if errors.Is(e, errNetworkDenied) {
		return studioResult{Text: "用户拒绝联网请求；不要绕过审批。", Status: toolengine.Denied}
	}
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleMCP(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.mcp.executeMCP(ctx, s.id, makeCall(t)))
}
func handleBrowser(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.browser.browserTool(ctx, s.id, makeCall(t), s.evidence))
}
func handleTerminal(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.terminal.terminalTool(ctx, s.id, s.root, makeCall(t), s.policy))
}
func handleBackground(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.jobs.backgroundTool(ctx, s.id, s.root, makeCall(t), s.evidence))
}
func handleWorktree(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.worktrees.executeWorktree(ctx, s.id, s.root, makeCall(t)))
}
func handleBasic(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.basic.executeBasic(ctx, s.id, s.root, makeCall(t), s.evidence))
}
func handleRanges(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	return legacyResult(s.ports.files.editRanges(ctx, s.id, s.root, t.Arguments))
}
func handleAnalyze(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.tables.analyzeSpreadsheet(ctx, s.id, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleExport(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.tables.exportSpreadsheet(ctx, s.id, s.root, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return legacyResult(text, nil)
}
func handleQuery(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.tables.querySpreadsheet(ctx, s.id, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleTable(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.tables.readSpreadsheet(ctx, s.id, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleTodo(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.sessions.updateTodos(ctx, s.id, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleHistory(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.sessions.readSessionHistory(s.id, makeCall(t))
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleLog(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	text, e := s.ports.sessions.readToolLog(ctx, s.id, t.Arguments)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
