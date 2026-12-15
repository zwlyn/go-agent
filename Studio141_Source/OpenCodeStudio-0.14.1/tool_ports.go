package main

import "context"

// Consumer-owned narrow ports for the legacy services. Core is the current
// implementation, but tool adapters no longer receive Core or its mutable maps.
// These interfaces are deliberately not a single mega-Service interface.
type fileToolPort interface {
	readNativeToolFile(id, root, raw, p string, ev *ToolEvidence) (string, bool, error)
	writeApproved(context.Context, string, string, string, *string, *string) (string, *Diff)
	editRanges(context.Context, string, string, string) (string, *Diff)
}
type commandToolPort interface {
	approve(context.Context, string, string, []string, string) bool
	newCommandCapture(string) *commandCapture
}
type tableToolPort interface {
	readSpreadsheet(context.Context, string, string) (string, error)
	querySpreadsheet(context.Context, string, string) (string, error)
	analyzeSpreadsheet(context.Context, string, string) (string, error)
	exportSpreadsheet(context.Context, string, string, string) (string, error)
}
type sessionToolPort interface {
	updateTodos(context.Context, string, string) (string, error)
	readSessionHistory(string, ToolCall) (string, error)
	readToolLog(context.Context, string, string) (string, error)
}
type networkToolPort interface {
	executeNetwork(context.Context, string, ToolCall) (string, error)
}
type mcpToolPort interface {
	executeMCP(context.Context, string, ToolCall) (string, *Diff)
	executeMCPBound(context.Context, string, ToolCall, *mcpBinding) (string, *Diff)
}
type browserToolPort interface {
	browserTool(context.Context, string, ToolCall, *ToolEvidence) (string, *Diff)
}
type terminalToolPort interface {
	terminalTool(context.Context, string, string, ToolCall, RuntimePolicy) (string, *Diff)
}
type backgroundToolPort interface {
	backgroundTool(context.Context, string, string, ToolCall, ...*ToolEvidence) (string, *Diff)
}
type basicToolPort interface {
	executeBasic(context.Context, string, string, ToolCall, *ToolEvidence) (string, *Diff)
}
type worktreeToolPort interface {
	executeWorktree(context.Context, string, string, ToolCall) (string, *Diff)
}

type toolPorts struct {
	files     fileToolPort
	commands  commandToolPort
	tables    tableToolPort
	sessions  sessionToolPort
	network   networkToolPort
	mcp       mcpToolPort
	browser   browserToolPort
	terminal  terminalToolPort
	jobs      backgroundToolPort
	basic     basicToolPort
	worktrees worktreeToolPort
}

func (c *Core) toolPorts() toolPorts {
	return toolPorts{files: c, commands: c, tables: c, sessions: c, network: c, mcp: c, browser: c, terminal: c, jobs: c, basic: c, worktrees: c}
}
