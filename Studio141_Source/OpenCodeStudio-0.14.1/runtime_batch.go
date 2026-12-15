package main

import (
	"context"
	"encoding/json"
	"opencode-studio/internal/toolengine"
	"path/filepath"
	"strings"
)

const localReadParallelism = 4

// Deliberately narrower than ReadOnly: question, session rename, media-budget
// accounting, history and externally supplied MCP tools are not pure local reads.
func parallelLocalRead(t ToolCall, child bool, root string) bool {
	p, ok := studioRegistry().Policy(t.Function.Name)
	if !ok || !p.ReadOnly || p.Network || p.Browser || p.Tables || p.History {
		return false
	}
	switch t.Function.Name {
	case "list_files", "glob_files", "grep_text", "load_skill":
		return true
	case "read_file":
		if child {
			return true
		}
		var a struct{ Path string }
		if json.Unmarshal([]byte(t.Function.Arguments), &a) != nil {
			return false
		}
		p, e := safeProjectPath(root, a.Path, false)
		return e == nil && !nativeReadPath(p)
	default:
		return false
	}
}

func nativeReadPath(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".pdf":
		return true
	}
	return false
}

type recordedResult struct {
	text     string
	change   *Diff
	evidence ToolEvidence
}

func (c *Core) recordedBatchCall(ctx context.Context, id, dir string, t ToolCall, snapshot *toolengine.Snapshot, dynamic dynamicToolResolver, evidenceID string, parallel bool) recordedResult {
	text, change, ev := c.executeRecordedSnapshotScoped(ctx, id, dir, t, snapshot, dynamic, evidenceID, parallel)
	return recordedResult{text, change, ev}
}

const steeringSkipped = "ERROR: Tool was not started because new user steering arrived. Replan using the new user request; no operation was performed."
