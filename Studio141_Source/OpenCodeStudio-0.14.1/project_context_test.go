package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func putProject(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(text), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestProjectContextDiscovery(t *testing.T) {
	root := t.TempDir()
	putProject(t, root, "AGENTS.md", "use test-first")
	putProject(t, root, "CLAUDE.md", "fallback")
	putProject(t, root, ".opencode/skills/test/SKILL.md", "---\nname: test\ndescription: test project\n---\nSECRET_SKILL_BODY")
	putProject(t, root, ".agents/skills/test/SKILL.md", "---\ndescription: duplicate\n---\nwrong")
	putProject(t, root, ".agents/skills/other/SKILL.md", "---\ndescription: other\n---\ncontent")
	putProject(t, root, ".claude/skills/invalid/SKILL.md", "not a skill")
	pc := inspectProject(root)
	if len(pc.Rules) != 1 || pc.Rules[0].Path != "AGENTS.md" || len(pc.Skills) != 2 {
		t.Fatalf("%+v", pc)
	}
	prompt := projectPrompt(pc, nil)
	if !strings.Contains(prompt, "use test-first") || !strings.Contains(prompt, "test project") || strings.Contains(prompt, "SECRET_SKILL_BODY") || strings.Contains(prompt, "fallback") {
		t.Fatal(prompt)
	}
	loaded, e := loadProjectSkill(root, "test")
	if e != nil || !strings.Contains(loaded, "SECRET_SKILL_BODY") {
		t.Fatal(loaded, e)
	}
	if _, e = loadProjectSkill(root, "../test"); e == nil {
		t.Fatal("path traversal accepted")
	}
	if e = os.Remove(filepath.Join(root, "AGENTS.md")); e != nil {
		t.Fatal(e)
	}
	if pc = inspectProject(root); len(pc.Rules) != 1 || pc.Rules[0].Path != "CLAUDE.md" {
		t.Fatal(pc)
	}
	putProject(t, root, "AGENTS.md", strings.Repeat("x", ruleLimit+1))
	if pc = inspectProject(root); len(pc.Rules) != 0 || len(pc.Warnings) == 0 {
		t.Fatal(pc)
	}
}
func TestProjectContextRejectsExternalLinks(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	putProject(t, outside, "AGENTS.md", "outside secret")
	if e := os.Symlink(filepath.Join(outside, "AGENTS.md"), filepath.Join(root, "AGENTS.md")); e != nil {
		t.Skip(e)
	}
	pc := inspectProject(root)
	if len(pc.Rules) != 0 || len(pc.Warnings) == 0 {
		t.Fatal(pc)
	}
}
func TestPlanAndTodoEndToEnd(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		for _, tool := range v.Tools {
			f := tool["function"].(map[string]any)
			if f["name"] == "write_file" || f["name"] == "run_command" || f["name"] == "edit_file" {
				t.Error("write tool exposed in plan mode")
			}
		}
		if len(v.Messages) == 0 || !strings.Contains(v.Messages[0].Content, "PROJECT_CONVENTION") || !strings.Contains(v.Messages[0].Content, "Plan mode") {
			t.Error("missing plan or project context")
		}
		w.Header().Set("Content-Type", "application/json")
		msg := ChatMessage{Role: "assistant"}
		switch calls.Add(1) {
		case 1:
			msg.ToolCalls = []ToolCall{{ID: "plan1", Type: "function", Function: FunctionCall{Name: "todowrite", Arguments: `{"todos":[{"content":"检查项目","status":"in_progress"},{"content":"制定计划","status":"pending"}]}`}}, {ID: "bad1", Type: "function", Function: FunctionCall{Name: "write_file", Arguments: `{"path":"should-not-exist.txt","content":"bad"}`}}}
		case 2:
			if !strings.Contains(v.Messages[len(v.Messages)-1].Content, "检查项目") || !strings.Contains(v.Messages[len(v.Messages)-1].Content, "[Host Runtime state;") {
				t.Error("todo state not injected")
			}
			found := false
			for _, m := range v.Messages {
				if m.ToolCallID == "bad1" && strings.Contains(m.Content, "禁止") {
					found = true
				}
			}
			if !found {
				t.Error("missing backend refusal")
			}
			msg.Content = "计划完成，请切换权限后实施。"
		default:
			t.Error("unexpected round")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer server.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	putProject(t, s.Location.Directory, "AGENTS.md", "PROJECT_CONVENTION")
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "plan test", "model": "test", "baseURL": server.URL + "/v1", "context": 65536}, 200), &m)
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/mode", map[string]string{"mode": "plan"}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "plan then attempt write"}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "should-not-exist.txt")); !os.IsNotExist(e) {
		t.Fatal("plan wrote file")
	}
	var todos []Todo
	json.Unmarshal(request(t, c, "GET", base+"/todos", nil, 200), &todos)
	if len(todos) != 2 || todos[0].Status != "in_progress" {
		t.Fatal(todos)
	}
	if c.sessions[s.ID].LastState != "succeeded" {
		t.Fatal(c.sessions[s.ID].LastState)
	}
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if len(restored.sessions[s.ID].Todos) != 2 || effectiveMode(restored.sessions[s.ID]) != modePlan {
		t.Fatal("persist failed")
	}
}
func TestTodoValidation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	for _, args := range []string{`{}`, `{"todos":null}`, `{"todos":[{"content":"a","status":"wrong"}]}`, `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`} {
		v, _ := c.execute(context.Background(), s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "todowrite", Arguments: args}})
		if !strings.HasPrefix(v, "ERROR:") {
			t.Fatal(fmt.Sprintf("accepted %s: %s", args, v))
		}
	}
	if len(c.sessions[s.ID].Todos) != 0 {
		t.Fatal("invalid updates persisted")
	}
}
