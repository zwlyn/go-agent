package main

import (
	"strings"
	"testing"
)

func TestProseRepair141Routing(t *testing.T) {
	for _, c := range []struct {
		task string
		want bool
	}{
		{"Repair the parser and preserve existing output. Add a regression test.", true},
		{"修复计算逻辑，保留原来的校验并添加回归测试", true},
		{"Fix the typo", false},
		{"Create a regression test for a new feature", false},
		{"Explain how to preserve the test results", false},
		{"Repair the crash, add a regression test", false},
		{"Repair the bug and preserve formatting", false},
	} {
		if got := proseRepairReview(c.task); got != c.want {
			t.Errorf("%q: got %v want %v", c.task, got, c.want)
		}
	}
}
func TestTodo141ContractMatchesValidation(t *testing.T) {
	desc, _ := todoDefinition()["function"].(map[string]any)
	d, _ := desc["description"].(string)
	for _, token := range []string{"24 items", "one in_progress", "320 bytes"} {
		if !strings.Contains(d, token) {
			t.Fatalf("undocumented validation constraint %q: %s", token, d)
		}
	}
	if validateTodos([]Todo{{Content: "a", Status: "in_progress"}, {Content: "b", Status: "in_progress"}}) == nil {
		t.Fatal("multiple active tasks allowed unexpectedly")
	}
}
