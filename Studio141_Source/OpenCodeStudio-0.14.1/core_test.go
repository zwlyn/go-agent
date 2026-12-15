package main

import (
	"bytes"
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
	"time"
)

func request(t *testing.T, c *Core, method, path string, data any, code int) json.RawMessage {
	t.Helper()
	var b []byte
	if data != nil {
		b, _ = json.Marshal(data)
	}
	w := httptest.NewRecorder()
	c.route(w, httptest.NewRequest(method, path, bytes.NewReader(b)))
	if w.Code != code {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	var ret struct{ Data json.RawMessage }
	json.Unmarshal(w.Body.Bytes(), &ret)
	return ret.Data
}
func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	until := time.Now().Add(6 * time.Second)
	for time.Now().Before(until) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out")
}
func TestAgentEndToEnd(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer secret-test-key" {
			t.Error("invalid provider request")
			w.WriteHeader(400)
			return
		}
		var v struct {
			Messages []ChatMessage
			Tools    []any
			Stream   bool
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil || len(v.Tools) != len(toolsForSession(modeAsk, false)) || !v.Stream {
			t.Errorf("bad request: %v", e)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(d any) { b, _ := json.Marshal(d); fmt.Fprintf(w, "data: %s\n\n", b); w.(http.Flusher).Flush() }
		switch count.Add(1) {
		case 1:
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_1", "function": map[string]any{"name": "write_file", "arguments": "{\"path\":\"hello.txt\","}}}}}}})
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": "\"content\":\"hello Go\"}"}}}}, "finish_reason": "tool_calls"}}})
		case 2:
			if last := v.Messages[len(v.Messages)-1]; last.Role != "tool" || last.ToolCallID != "call_1" || !strings.Contains(last.Content, "已写入") {
				t.Errorf("missing actual tool result: %+v", last)
			}
			send(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": "文件已创建"}, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": 200, "completion_tokens": 10}})
		default:
			t.Error("extra model round")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "Test", "baseURL": server.URL + "/v1", "model": "test", "apiKey": "secret-test-key", "stream": true, "context": 4096}, 200), &m)
	var s Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "真实写入"}, 200), &s)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "创建文件"}, 200)
	var p Permission
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, v := range c.pendingPermissions() {
			p = *v
			return true
		}
		return false
	})
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "hello.txt")); !os.IsNotExist(e) {
		t.Fatal("file created before approval")
	}
	request(t, c, "POST", base+"/permission/"+p.ID+"/reply", map[string]string{"decision": "once"}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	b, e := os.ReadFile(filepath.Join(s.Location.Directory, "hello.txt"))
	if e != nil || string(b) != "hello Go" {
		t.Fatalf("write failed: %s %v", b, e)
	}
	var messages []DisplayMessage
	json.Unmarshal(request(t, c, "GET", base+"/message", nil, 200), &messages)
	if len(messages) != 3 || messages[0].Content[0].Text != "文件已创建" {
		t.Fatalf("history %+v", messages)
	}
	var diffs []Diff
	json.Unmarshal(request(t, c, "GET", base+"/diff", nil, 200), &diffs)
	if len(diffs) != 1 || diffs[0].Patch != "+hello Go\n" {
		t.Fatalf("diff %+v", diffs)
	}
	config, _ := os.ReadFile(filepath.Join(root, "models.json"))
	if strings.Contains(string(config), "secret-test-key") {
		t.Fatal("key persisted")
	}
	restored, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if len(restored.sessions[s.ID].History) != 4 || len(restored.keys) != 0 {
		t.Fatal("history or key recovery incorrect")
	}
}
func TestPathEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if _, e := safeProjectPath(root, "../outside", true); e == nil {
		t.Fatal("traversal accepted")
	}
	if _, e := safeProjectPath(root, filepath.Join(outside, "x"), true); e == nil {
		t.Fatal("absolute accepted")
	}
	if e := os.Symlink(outside, filepath.Join(root, "link")); e == nil {
		if _, e = safeProjectPath(root, "link/x", true); e == nil {
			t.Fatal("symlink escape accepted")
		}
	}
}
func TestRejectAndCancel(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var s Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{}, 200), &s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	go func() {
		v, _ := c.execute(ctx, s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "write_file", Arguments: `{"path":"denied.txt","content":"no"}`}})
		done <- v
	}()
	var p string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for id := range c.pendingPermissions() {
			p = id
			return true
		}
		return false
	})
	request(t, c, "POST", "/api/session/"+s.ID+"/permission/"+p+"/reply", map[string]string{"decision": "reject"}, 200)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("approval stuck")
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "denied.txt")); !os.IsNotExist(e) {
		t.Fatal("denied file written")
	}
	go func() {
		v, _ := c.execute(ctx, s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "write_file", Arguments: `{"path":"cancel.txt","content":"no"}`}})
		done <- v
	}()
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.pendingPermissions()) == 1 })
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel stuck")
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "cancel.txt")); !os.IsNotExist(e) {
		t.Fatal("cancelled file written")
	}
}
func TestBridgeAuth(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	b := &bridge{token: "secret", host: "127.0.0.1:1234", core: c, life: newPageLifecycle()}
	for _, tc := range []struct {
		token, origin string
		code          int
	}{{"", "", 403}, {"secret", "https://other.example", 403}, {"secret", "", 200}} {
		r := httptest.NewRequest("GET", "http://"+b.host+"/api/model", nil)
		r.Header.Set("X-Studio-Token", tc.token)
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != tc.code {
			t.Fatalf("status %d", w.Code)
		}
	}
}

func TestCommandHelper(t *testing.T) { fmt.Print("studio-command-output") }
func TestApprovedCommand(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	args, _ := json.Marshal(map[string]any{"program": exe, "args": []string{"-test.run=^TestCommandHelper$"}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		v, _ := c.execute(ctx, s.ID, s.Location.Directory, ToolCall{Function: FunctionCall{Name: "run_command", Arguments: string(args)}})
		done <- v
	}()
	var id string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for p, v := range c.pendingPermissions() {
			id = p
			if v.Action != "run_command" {
				t.Error("wrong approval")
			}
			return true
		}
		return false
	})
	c.mu.Lock()
	_ = c.permissions.Resolve(c.pendingPermissions()[id].SessionID, id, "once", nil)
	c.mu.Unlock()
	select {
	case out := <-done:
		if !strings.Contains(out, "退出码 0") || !strings.Contains(out, "studio-command-output") {
			t.Fatal(out)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
