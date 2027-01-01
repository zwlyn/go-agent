package delegation

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
)

type captureForkProvider struct {
	mu   sync.Mutex
	reqs []provider.Request
}

func (*captureForkProvider) Name() string { return "capture" }

func (p *captureForkProvider) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	ch := make(chan provider.Chunk, 2)
	ch <- provider.Chunk{Type: provider.ChunkText, Text: "fork answer"}
	ch <- provider.Chunk{Type: provider.ChunkDone}
	close(ch)
	return ch, nil
}

type staticForkParent struct{ fp agent.ForkParent }

func (s staticForkParent) ForkParentSnapshot() agent.ForkParent { return s.fp }

type textSchemaTool struct{ name string }

func (t textSchemaTool) Name() string            { return t.name }
func (t textSchemaTool) Description() string     { return t.name + " tool" }
func (t textSchemaTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t textSchemaTool) ReadOnly() bool          { return true }
func (t textSchemaTool) Execute(context.Context, json.RawMessage) (string, error) {
	return "ok", nil
}

func TestForkInheritsExactSystemToolsHistoryAndPlaceholderResult(t *testing.T) {
	parentReg := tool.NewRegistry()
	parentReg.Add(textSchemaTool{name: "zeta_tool"})
	parentReg.Add(textSchemaTool{name: "alpha_tool"})
	capProv := &captureForkProvider{}
	parent := []provider.Message{
		{Role: provider.RoleSystem, Content: "PARENT-SYSTEM"},
		{Role: provider.RoleUser, Content: "PARENT-PRIOR-REQUEST"},
		{Role: provider.RoleAssistant, Content: "working", ToolCalls: []provider.ToolCall{{ID: "call_1", Name: "alpha_tool", Arguments: `{}`}}},
	}
	fp := agent.ForkParent{
		Messages:     parent,
		SystemPrompt: "PARENT-SYSTEM",
		Registry:     parentReg,
		Provider:     capProv,
		ModelRef:     "deepseek-reasoner",
		Effort:       "max",
	}
	ctx := agent.WithForkParentSource(context.Background(), staticForkParent{fp: fp})
	r := NewRunner(RunnerOptions{
		Registry:      tool.NewRegistry(),
		Provider:      &captureForkProvider{},
		ContextWindow: 128000,
		MaxDepth:      2,
		MaxSteps:      5,
		SystemPrompt:  "FRESH-BASE",
		RunOptions: func(context.Context, int, *provider.Pricing, int, int) agent.Options {
			return agent.Options{}
		},
	})
	out, err := r.Run(ctx, RunSpec{Task: "CHILD-TASK", Context: "fork", Index: 0})
	if err != nil {
		t.Fatalf("fork run: %v", err)
	}
	if strings.TrimSpace(out.Answer) != "fork answer" {
		t.Fatalf("answer = %q", out.Answer)
	}
	capProv.mu.Lock()
	defer capProv.mu.Unlock()
	if len(capProv.reqs) != 1 {
		t.Fatalf("captured requests = %d, want 1", len(capProv.reqs))
	}
	req := capProv.reqs[0]
	if len(req.Messages) < 4 {
		t.Fatalf("fork request lost parent history: %+v", req.Messages)
	}
	if req.Messages[0].Content != "PARENT-SYSTEM" {
		t.Fatalf("system = %q, want parent system", req.Messages[0].Content)
	}
	if req.Messages[1].Content != "PARENT-PRIOR-REQUEST" {
		t.Fatalf("prior user = %q", req.Messages[1].Content)
	}
	foundPlaceholder := false
	for _, m := range req.Messages {
		if m.Role == provider.RoleTool && m.ToolCallID == "call_1" && m.Content == forkPlaceholderToolResult {
			foundPlaceholder = true
		}
	}
	if !foundPlaceholder {
		t.Fatalf("fork request missing placeholder tool result: %+v", req.Messages)
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role != provider.RoleUser || !strings.Contains(last.Content, "CHILD-TASK") {
		t.Fatalf("last message = %+v, want user task", last)
	}
	if req.EffortOverride != "max" {
		t.Fatalf("effort override = %q, want inherited parent max", req.EffortOverride)
	}
	// Exact parent tool set and order (no fresh 3-tool narrowing).
	var names []string
	for _, s := range req.Tools {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "alpha_tool,zeta_tool" {
		t.Fatalf("fork tools = %v, want exact parent order", names)
	}
	// Parent registry must stay intact (fork operates on a clone).
	if parentReg.Len() != 2 {
		t.Fatalf("parent registry mutated: len=%d", parentReg.Len())
	}
}

func TestForkChildCannotSpawnNestedAgents(t *testing.T) {
	r := NewRunner(RunnerOptions{MaxDepth: 3})
	if _, err := r.Run(withForkChild(context.Background()), RunSpec{Task: "nested"}); err == nil || !strings.Contains(err.Error(), "cannot start further sub-agents") {
		t.Fatalf("nested fork spawn error = %v", err)
	}
}
