package control

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"context"
	"reasonix/internal/contract/provider"
	"reasonix/internal/safety/evidence"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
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

func TestRolloverHandoffSummarizesLargeTaskList(t *testing.T) {
	todos := []evidence.TodoItem{
		{StepID: "s0", Content: "正在处理关键迁移步骤 KEEP-THIS", Status: "in_progress"},
	}
	for i := 0; i < 35; i++ {
		todos = append(todos, evidence.TodoItem{
			StepID:  "s" + strings.Repeat("x", 4),
			Content: strings.Repeat("很长的历史步骤说明", 12) + strings.Repeat("x", 40),
			Status:  "completed",
		})
	}
	// The legacy JSON quote would exceed 4 KiB and drop the whole list.
	if raw, _ := json.Marshal(todos); len(raw) <= 4096 {
		t.Fatalf("fixture should exceed the old 4 KiB cutoff: %d", len(raw))
	}
	body := rolloverHandoff(nil, todos, "parent", sessionstore.ContinuationMeta{RootID: "root", Sequence: 2})
	if !strings.Contains(body, "Task state") || !strings.Contains(body, "36 items") || !strings.Contains(body, "KEEP-THIS") {
		t.Fatalf("large task list lost its summary:\n%.1200s", body)
	}
	if !strings.Contains(body, "more items omitted") {
		t.Fatalf("bounded todo summary did not disclose omitted items:\n%.1200s", body)
	}
	if len(body) > rolloverHandoffBytes {
		t.Fatalf("handoff exceeded byte budget: %d", len(body))
	}
}

func TestRolloverHandoffKeepsOlderRequirementsAndMidTurnAssistantText(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.RoleUser, Content: "老背景：部署约定\n硬性要求：必须保留配置 ALPHA-111\n其他说明"},
		{Role: provider.RoleAssistant, Content: "收到。"},
	}
	for i := 1; i <= 5; i++ {
		msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: "后续普通指令 " + string(rune('0'+i))})
	}
	msgs = append(msgs, provider.Message{
		Role: provider.RoleAssistant, Content: "已修改 foo.go 并通过测试 GAMMA-222",
		ToolCalls: []provider.ToolCall{{ID: "call-1", Name: "edit"}},
	})
	body := rolloverHandoff(msgs, nil, "parent", sessionstore.ContinuationMeta{RootID: "root", Sequence: 2})
	if !strings.Contains(body, "ALPHA-111") || !strings.Contains(body, "Requirement candidates") {
		t.Fatalf("older requirement line not surfaced:\n%.1500s", body)
	}
	if !strings.Contains(body, "GAMMA-222") || !strings.Contains(body, "with tool calls") {
		t.Fatalf("mid-turn assistant text not carried:\n%.1500s", body)
	}
	if len(body) > rolloverHandoffBytes {
		t.Fatalf("handoff exceeded byte budget: %d", len(body))
	}
}

func TestRolloverCarriesGoalStateToContinuation(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	c.SetGoal("finish the migration")
	source := c.SessionPath()
	path, err := c.Rollover()
	if err != nil {
		t.Fatalf("rollover with active goal: %v", err)
	}
	raw, err := os.ReadFile(goalStatePath(path))
	if err != nil {
		t.Fatalf("continuation goal sidecar missing: %v", err)
	}
	var state goalState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatalf("parse continuation goal state: %v", err)
	}
	if state.Goal != "finish the migration" || state.Status != GoalStatusRunning {
		t.Fatalf("continuation goal state = %+v", state)
	}
	if c.SessionPath() != source {
		t.Fatal("rollover must not switch the active session before the frontend opens the child")
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, path); err != nil {
		t.Fatalf("resume continuation: %v", err)
	}
	if c.Goal() != "finish the migration" || c.GoalStatus() != GoalStatusRunning {
		t.Fatalf("resumed goal = %q (%s), want finish the migration (%s)", c.Goal(), c.GoalStatus(), GoalStatusRunning)
	}
}

func TestRolloverCarriesActiveGoalToChild(t *testing.T) {
	c, _, _ := runTwoTurns(t)
	if err := c.SetGoalDurable("ship the release safely"); err != nil {
		t.Fatal(err)
	}
	path, err := c.Rollover()
	if err != nil {
		t.Fatalf("goal session rollover refused: %v", err)
	}
	raw, err := os.ReadFile(store.SessionGoalState(path))
	if err != nil || !strings.Contains(string(raw), "ship the release safely") {
		t.Fatalf("child goal sidecar missing: %s err=%v", raw, err)
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Resume(child, path); err != nil {
		t.Fatal(err)
	}
	if c.Goal() != "ship the release safely" {
		t.Fatalf("goal did not survive into child: %q", c.Goal())
	}
}

func TestConstraintLedgerRidesTurnsAndRollover(t *testing.T) {
	c, ag, _ := runTwoTurns(t)
	prompt := "只改 internal/api 目录，不要修改 public 签名"
	if err := c.runOneTurn(context.Background(), orchestratedTurn{input: prompt, raw: prompt}); err != nil {
		t.Fatalf("constraint turn: %v", err)
	}
	var lastUser string
	for _, m := range ag.Session().Snapshot() {
		if m.Role == provider.RoleUser && !m.HostAuthored {
			lastUser = m.Content
		}
	}
	if !strings.Contains(lastUser, "<task-constraints>") || !strings.Contains(lastUser, "不要修改 public 签名") {
		t.Fatalf("projected turn missing constraint ledger:\n%s", lastUser)
	}
	path, err := c.Rollover()
	if err != nil {
		t.Fatalf("rollover: %v", err)
	}
	child, err := sessionstore.LoadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(child.Messages) == 0 || !strings.Contains(child.Messages[0].Content, "<task-constraints>") || !strings.Contains(child.Messages[0].Content, "不要修改 public 签名") {
		t.Fatalf("continuation handoff missing constraint ledger: %+v", child.Messages)
	}
	if err := c.Resume(child, path); err != nil {
		t.Fatalf("resume continuation: %v", err)
	}
	composed := c.compose("继续", "继续", true)
	if !strings.Contains(composed, "<task-constraints>") || !strings.Contains(composed, "不要修改 public 签名") {
		t.Fatalf("continuation turn lost constraint ledger:\n%s", composed)
	}
}
