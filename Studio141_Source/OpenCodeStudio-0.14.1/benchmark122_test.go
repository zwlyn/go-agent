package main

import (
	"testing"
)

func Test122ScenarioGuards(t *testing.T) {
	for _, tc := range []struct {
		scenario, name, args string
		allow                bool
	}{
		{"ledger", "read_file", `{"path":"eligibility.go"}`, true},
		{"ledger", "write_file", `{"path":"report_test.go","content":"bad"}`, false},
		{"ledger", "write_file", `{"path":"report.go","content":"package ledger"}`, true},
		{"ledger", "run_command", `{"program":"go","args":["test","./..."],"workdir":".."}`, false},
		{"sql", "read_file", `{"path":"test_hidden.py"}`, false},
		{"sql", "write_file", `{"path":"schema.sql","content":"bad"}`, false},
		{"sql", "write_file", `{"path":"query.sql","content":"select 1"}`, true},
		{"sql", "run_command", `{"program":"python3","args":["-m","unittest","-v"]}`, true},
		{"sql", "run_command", `{"program":"python3","args":["-c","print(1)"]}`, false},
		{"discovery", "discover_tools", `{"group":"worktree"}`, true},
		{"discovery", "discover_tools", `{"group":"all"}`, false},
		{"discovery", "opencode_worktree_list", `{}`, true},
		{"discovery", "opencode_worktree_create", `{"name":"bad"}`, false},
		{"discovery", "run_command", `{"program":"git","args":["status"]}`, false},
	} {
		t.Run(tc.scenario+tc.name+tc.args, func(t *testing.T) {
			f, e := benchmarkScenario(tc.scenario)
			if e != nil {
				t.Fatal(e)
			}
			q := benchRequest{Tools: []map[string]any{toolDef(tc.name, "fixture", map[string]any{})}}
			m := ChatMessage{Role: "assistant", ToolCalls: []ToolCall{testCall("x", tc.name, tc.args)}}
			if got := benchValidateFixture(m, q, f) == nil; got != tc.allow {
				t.Fatalf("allowed=%v want=%v", got, tc.allow)
			}
		})
	}
	if _, e := benchmarkScenario("unknown"); e == nil {
		t.Fatal("unknown fixture accepted")
	}
}
func Test122GitExpectedOutput(t *testing.T) {
	if !verifyBenchmarkGit("refs/heads/feature/ledger\nrefs/heads/main\n") || verifyBenchmarkGit("refs/heads/main\nrefs/heads/feature/ledger\n") || verifyBenchmarkGit("refs/heads/main\n") {
		t.Fatal("invalid exact branch check")
	}
}
