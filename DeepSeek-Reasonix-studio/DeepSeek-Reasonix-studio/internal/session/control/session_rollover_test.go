package control

import (
	"strings"
	"testing"

	"reasonix/internal/contract/provider"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
)

func TestRolloverPreservesSourceAndStartsBoundedChild(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	source := c.SessionPath()
	before := c.History()
	path, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.Rollover()
	if err != nil || again != path {
		t.Fatalf("same source revision created another child: %q %v", again, err)
	}
	if c.SessionPath() != source || path == source {
		t.Fatal("rollover changed the active session before the frontend opens the child")
	}
	old, err := sessionstore.LoadSession(source)
	if err != nil || len(old.Messages) != len(before) {
		t.Fatalf("source history changed: %v", err)
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(child.Messages) != 1 || !child.Messages[0].HostAuthored {
		t.Fatalf("expected a single host handoff, got %+v", child.Messages)
	}
	body := child.Messages[0].Content
	for _, want := range []string{"first prompt", "second prompt", "second answer", sessionstore.BranchID(source)} {
		if !strings.Contains(body, want) {
			t.Errorf("handoff missing %q", want)
		}
	}
	meta, ok, err := sessionstore.LoadBranchMeta(path)
	if err != nil || !ok || meta.Continuation == nil || meta.Continuation.Sequence != 2 || meta.ParentID != sessionstore.BranchID(source) {
		t.Fatalf("bad continuation metadata: %+v %v", meta, err)
	}
	infos, err := sessionstore.ListSessions(c.SessionDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range infos {
		if info.Path == path {
			return
		}
	}
	t.Fatal("handoff-only child must be visible before its first user turn")
}

func TestRolloverHandoffDoesNotSummarizeItself(t *testing.T) {
	body := rolloverHandoff([]provider.Message{
		{Role: provider.RoleUser, HostAuthored: true, Content: "old synthetic summary"},
		{Role: provider.RoleUser, Content: strings.Repeat("长", rolloverHandoffBytes)},
		{Role: provider.RoleUser, Content: "next requirement"},
		{Role: provider.RoleAssistant, Content: "latest answer"},
	}, nil, "segment2", sessionstore.ContinuationMeta{RootID: "root", Sequence: 3})
	if len(body) > rolloverHandoffBytes || strings.Contains(body, "old synthetic summary") || !strings.Contains(body, "omitted") || !strings.Contains(body, "next requirement") {
		t.Fatalf("incorrect bounded handoff (%d bytes): %.600s", len(body), body)
	}
}

func TestRolloverRefusesRunningTurn(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.mu.Lock()
	c.gate.running = true
	c.mu.Unlock()
	_, err := c.Rollover()
	c.mu.Lock()
	c.gate.running = false
	c.mu.Unlock()
	if err != ErrTurnRunning {
		t.Fatalf("expected busy refusal, got %v", err)
	}
}

func TestRolloverThreshold(t *testing.T) {
	if got := RolloverThreshold(131072, 98304, 0.60); got != 78643 {
		t.Fatalf("rollover threshold: %d", got)
	}
	if got := RolloverThreshold(131072, 65536, 0.60); got != 65536 {
		t.Fatalf("rollover cannot be later than compaction: %d", got)
	}
	if got := RolloverThreshold(0, 0, 0.60); got != 0 {
		t.Fatalf("unknown window cannot trigger: %d", got)
	}
}

func TestRolloverRestoresStructuredTodoState(t *testing.T) {
	c, ag, _ := runTwoTurns(t)
	ag.SeedTodoState([]evidence.TodoItem{
		{StepID: "completed-id", Content: "first", Status: "completed"},
		{StepID: "pending-id", Content: "second", Status: "in_progress"},
	})
	path, err := c.Rollover()
	if err != nil {
		t.Fatal(err)
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(child.Messages) != 2 || !provider.IsContinuationTodoSnapshot(child.Messages[1]) {
		t.Fatalf("expected a separate typed task record, got %+v", child.Messages)
	}
	if len(provider.ModelMessages(child.Messages)) != 1 {
		t.Fatal("local task record must not be replayed as a tool result")
	}
	if err := c.Resume(child, path); err != nil {
		t.Fatal(err)
	}
	todos := c.Todos()
	if len(todos) != 2 || todos[0].StepID != "completed-id" || todos[0].Status != "completed" || todos[1].StepID != "pending-id" || todos[1].Status != "in_progress" {
		t.Fatalf("canonical task state did not survive rollover: %+v", todos)
	}
}
