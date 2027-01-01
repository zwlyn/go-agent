package control

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/runtime/agent"
	"reasonix/internal/state/sessionstore"
)

type hugeReadTool struct{}

func (hugeReadTool) Name() string        { return "huge_read" }
func (hugeReadTool) Description() string { return "read a huge output" }
func (hugeReadTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (hugeReadTool) ReadOnly() bool { return true }
func (hugeReadTool) Execute(context.Context, json.RawMessage) (string, error) {
	return strings.Repeat("x", 12000), nil
}

type recordingTurns struct {
	mu      sync.Mutex
	turns   [][]provider.Chunk
	call    int
	request []provider.Request
}

func (s *recordingTurns) Name() string { return "recording" }
func (s *recordingTurns) Stream(_ context.Context, req provider.Request) (<-chan provider.Chunk, error) {
	s.mu.Lock()
	s.request = append(s.request, req)
	i := s.call
	if i >= len(s.turns) {
		i = len(s.turns) - 1
	}
	s.call++
	ch := make(chan provider.Chunk, len(s.turns[i]))
	for _, c := range s.turns[i] {
		ch <- c
	}
	close(ch)
	s.mu.Unlock()
	return ch, nil
}

func TestMidTurnRolloverRotatesAndContinuesSynchronously(t *testing.T) {
	dir := testenv.TempDir(t)
	prov := &recordingTurns{turns: [][]provider.Chunk{
		{{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "call_1", Name: "huge_read", Arguments: `{}`}}, {Type: provider.ChunkDone}},
		textTurn("continued after rotation"),
	}}
	reg := tool.NewRegistry()
	reg.Add(hugeReadTool{})
	ag := agent.New(prov, reg, sessionstore.NewSession("sys"), agent.Options{
		ContextWindow: 4000, CompactRatio: 0.9, RolloverRatio: 0.5,
	}, event.Discard)
	var events []event.Event
	c := New(Options{
		Runner: ag, Executor: ag, SystemPrompt: "sys", SessionDir: dir, Label: "test",
		RolloverRatio: 0.5,
		Sink:          event.FuncSink(func(e event.Event) { events = append(events, e) }),
	})
	sourcePath := sessionstore.NewSessionPath(dir, "test")
	c.SetSessionPath(sourcePath)
	if err := c.Run(context.Background(), "start the long task"); err != nil {
		t.Fatalf("Run with mid-turn rollover: %v", err)
	}
	if c.SessionPath() == sourcePath || c.SessionPath() == "" {
		t.Fatalf("session path = %q, want a rotated continuation", c.SessionPath())
	}
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if len(prov.request) != 2 {
		t.Fatalf("provider requests = %d, want 2 (interrupted + continuation)", len(prov.request))
	}
	second := prov.request[1].Messages
	foundHandoff := false
	foundContinue := false
	for _, m := range second {
		if strings.Contains(m.Content, "Host continuity handoff") {
			foundHandoff = true
		}
		if strings.Contains(m.Content, "rotated this session") {
			foundContinue = true
		}
	}
	if !foundHandoff || !foundContinue {
		t.Fatalf("continuation request missing handoff/continuation prompt: handoff=%v continue=%v", foundHandoff, foundContinue)
	}
	if len(second) == 0 || second[0].Role != provider.RoleSystem || second[0].Content != "sys" {
		t.Fatalf("continuation request lost its system prompt: first=%+v", second)
	}
	foundNotice := false
	for _, e := range events {
		if e.Kind == event.Notice && e.Code == event.NoticeCodeContextRollover {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatal("expected a context_rollover notice")
	}
	// The continuation turn must also be durable on disk: a handoff-only child
	// has no copied system prompt, and the controller must re-seed it rather
	// than silently refusing every snapshot for lack of a system message.
	saved, err := sessionstore.LoadSession(c.SessionPath())
	if err != nil {
		t.Fatalf("load rotated session: %v", err)
	}
	if len(saved.Messages) < 3 || saved.Messages[0].Role != provider.RoleSystem || saved.Messages[0].Content != "sys" {
		t.Fatalf("rotated session transcript not persisted (messages=%d): %+v", len(saved.Messages), saved.Messages)
	}
}

func TestMidTurnRolloverContinuesAsynchronously(t *testing.T) {
	dir := testenv.TempDir(t)
	prov := &recordingTurns{turns: [][]provider.Chunk{
		{{Type: provider.ChunkToolCall, ToolCall: &provider.ToolCall{ID: "call_1", Name: "huge_read", Arguments: `{}`}}, {Type: provider.ChunkDone}},
		textTurn("async continuation finished"),
	}}
	reg := tool.NewRegistry()
	reg.Add(hugeReadTool{})
	ag := agent.New(prov, reg, sessionstore.NewSession("sys"), agent.Options{
		ContextWindow: 4000, CompactRatio: 0.9, RolloverRatio: 0.5,
	}, event.Discard)
	c := New(Options{
		Runner: ag, Executor: ag, SessionDir: dir, Label: "test",
		RolloverRatio: 0.5, Sink: event.Discard,
	})
	sourcePath := sessionstore.NewSessionPath(dir, "test")
	c.SetSessionPath(sourcePath)
	c.Send("start the async long task")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		prov.mu.Lock()
		reqs := len(prov.request)
		prov.mu.Unlock()
		if reqs >= 2 && c.SessionPath() != sourcePath && !c.turnActive() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	prov.mu.Lock()
	reqs := len(prov.request)
	prov.mu.Unlock()
	t.Fatalf("async mid-turn rollover did not finish: requests=%d path=%q active=%v", reqs, c.SessionPath(), c.turnActive())
}

func TestResumeAfterMidTurnRolloverContinuesInAdoptedChildWithoutRotatingAgain(t *testing.T) {
	dir := testenv.TempDir(t)
	sourcePath := sessionstore.NewSessionPath(dir, "source")
	if err := sessionstore.NewSession("sys").Save(sourcePath); err != nil {
		t.Fatal(err)
	}
	childPath := sessionstore.NewSessionPath(dir, "child")
	child := sessionstore.NewSession("sys")
	child.Add(provider.Message{Role: provider.RoleUser, Content: "earlier work"})
	if err := child.Save(childPath); err != nil {
		t.Fatal(err)
	}
	if err := sessionstore.SaveBranchMeta(childPath, sessionstore.BranchMeta{ParentID: sessionstore.BranchID(sourcePath)}); err != nil {
		t.Fatal(err)
	}
	prov := &recordingTurns{turns: [][]provider.Chunk{
		textTurn("continued in adopted child"),
	}}
	ag := agent.New(prov, tool.NewRegistry(), sessionstore.NewSession("sys"), agent.Options{
		ContextWindow: 4000, CompactRatio: 0.9, RolloverRatio: 0.5,
	}, event.Discard)
	c := New(Options{
		Runner: ag, Executor: ag, SessionDir: dir, Label: "test",
		RolloverRatio: 0.5, Sink: event.Discard,
	})
	if err := c.Resume(child, childPath); err != nil {
		t.Fatalf("Resume adopted child: %v", err)
	}
	c.resumeAfterMidTurnRollover(false, sourcePath, 0)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		prov.mu.Lock()
		n := len(prov.request)
		prov.mu.Unlock()
		if n >= 1 && !c.turnActive() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	prov.mu.Lock()
	defer prov.mu.Unlock()
	if len(prov.request) != 1 {
		t.Fatalf("provider requests = %d, want 1 continuation in adopted child", len(prov.request))
	}
	if c.SessionPath() != childPath {
		t.Fatalf("session path = %q, want adopted child %q", c.SessionPath(), childPath)
	}
	foundContinue := false
	for _, m := range prov.request[0].Messages {
		if strings.Contains(m.Content, midTurnRolloverContinuePrompt) {
			foundContinue = true
		}
		if strings.Contains(m.Content, midTurnRolloverContinueInPlacePrompt) {
			t.Fatalf("adopted child was wrongly treated as rotation-unavailable in-place continuation")
		}
	}
	if !foundContinue {
		t.Fatal("continuation prompt for an already-rotated child was not delivered")
	}
}
