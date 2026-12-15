package main

import (
	"context"
	"fmt"
	"opencode-studio/internal/toolengine"
)

// Stable local identity is independent of a provider's tool-call ID. Metadata is
// stored with the display part; provider messages keep their original call/reply shape.
type ToolEvidence struct {
	ID              string `json:"id"`
	Tool            string `json:"tool"`
	CallID          string `json:"call_id"`
	Status          string `json:"status"`
	Input           string `json:"input"`
	Output          string `json:"output"`
	Change          string `json:"change,omitempty"`
	ExitCode        *int   `json:"exit_code,omitempty"`
	JobID           string `json:"job_id,omitempty"`
	JobStatus       string `json:"job_status,omitempty"`
	LogID           string `json:"log_id,omitempty"`
	Captured        int64  `json:"captured_bytes,omitempty"`
	Total           int64  `json:"total_bytes,omitempty"`
	Duration        int64  `json:"duration_ms"`
	images          []ImageSnapshot
	pdfs            []PDFSnapshot
	preflight       bool     // executor-confirmed rejection before any operation
	recoveryKey     string   // actual executable/args/cwd, runtime-only
	recoveryAliases []string // stronger equivalent validations, executor-owned
}

// Validate the advertised schema subset used by our tools. A bad call becomes a
// paired error observation, not an unpaired protocol failure or a side effect.
func validateAdvertisedCall(t ToolCall, tools []map[string]any) error {
	return toolengine.ValidateCall(t.Function.Name, t.Function.Arguments, tools)
}
func capEvidence(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return clipTool(s, n)
}
func (c *Core) executeRecorded(ctx context.Context, id, root string, t ToolCall, tools []map[string]any, evidenceID string) (string, *Diff, ToolEvidence) {
	snapshot, e := toolengine.NewSnapshot(tools)
	if e != nil {
		r := legacyError(e)
		return r.Text, nil, ToolEvidence{ID: evidenceID, CallID: t.ID, Tool: t.Function.Name, Status: string(r.Status), Input: capEvidence(t.Function.Arguments, 2048), Output: capEvidence(r.Text, 4096)}
	}
	_, dynamic := c.mcpProjection(modeAsk, 0)
	return c.executeRecordedSnapshot(ctx, id, root, t, &snapshot, dynamic, evidenceID)
}
func (c *Core) executeRecordedSnapshot(ctx context.Context, id, root string, t ToolCall, snapshot *toolengine.Snapshot, dynamic dynamicToolResolver, evidenceID string) (string, *Diff, ToolEvidence) {
	return c.executeRecordedSnapshotScoped(ctx, id, root, t, snapshot, dynamic, evidenceID, false)
}
func (c *Core) executeRecordedSnapshotScoped(ctx context.Context, id, root string, t ToolCall, snapshot *toolengine.Snapshot, dynamic dynamicToolResolver, evidenceID string, parallel bool) (string, *Diff, ToolEvidence) {
	ev := ToolEvidence{ID: evidenceID, CallID: t.ID, Tool: t.Function.Name, Input: capEvidence(t.Function.Arguments, 2048)}
	scope, mode := c.toolScope(id, root, &ev, false)
	scope.parallelTextOnly = parallel
	r := studioRegistry().Execute(ctx, scope, engineCall(t), mode, snapshot, dynamic)
	result, change := r.Text, r.Value
	if ev.Status == "" || r.Status == toolengine.Interrupted {
		ev.Status = string(r.Status)
	}
	ev.preflight = ev.Status == string(toolengine.Failed) && (ev.preflight || r.Preflight)
	ev.Duration = r.Duration.Milliseconds()
	ev.Output = capEvidence(result, 4096)
	if change != nil {
		ev.Change = change.File + "\n" + capEvidence(change.Patch, 2048)
	}
	return result, change, ev
}
func evidenceState(ev ToolEvidence, args, result string) map[string]string {
	m := map[string]string{"status": ev.Status, "input": args, "output": result, "toolCallID": ev.CallID, "evidenceID": ev.ID, "durationMs": fmt.Sprint(ev.Duration)}
	if ev.ExitCode != nil {
		m["exitCode"] = fmt.Sprint(*ev.ExitCode)
	}
	if ev.JobID != "" {
		m["jobID"] = ev.JobID
		m["jobStatus"] = ev.JobStatus
	}
	if ev.LogID != "" {
		m["logID"] = ev.LogID
		m["capturedBytes"] = fmt.Sprint(ev.Captured)
		m["totalBytes"] = fmt.Sprint(ev.Total)
	}
	return m
}

// Keep executor-owned evidence authoritative. This wrapper never alters input,
// changes permissions, retries, or invokes a handler more than once.
func withExecutionEvidence(next studioHandler) studioHandler {
	return func(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
		r := next(ctx, s, t)
		if s.evidence != nil && s.evidence.Status != "" {
			r.Status = toolengine.Status(s.evidence.Status)
		}
		return r
	}
}
