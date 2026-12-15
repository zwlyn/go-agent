package message

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHistoryProjection(t *testing.T) {
	h := []ChatMessage{{Role: "user", Content: "医院中文", Reasoning: "PRIVATE", Images: []ImageSnapshot{{Data: "BINARY"}}}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "active", Function: FunctionCall{Name: "read_session_history", Arguments: "SECRET"}}}}, {Role: "tool", Content: "PENDING"}}
	q, _ := ParseHistoryQuery(`{"index":1,"chars":3}`)
	v, e := SelectHistory(h, "active", q)
	if e != nil {
		t.Fatal(e)
	}
	h[0].Content = "changed"
	s, e := v.Render()
	if e != nil || !strings.Contains(s, "医院中") || strings.Contains(s, "PRIVATE") || strings.Contains(s, "BINARY") {
		t.Fatal(s, e)
	}
	q = HistoryQuery{}
	v, e = SelectHistory(h, "active", q)
	if e != nil {
		t.Fatal(e)
	}
	s, _ = v.Render()
	if strings.Contains(s, "SECRET") || strings.Contains(s, "PENDING") || !strings.Contains(s, `"total_records":1`) {
		t.Fatal(s)
	}
}
func TestRecoveryBothStateShapes(t *testing.T) {
	v := []DisplayMessage{{Content: []Part{{State: map[string]string{"status": "pending"}}, {State: map[string]any{"status": "running"}}, {State: map[string]any{"status": "finished"}}}}}
	InterruptPending(v)
	b, _ := json.Marshal(v)
	if strings.Count(string(b), "interrupted") != 2 || !strings.Contains(string(b), "finished") {
		t.Fatal(string(b))
	}
}
