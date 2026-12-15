package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestContextDropsWholeTurns(t *testing.T) {
	h := []ChatMessage{{Role: "user", Content: strings.Repeat("旧内容", 1800)}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "old", Function: FunctionCall{Name: "read_file"}}}}, {Role: "tool", ToolCallID: "old", Content: "old result"}, {Role: "assistant", Content: "old answer"}, {Role: "user", Content: "latest task"}}
	got, b, e := prepareHistory(h, "system", 4096)
	if e != nil {
		t.Fatal(e)
	}
	if len(got) != 2 || got[1].Content != "latest task" || b.Dropped != 4 || len(h) != 5 {
		t.Fatalf("budget=%+v got=%d", b, len(got))
	}
	if !strings.Contains(got[0].Content, "omitted") {
		t.Fatal("missing disclosure")
	}
}
func TestContextPreservesToolPair(t *testing.T) {
	orig := strings.Repeat("中文文件内容\n", 4000)
	h := []ChatMessage{{Role: "user", Content: "active request"}, {Role: "assistant", ToolCalls: []ToolCall{{ID: "x", Function: FunctionCall{Name: "read_file", Arguments: `{"path":"a"}`}}}}, {Role: "tool", ToolCallID: "x", Content: orig}}
	got, b, e := prepareHistory(h, "system", 4096)
	if e != nil {
		t.Fatal(e)
	}
	if b.Shortened == 0 || b.Estimated > b.Limit-b.Reserve || len(got) != 4 || got[2].ToolCalls[0].ID != got[3].ToolCallID || !utf8.ValidString(got[3].Content) || h[2].Content != orig {
		t.Fatalf("budget=%+v", b)
	}
}
func TestContextOversizedActivePrompt(t *testing.T) {
	got, _, e := prepareHistory([]ChatMessage{{Role: "user", Content: strings.Repeat("大", 9000)}}, "system", 4096)
	if e == nil || got != nil {
		t.Fatal("oversized active request silently removed")
	}
}
func TestSearchProject(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"src", "node_modules", ".git"} {
		if e := os.Mkdir(filepath.Join(root, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, p := range []string{"src/a.go", "node_modules/b.go", ".git/c.go", "readme.txt"} {
		if e := os.WriteFile(filepath.Join(root, p), []byte("first\n查找目标\nthird"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	out, e := searchProject(context.Background(), root, "*.go", "查找目标", true)
	if e != nil || !strings.Contains(out, "src/a.go:2: 查找目标") || strings.Contains(out, "b.go") || strings.Contains(out, "c.go") || strings.Contains(out, "readme") {
		t.Fatalf("%s %v", out, e)
	}
	out, e = searchProject(context.Background(), root, "src/*.go", "", false)
	if e != nil || !strings.Contains(out, "src/a.go") {
		t.Fatalf("%s %v", out, e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = searchProject(ctx, root, "*", "", false); e == nil {
		t.Fatal("cancel ignored")
	}
}
func TestExactReplacementAmbiguity(t *testing.T) {
	before, after := "aa", "b"
	for _, s := range []string{"aaa", "aa aa", "no match"} {
		if _, e := replaceExact(s, &before, &after); e == nil {
			t.Fatal("ambiguous/missing accepted", s)
		}
	}
	got, e := replaceExact("start\r\naa\r\nend", &before, &after)
	if e != nil || got != "start\r\nb\r\nend" {
		t.Fatal(got, e)
	}
}
func TestEditApprovedAndConflict(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	p := filepath.Join(root, "code.txt")
	original := "head\nold\ntail\n"
	if e = os.WriteFile(p, []byte(original), 0600); e != nil {
		t.Fatal(e)
	}
	type result struct {
		out  string
		diff *Diff
	}
	done := make(chan result, 1)
	for _, conflict := range []bool{true, false} {
		if e = os.WriteFile(p, []byte(original), 0600); e != nil {
			t.Fatal(e)
		}
		go func() {
			out, d := c.execute(context.Background(), s.ID, root, ToolCall{Function: FunctionCall{Name: "edit_file", Arguments: `{"path":"code.txt","old_text":"old","new_text":"new"}`}})
			done <- result{out, d}
		}()
		var perm *Permission
		waitFor(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, v := range c.pendingPermissions() {
				perm = v
				return true
			}
			return false
		})
		b, _ := os.ReadFile(p)
		if string(b) != original || perm.Action != "edit_file" || !strings.Contains(perm.Message, "-old\n+new\n") {
			t.Fatal("approval preview or premature edit")
		}
		if conflict {
			os.WriteFile(p, []byte("external edit"), 0600)
		}
		c.mu.Lock()
		_ = c.permissions.Resolve(perm.SessionID, perm.ID, "once", nil)
		c.mu.Unlock()
		select {
		case r := <-done:
			b, _ = os.ReadFile(p)
			if conflict {
				if r.diff != nil || string(b) != "external edit" || !strings.Contains(r.out, "审批后文件变化") {
					t.Fatal(r, string(b))
				}
			} else {
				if r.diff == nil || r.diff.Patch != "-old\n+new\n" || string(b) != "head\nnew\ntail\n" {
					t.Fatal(r, string(b))
				}
			}
		case <-time.After(time.Second):
			t.Fatal("timed out")
		}
	}
}

func TestContextBudgetAccounting(t *testing.T) {
	var h []ChatMessage
	for i := 0; i < 100; i++ {
		h = append(h, ChatMessage{Role: "user", Content: strings.Repeat("问", 200)}, ChatMessage{Role: "assistant", Content: strings.Repeat("reply", 300)})
	}
	h = append(h, ChatMessage{Role: "user", Content: "current"})
	got, b, e := prepareHistory(h, "system", 4096)
	if e != nil || b.Estimated != estimateRequest(got) || b.Dropped == 0 || got[len(got)-1].Content != "current" {
		t.Fatal(b, e)
	}
}
