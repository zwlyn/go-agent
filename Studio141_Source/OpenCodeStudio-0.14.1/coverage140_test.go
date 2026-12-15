package main

import (
	"strings"
	"testing"
)

func TestCoverage140Parsing(t *testing.T) {
	for _, x := range []struct {
		in string
		n  int
	}{{"Observed symptoms:\n- one\n- two\n- three\n\nOther text", 3}, {"## 验收条件\n1、甲\n2、乙", 2}, {"```\nAcceptance criteria:\n- one\n- two\n```", 0}, {"- ordinary\n- list", 0}, {"Acceptance criteria:\n- one\n\nSymptoms:\n- two\n- three", 3}, {"Acceptance criteria:\n- one", 0}, {"**Acceptance criteria:**\n- one\n- two", 2}} {
		c, e := explicitCoverage(x.in)
		if e != nil || len(c) != x.n {
			t.Errorf("%q got %v %v", x.in, c, e)
		}
	}
	if _, e := explicitCoverage("Acceptance criteria:\n" + strings.Repeat("- item\n", 25)); e == nil {
		t.Fatal("silently dropped criteria")
	}
}
func TestCoverage140FreshAnchor(t *testing.T) {
	z := 0
	one := 1
	cmd := ToolEvidence{ID: "cmd", Tool: "run_command", Status: "finished", ExitCode: &z}
	for _, x := range []struct {
		ev   ToolEvidence
		want string
	}{{ToolEvidence{ID: "read", Tool: "read_file", Status: "finished"}, "cmd"}, {ToolEvidence{ID: "todo", Tool: "todowrite", Status: "finished"}, "cmd"}, {ToolEvidence{ID: "write", Tool: "write_file", Status: "finished"}, ""}, {ToolEvidence{ID: "bad", Tool: "run_command", Status: "failed", ExitCode: &one}, ""}, {ToolEvidence{ID: "bg", Tool: "shell", Status: "finished", ExitCode: &z, JobID: "job"}, ""}, {ToolEvidence{ID: "unknown", Tool: "unknown_mcp", Status: "finished"}, ""}} {
		if got := coverageAnchor([]ToolEvidence{cmd, x.ev}); got != x.want {
			t.Errorf("%s got %q", x.ev.Tool, got)
		}
	}
}
