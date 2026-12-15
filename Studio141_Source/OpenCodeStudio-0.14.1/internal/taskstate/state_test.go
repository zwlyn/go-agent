package taskstate

import (
	"encoding/json"
	"opencode-studio/internal/message"
	"strings"
	"testing"
)

func TestPinExactEvidenceAndEpoch(t *testing.T) {
	h := []message.ChatMessage{{Role: "user", Content: "old task"}, {Role: "tool", Content: "OLD-ONLY", ToolCallID: "old"}, {Role: "user", Content: "new task"}, {Role: "assistant"}, {Role: "tool", ToolCallID: "same", Content: "甲乙\nACTIVE=00aZ"}, {Role: "tool", ToolCallID: "same", Content: "FAKE-FAILED"}, {Role: "tool", ToolCallID: "command", Content: "COMMAND-ONLY"}}
	s := New("task", 3)
	for _, r := range []Record{{Index: 2, ID: "old", CallID: "old", Tool: "read_file", Status: "finished"}, {Index: 5, ID: "good", CallID: "same", Tool: "read_file", Status: "finished"}, {Index: 6, ID: "bad", CallID: "same", Tool: "read_file", Status: "failed"}, {Index: 7, ID: "cmd", CallID: "command", Tool: "run_command", Status: "finished"}} {
		s.Add(r)
	}
	if e := s.Pin([]string{"ACTIVE=00aZ"}, h); e != nil {
		t.Fatal(e)
	}
	n := s.Notes[0]
	if n.Record != 5 || n.CharOffset != 3 || n.EvidenceID != "good" {
		t.Fatal(n)
	}
	for _, v := range [][]string{{"OLD-ONLY"}, {"FAKE-FAILED"}, {"COMMAND-ONLY"}, {"ACTIVE=00AZ"}, {"ACTIVE=00aZ", "ACTIVE=00aZ"}, {strings.Repeat("a", 257)}, nil} {
		if e := s.Pin(v, h); e == nil || len(s.Notes) != 1 || s.Notes[0] != n {
			t.Fatal("invalid memory changed state", v, e)
		}
	}
	s.Add(Record{Index: 8, Status: "pending"})
	s.Start(8, true)
	if n.Epoch == s.Epoch {
		t.Fatal("write did not make historical")
	}
	s.Add(Record{Index: 9, Status: "pending"})
	s.Interrupt()
	if s.find(8).Status != "unknown" || s.find(9).Status != "not_started" {
		t.Fatal(s.Records)
	}
	b, _ := json.Marshal(s)
	var restored State
	if e := json.Unmarshal(b, &restored); e != nil || restored.Notes[0] != n {
		t.Fatal(e)
	}
	clone := restored.Clone()
	if e := clone.Pin([]string{}, h); e != nil || len(clone.Notes) != 0 || len(restored.Notes) != 1 {
		t.Fatal(e)
	}
}
func TestBoundedRecordLedger(t *testing.T) {
	s := New("x", 1)
	s.Add(Record{Index: 2, Status: "running"})
	for i := 3; i < MaxRecords+50; i++ {
		s.Add(Record{Index: i, Status: "finished"})
	}
	if len(s.Records) != MaxRecords || s.find(2) == nil || s.OmittedRecords == 0 {
		t.Fatal(len(s.Records), s.OmittedRecords)
	}
	s.Interrupt()
	if s.find(2).Status != "unknown" {
		t.Fatal("unknown lost")
	}
}
