package taskstate

import (
	"encoding/json"
	"opencode-studio/internal/message"
	"strings"
	"testing"
)

func TestAutomaticRecallProvenanceAndBudget(t *testing.T) {
	h := []message.ChatMessage{{Role: "user", Content: "old"}, {Role: "tool", Content: "ACTIVE_ID=OLD", ToolCallID: "old"}, {Role: "user", Content: "提取医院编码及 active identifier"}, {Role: "assistant"}, {Role: "tool", ToolCallID: "read", Content: "1: 干扰\n2: 医院编码：000Ab\n3: ACTIVE_ID=00aZ-007\n4: API_KEY=sk-test\n5: unrelated=ignore\n6: ACTIVE_ID=00aZ-007\n"}}
	s := New("task", 3)
	s.Add(Record{Index: 2, ID: "old", CallID: "old", Tool: "read_file", Status: "finished"})
	s.Add(Record{Index: 5, ID: "good", CallID: "read", Tool: "read_file", Status: "finished"})
	q := s.QueryText(h, "preserve active identifier and 医院编码")
	s.ObserveRead(2, h[1], q)
	s.ObserveRead(5, h[4], q)
	s.ObserveRead(5, h[4], q)
	if len(s.Candidates) != 3 {
		t.Fatal(s.Candidates)
	}
	got := s.Recall(h, q, nil)
	if len(got) != 2 {
		t.Fatal(got)
	}
	for _, n := range got {
		rs := []rune(h[n.Record-1].Content)
		if string(rs[n.CharOffset:n.CharOffset+len([]rune(n.Text))]) != n.Text || n.EvidenceID != "good" || strings.Contains(n.Text, "sk-test") {
			t.Fatal(n)
		}
	}
	if r := s.Recall(h, q, func(n Note) bool { return true }); len(r) != 0 {
		t.Fatal(r)
	}
	if r := s.Recall(h, "unrelated", nil); len(r) != 0 {
		t.Fatal(r)
	}
	b, _ := json.Marshal(s)
	var restored State
	if e := json.Unmarshal(b, &restored); e != nil || len(restored.Recall(h, q, nil)) != 2 {
		t.Fatal(e)
	}
	clone := s.Clone()
	clone.Candidates[0].EvidenceID = "fake"
	if s.Candidates[0].EvidenceID == "fake" {
		t.Fatal("clone aliases candidate index")
	}
	s.Add(Record{Index: 6, Status: "pending"})
	s.Start(6, true)
	if r := s.Recall(h, q, nil); len(r) != 0 {
		t.Fatal("stale auto recall", r)
	}
}
func TestAutomaticRecallRejectsUnsuccessfulAndNonText(t *testing.T) {
	s := New("x", 1)
	h := message.ChatMessage{Role: "tool", ToolCallID: "r", Content: "1: ACTIVE_ID=00aZ"}
	for _, tt := range []struct {
		tool, status string
		media        bool
	}{{"read_file", "failed", false}, {"run_command", "finished", false}, {"read_file", "finished", true}} {
		s.Records = nil
		s.Add(Record{Index: 2, Tool: tt.tool, Status: tt.status, CallID: "r", ID: "r"})
		v := h
		if tt.media {
			v.Images = []message.ImageSnapshot{{Name: "test"}}
		}
		s.ObserveRead(2, v, "active identifier")
		if len(s.Candidates) != 0 {
			t.Fatal(tt)
		}
	}
}
func TestAutomaticRecallCaps(t *testing.T) {
	s := New("x", 1)
	h := []message.ChatMessage{{Role: "user", Content: "active"}}
	for i := 2; i < 80; i++ {
		v := message.ChatMessage{Role: "tool", ToolCallID: "r", Content: "1: ACTIVE_ID=" + strings.Repeat("x", 200)}
		s.Add(Record{Index: i, Tool: "read_file", Status: "finished", CallID: "r", ID: "r"})
		h = append(h, v)
		s.ObserveRead(i, v, "active")
	}
	if len(s.Candidates) != MaxCandidates {
		t.Fatal(len(s.Candidates))
	}
	if len(s.Recall(h, "active", nil)) != 1 {
		t.Fatal("duplicate results")
	}
}
