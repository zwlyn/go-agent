package main

import (
	"encoding/json"
	"strings"
	"testing"

	"opencode-studio/internal/taskstate"
)

func Test126RecallProjectionBudgetAndWire(t *testing.T) {
	raw := []ChatMessage{{Role: "user", Content: "Extract active identifier"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("r1", "read_file", `{"path":"old.txt"}`)}}, {Role: "tool", ToolCallID: "r1", Content: "1: ACTIVE_ID=00aZ"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("r2", "read_file", `{"path":"new.txt"}`)}}, {Role: "tool", ToolCallID: "r2", Content: "2: unrelated"}}
	s := taskstate.New("task", 1)
	s.Add(taskstate.Record{Index: 3, ID: "e1", CallID: "r1", Tool: "read_file", Status: "finished"})
	s.ObserveRead(3, raw[2], "active identifier")
	base := []ChatMessage{{Role: "system", Content: "test"}, raw[0], raw[3], raw[4]}
	budget := ContextBudget{Limit: 4096, Reserve: 1024, Estimated: estimateRequestWithTools(base, nil)}
	updated, b := appendAutomaticRecall(base, budget, s, raw, "active identifier")
	if b.Estimated != estimateRequestWithTools(updated, nil) || !strings.Contains(updated[len(updated)-1].Content, "ACTIVE_ID=00aZ") || strings.Contains(base[len(base)-1].Content, "ACTIVE_ID") || b.Estimated <= budget.Estimated {
		t.Fatal(updated, b)
	}
	tight := budget
	tight.Limit = tight.Estimated + tight.Reserve
	v, b2 := appendAutomaticRecall(base, tight, s, raw, "active identifier")
	if b2 != tight || v[len(v)-1].Content != base[len(base)-1].Content {
		t.Fatal("recall displaced existing context")
	}
	visible := append([]ChatMessage{{Role: "system", Content: "test"}}, raw...)
	before := ContextBudget{Limit: 4096, Reserve: 1024, Estimated: estimateRequestWithTools(visible, nil)}
	v, b2 = appendAutomaticRecall(visible, before, s, raw, "active identifier")
	if b2 != before || v[len(v)-1].Content != visible[len(visible)-1].Content {
		t.Fatal("visible content duplicated")
	}
	ri, _ := responseInput(updated)
	r, _ := json.Marshal(ri)
	if !strings.Contains(string(r), "ACTIVE_ID=00aZ") || !strings.Contains(string(r), `"call_id":"r2"`) {
		t.Fatal("Responses projection lost recall or call identity", string(r))
	}
	ai, _, e := anthropicInput(updated)
	a, _ := json.Marshal(ai)
	if e != nil || !strings.Contains(string(a), "ACTIVE_ID=00aZ") || !strings.Contains(string(a), `"tool_use_id":"r2"`) {
		t.Fatal("Anthropic projection lost recall or call identity", e, string(a))
	}
}
