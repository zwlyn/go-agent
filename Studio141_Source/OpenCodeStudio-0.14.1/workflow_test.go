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

func workflowSession(t *testing.T, c *Core) Session {
	t.Helper()
	var s Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{}, 200), &s)
	return s
}
func TestPermissionModes(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	change := func(mode string, confirm bool, code int) {
		request(t, c, "POST", base+"/mode", map[string]any{"mode": mode, "confirm": confirm}, code)
	}
	write := func(name string) (string, *Diff) {
		return c.execute(context.Background(), s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "write_file", Arguments: fmt.Sprintf(`{"path":%q,"content":"safe"}`, name)}})
	}
	change(modeRead, false, 200)
	for _, d := range toolsForMode(modeRead) {
		name := d["function"].(map[string]any)["name"].(string)
		if !readTool(name) {
			t.Fatal("non-read tool exposed", name)
		}
	}
	if len(toolsForMode(modeRead)) < 6 {
		t.Fatal("missing read tools")
	}
	v, _ := write("blocked.txt")
	if !strings.Contains(v, "只读") {
		t.Fatal(v)
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "blocked.txt")); !os.IsNotExist(e) {
		t.Fatal("read-only wrote file")
	}
	v, _ = c.execute(context.Background(), s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "run_command", Arguments: `{"program":"whatever","args":[]}`}})
	if !strings.Contains(v, "只读") {
		t.Fatal(v)
	}
	change(modeEdit, false, 200)
	if _, d := write("auto.txt"); d == nil {
		t.Fatal("auto edit failed")
	}
	if b, e := os.ReadFile(filepath.Join(s.Location.Directory, "auto.txt")); e != nil || string(b) != "safe" {
		t.Fatal("wrong content", e)
	}
	// Automatic file edits must not silently authorize command execution.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- c.approve(ctx, s.ID, "run_command", []string{"test"}, "test") }()
	var id string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k := range c.pendingPermissions() {
			id = k
			return true
		}
		return false
	})
	request(t, c, "POST", base+"/permission/"+id+"/reply", map[string]string{"decision": "reject"}, 200)
	if <-done {
		t.Fatal("command approved")
	}
	change(modeFull, false, 400)
	change(modeFull, true, 200)
	if !c.approve(ctx, s.ID, "run_command", nil, "test") {
		t.Fatal("full mode did not approve")
	}
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if effectiveMode(restored.sessions[s.ID]) != modeAsk {
		t.Fatal("full access survived restart")
	}
	var fork Session
	json.Unmarshal(request(t, c, "POST", base+"/fork", map[string]string{}, 200), &fork)
	if fork.PermissionMode != modeAsk {
		t.Fatal("full access inherited")
	}
	change("bogus", true, 400)
}
func TestQueueLifecycleAndApprovalStatus(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []ChatMessage }
		json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch count.Add(1) {
		case 1:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"queued.txt\",\"content\":\"approved\"}"}}]}}]}`)
		case 2:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"first done"}}]}`)
		case 3:
			if req.Messages[len(req.Messages)-1].Content != "second" {
				t.Error("queue ordering")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"second done"}}]}`)
		default:
			t.Error("unexpected model request")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test"}, 200), &m)
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "first"}, 200)
	var p string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k := range c.pendingPermissions() {
			p = k
			return true
		}
		return false
	})
	var states map[string]TaskState
	json.Unmarshal(request(t, c, "GET", "/api/session/status", nil, 200), &states)
	if states[s.ID].State != "approval" || states[s.ID].Pending != 1 {
		t.Fatal(states)
	}
	request(t, c, "POST", base+"/mode", map[string]string{"mode": modeEdit}, 409)
	request(t, c, "POST", base+"/inbox", map[string]string{"text": "second"}, 200)
	request(t, c, "POST", base+"/inbox", map[string]string{"text": "remove this"}, 200)
	var q []QueuedPrompt
	json.Unmarshal(request(t, c, "GET", base+"/inbox", nil, 200), &q)
	if len(q) != 2 {
		t.Fatal(q)
	}
	request(t, c, "DELETE", base+"/inbox/"+q[1].ID, nil, 200)
	request(t, c, "POST", base+"/permission/"+p+"/reply", map[string]string{"decision": "once"}, 200)
	request(t, c, "POST", base+"/permission/"+p+"/reply", map[string]string{"decision": "once"}, 404)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if count.Load() != 3 {
		t.Fatal(count.Load())
	}
	c.mu.Lock()
	if c.sessions[s.ID].LastState != "succeeded" || len(c.sessions[s.ID].Queue) != 0 {
		t.Error("queue not cleared")
	}
	c.mu.Unlock()
}
func TestInterruptedQueuePaused(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if count.Add(1) == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"cancelled.txt\",\"content\":\"no\"}"}}]}}]}`)
		} else {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"resumed"}}]}`)
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test"}, 200), &m)
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "first"}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.pendingPermissions()) > 0 })
	request(t, c, "POST", base+"/inbox", map[string]string{"text": "later"}, 200)
	request(t, c, "POST", base+"/interrupt", map[string]string{}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if count.Load() != 1 {
		t.Fatal("queue ran after cancellation")
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "cancelled.txt")); !os.IsNotExist(e) {
		t.Fatal("cancelled write happened")
	}
	c.mu.Lock()
	if c.sessions[s.ID].LastState != "interrupted" || len(c.sessions[s.ID].Queue) != 1 {
		t.Error("wrong paused state")
	}
	c.mu.Unlock()
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "skip queue"}, 409)
	request(t, c, "POST", base+"/inbox/resume", map[string]string{}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if count.Load() != 2 {
		t.Fatal("resume failed")
	}
}
