package main

import (
	"fmt"
	"opencode-studio/internal/taskstate"
	"strings"
	"testing"
)

func TestAssumption142Routing(t *testing.T) {
	for _, x := range []struct {
		task string
		want bool
	}{
		{"Fix the failing behavior across multiple modules.", true},
		{"修复多个模块间的联动约束，保持数据一致", true},
		{"Repair the invoice transformation. The result must preserve identifiers from the manifest and must honor all configured amounts and limits.", true},
		{"Fix a typo in the title.", false},
		{"Create three modules", false},
		{"Add regression tests for multiple components", false},
		{"Explain this example:\n```go\n// fix all modules\n```", false},
	} {
		if got := assumptionScopedRisk(x.task); got != x.want {
			t.Errorf("%q: %t want %t", x.task, got, x.want)
		}
	}
	if !strings.Contains(assumptionBuilderPrompt, "do not invent requirements") || !strings.Contains(assumptionReviewerPrompt, "Do not demand speculative hidden requirements") {
		t.Fatal("uncertainty guard missing")
	}
}
func TestAssumption142ChangedSources(t *testing.T) {
	s := taskstate.New("t", 1)
	record := func(p, tool, status, hash string) {
		s.Records = append(s.Records, taskstate.Record{ResultPath: p, Tool: tool, Status: status, ResultSHA256: hash})
	}
	record("src/a.py", "write_file", "finished", "a")
	record("src/./a.py", "edit_file", "finished", "b")
	record("tests/test_a.py", "write_file", "finished", "c")
	record("src/b.py", "write_file", "failed", "d")
	record("src/c.py", "write_file", "finished", "")
	record("src/d.py", "read_file", "finished", "d")
	if assumptionChangedSources(s) != 1 {
		t.Fatal("false multi-source signal")
	}
	record("src/b.py", "edit_ranges", "finished", "d")
	if assumptionChangedSources(s) != 2 {
		t.Fatal("missed distinct source")
	}
}
func TestAssumption142EvidenceRetention(t *testing.T) {
	var e []ToolEvidence
	z := 0
	add := func(v ToolEvidence) { e = append(e, v); e = retainAssumptionEvidence(e, 8, coverageAnchor(e)) }
	for i := 0; i < 4; i++ {
		add(ToolEvidence{ID: fmt.Sprint("read", i), Tool: "read_file", Status: "finished", Input: fmt.Sprintf(`{"path":"config%d"}`, i)})
	}
	add(ToolEvidence{ID: "proof", Tool: "run_command", Status: "finished", ExitCode: &z})
	for i := 0; i < 30; i++ {
		add(ToolEvidence{ID: fmt.Sprint("late", i), Tool: "read_file", Status: "finished", Input: `{"path":"other"}`})
	}
	if len(e) != 8 || coverageAnchor(e) != "proof" || e[0].ID != "read0" || e[1].ID != "read1" || e[2].ID != "read2" {
		t.Fatalf("anchor/early reads lost: %+v", e)
	}
	add(ToolEvidence{ID: "mutate", Tool: "write_file", Status: "finished"})
	for i := 0; i < 30; i++ {
		add(ToolEvidence{ID: fmt.Sprint("after", i), Tool: "read_file", Status: "finished", Input: `{"path":"other"}`})
	}
	if coverageAnchor(e) != "" {
		t.Fatal("stale anchor resurrected")
	}
	d := assumptionEvidenceDigest(e)
	extra := append(append([]ToolEvidence(nil), e...), ToolEvidence{ID: "todo", Tool: "todowrite", Status: "finished"})
	if d != assumptionEvidenceDigest(extra) {
		t.Fatal("checklist claim changed proof fingerprint")
	}
	extra = append(extra, ToolEvidence{ID: "fresh", Tool: "run_command", Status: "finished", ExitCode: &z})
	if d == assumptionEvidenceDigest(extra) {
		t.Fatal("new evidence ignored")
	}
}
