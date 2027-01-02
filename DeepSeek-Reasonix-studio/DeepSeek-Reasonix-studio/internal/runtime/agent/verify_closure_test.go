package agent

import (
	"context"
	"strings"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/sessionstore"
)

func TestVerifyNudgeInjectsOneBoundedReminderAfterUnverifiedEdit(t *testing.T) {
	sink := &phaseSink{}
	reg := tool.NewRegistry()
	reg.Add(fakeTool{name: "write_file", readOnly: false, writesPaths: true})
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{toolCallChunk("w1", "write_file", `{"path":"a.go","content":"package a"}`), {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "done"}, {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "done; no check is available here"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	a := New(prov, reg, sess, Options{
		VerifyNudge:        true,
		WriteWorkspaceRoot: testenv.TempDir(t),
		CheckTargetAccess:  allowTestFileAccess,
		ProjectChecks:      nil,
	}, sink)
	if err := a.Run(context.Background(), "add a.go helper"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.call != 3 {
		t.Fatalf("provider calls = %d, want 3 (tool call, final, nudged final)", prov.call)
	}
	nudges := 0
	for _, m := range sess.Messages {
		if m.Role == provider.RoleUser && m.HostAuthored && strings.Contains(m.Content, "Host verification check before finishing") {
			nudges++
		}
	}
	if nudges != 1 {
		t.Fatalf("verification nudges = %d, want exactly 1", nudges)
	}
	if sink.completions != 1 {
		t.Fatalf("completion summaries = %d, want 1", sink.completions)
	}
	if sink.lastVerdict != "partial" || len(sink.lastGaps) == 0 {
		t.Fatalf("completion verdict = %q gaps=%v, want partial with gap kinds", sink.lastVerdict, sink.lastGaps)
	}
}

func TestVerifyNudgeStaysSilentWhenNoMutationHappened(t *testing.T) {
	sink := &phaseSink{}
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{{Type: provider.ChunkText, Text: "hello"}, {Type: provider.ChunkDone}},
	}}
	a := New(prov, tool.NewRegistry(), sessionstore.NewSession("sys"), Options{VerifyNudge: true}, sink)
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.call != 1 {
		t.Fatalf("provider calls = %d, want 1", prov.call)
	}
	if sink.completions != 1 || sink.lastVerdict != "complete" {
		t.Fatalf("completion = %d verdict=%q, want 1 complete", sink.completions, sink.lastVerdict)
	}
}

func TestPostEditDiagnosticsAppendToEditResult(t *testing.T) {
	reg := tool.NewRegistry()
	reg.Add(fakeTool{name: "write_file", readOnly: false, writesPaths: true})
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{toolCallChunk("w1", "write_file", `{"path":"a.go","content":"package a"}`), {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "fixed"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	var gotPaths []string
	a := New(prov, reg, sess, Options{
		WriteWorkspaceRoot: testenv.TempDir(t),
		CheckTargetAccess:  allowTestFileAccess,
		PostEditDiagnostics: func(_ context.Context, paths []string) string {
			gotPaths = append([]string(nil), paths...)
			return "1 diagnostic(s) in a.go:\n3:1 error: boom"
		},
	}, event.Discard)
	if err := a.Run(context.Background(), "edit a.go"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(gotPaths) == 0 || gotPaths[0] != "a.go" {
		t.Fatalf("diagnostic paths = %v, want [a.go]", gotPaths)
	}
	res := toolResult(sess, "write_file")
	if !strings.Contains(res, "Host post-edit diagnostics") || !strings.Contains(res, "3:1 error: boom") {
		t.Fatalf("tool result missing post-edit diagnostics:\n%s", res)
	}
}

// The host's targeted check suggestion for a Python edit is
// `python -m py_compile`, so a model that follows that suggestion must clear
// the verification gap rather than being told the check was not recognized.
func TestPythonCompileVerificationClearsCompletionGap(t *testing.T) {
	sink := &phaseSink{}
	reg := tool.NewRegistry()
	reg.Add(fakeTool{name: "write_file", readOnly: false, writesPaths: true})
	reg.Add(fakeTool{name: "bash"})
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{toolCallChunk("w1", "write_file", `{"path":"existing.py","content":"value = 2\n"}`), {Type: provider.ChunkDone}},
		{toolCallChunk("b1", "bash", `{"command":"python3 -m py_compile existing.py"}`), {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "updated and verified"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	a := New(prov, reg, sess, Options{
		VerifyNudge:        true,
		WriteWorkspaceRoot: testenv.TempDir(t),
		CheckTargetAccess:  allowTestFileAccess,
		ProjectChecks:      nil,
	}, sink)
	if err := a.Run(context.Background(), "change existing.py to value 2"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if prov.call != 3 {
		t.Fatalf("provider calls = %d, want 3 (write, compile, final)", prov.call)
	}
	if sink.completions != 1 || sink.lastVerdict != "complete" || len(sink.lastGaps) != 0 {
		t.Fatalf("completion = %d verdict=%q gaps=%v, want complete with no gaps",
			sink.completions, sink.lastVerdict, sink.lastGaps)
	}
	for _, m := range sess.Messages {
		if m.Role == provider.RoleUser && m.HostAuthored && strings.Contains(m.Content, "Host verification check before finishing") {
			t.Fatalf("verification nudge was injected after a recognized py_compile check: %q", m.Content)
		}
	}
}
