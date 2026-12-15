package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/providerretry"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runtimeSession(t *testing.T, c *Core, server string) Session {
	t.Helper()
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "runtime test", "baseURL": server, "model": "test", "context": 65536}, 200), &m)
	s := workflowSession(t, c)
	request(t, c, "POST", "/api/session/"+s.ID+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	return s
}
func runFinished(t *testing.T, c *Core, id string) {
	t.Helper()
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[id] == nil })
}
func answer(w http.ResponseWriter, text string, calls ...ToolCall) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", Content: text, ToolCalls: calls}}}})
}
func testCall(id, name, args string) ToolCall {
	return ToolCall{ID: id, Type: "function", Function: FunctionCall{Name: name, Arguments: args}}
}
func TestRuntimeLongLoopAndBudget(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n <= 17 {
			answer(w, "", testCall(fmt.Sprint(n), "read_file", fmt.Sprintf(`{"path":"sequence.txt","offset":%d,"limit":1}`, n)))
		} else {
			answer(w, "done")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	if e := os.WriteFile(filepath.Join(s.Location.Directory, "sequence.txt"), []byte(strings.Repeat("line\n", 20)), 0600); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "normal", "maxRounds": 20, "taskMinutes": 5, "commandSeconds": 30}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "long"}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 18 || c.sessions[s.ID].LastState != "succeeded" {
		t.Fatal(calls.Load(), c.sessions[s.ID].LastState)
	}
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if runtimePolicy(restored.sessions[s.ID]).MaxRounds != 20 {
		t.Fatal("runtime not persisted")
	}
	calls.Store(0)
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "normal", "maxRounds": 2}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "budget"}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 2 || c.sessions[s.ID].LastState != "failed" {
		t.Fatal(calls.Load(), c.sessions[s.ID].LastState)
	}
}
func TestRuntimeGoalContinuationAndStagnation(t *testing.T) {
	for _, complete := range []bool{true, false} {
		t.Run(fmt.Sprint(complete), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				v := n.Add(1)
				if complete && v == 2 {
					answer(w, "", testCall("todo", "todowrite", `{"todos":[{"content":"验收示例","status":"completed"}]}`), testCall("inspect", "list_files", `{"path":"."}`))
					return
				}
				answer(w, "done")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal"}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "goal"}, 200)
			runFinished(t, c, s.ID)
			state := c.sessions[s.ID].LastState
			if complete {
				if state != "succeeded" || n.Load() != 3 {
					t.Fatal(state, n.Load())
				}
			} else {
				if state != "failed" || n.Load() != 3 {
					t.Fatal(state, n.Load())
				}
			}
		})
	}
}
func TestRuntimeRetryAndTruncatedTool(t *testing.T) {
	for _, status := range []int{503, 401, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if status == 200 {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"role":"assistant","tool_calls":[{"id":"cut","type":"function","function":{"name":"write_file","arguments":"{\"path\":\"bad.txt\",\"content\":\"bad\"}"}}]}}]}`)
					return
				}
				if n == 1 {
					w.WriteHeader(status)
					return
				}
				answer(w, "done")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": "workspace_edit"}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "test"}, 200)
			runFinished(t, c, s.ID)
			state := c.sessions[s.ID].LastState
			if status == 503 {
				if calls.Load() != 2 || state != "succeeded" {
					t.Fatal(calls.Load(), state)
				}
			} else {
				if calls.Load() != 1 || state != "failed" {
					t.Fatal(calls.Load(), state)
				}
			}
			if _, e := os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
				t.Fatal("truncated call executed", e)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitRetry(ctx, time.Hour) != context.Canceled {
		t.Fatal("retry not cancellable")
	}
	if _, ok := retryDelay(&providerHTTPError{status: 429, retryAdvice: providerretry.Capture(http.Header{"Retry-After": {"120"}}, time.Now())}, 0, time.Now()); ok {
		t.Fatal("ignored retry after")
	}
}
func TestRuntimeCheckpointAndSteering(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			answer(w, "", testCall("a", "write_file", `{"path":"one.txt","content":"one"}`), testCall("b", "write_file", `{"path":"two.txt","content":"two"}`))
			return
		}
		var q struct{ Messages []ChatMessage }
		_ = json.NewDecoder(r.Body).Decode(&q)
		last := q.Messages[len(q.Messages)-1]
		if n == 2 && (!strings.Contains(q.Messages[0].Content, `"original_user_task":"write"`) || !strings.Contains(q.Messages[0].Content, `"user_steering":["steer next"]`)) {
			t.Error("original task anchor missing after steering")
		}
		if n == 2 && last.Content != "steer next" {
			t.Error("steering not delivered before next model call", last.Content)
		}
		if n == 3 && last.Content != "ordinary queued" {
			t.Error("follow-up ordering", last.Content)
		}
		answer(w, "done")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "write"}, 200)
	var pid string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k := range c.pendingPermissions() {
			pid = k
			return true
		}
		return false
	})
	request(t, c, "POST", base+"/inbox", map[string]string{"text": "ordinary queued"}, 200)
	request(t, c, "POST", base+"/permission/"+pid+"/reply", map[string]string{"decision": "once"}, 200)
	var pid2 string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k := range c.pendingPermissions() {
			if k != pid {
				pid2 = k
				return true
			}
		}
		return false
	})
	request(t, c, "POST", base+"/inbox/steer", map[string]string{"text": "steer next"}, 200)
	// Simulate reading disk after a crash while the second tool is awaiting approval.
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	rs := restored.sessions[s.ID]
	if rs.LastState != "interrupted" || len(rs.History) != 4 || !strings.Contains(rs.History[2].Content, "已写入") || rs.History[3].Content != pendingToolResult || len(rs.Queue) != 2 {
		t.Fatalf("checkpoint inconsistent: %+v", rs)
	}
	restored.Close()
	request(t, c, "POST", base+"/permission/"+pid2+"/reply", map[string]string{"decision": "once"}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 3 || c.sessions[s.ID].LastState != "succeeded" || len(c.sessions[s.ID].Queue) != 0 {
		t.Fatal(calls.Load(), c.sessions[s.ID].LastState)
	}
}
func TestRuntimePagedReadAndSSEOverflow(t *testing.T) {
	p := filepath.Join(t.TempDir(), "large.txt")
	var b strings.Builder
	for i := 1; i <= 7000; i++ {
		fmt.Fprintf(&b, "第%d行 %s\r\n", i, strings.Repeat("x", 30))
	}
	if e := os.WriteFile(p, []byte(b.String()), 0600); e != nil {
		t.Fatal(e)
	}
	got, e := readPage(context.Background(), p, 5000, 2)
	if e != nil || !strings.Contains(got, "5000: 第5000行") || !strings.Contains(got, "next_offset=5002") || strings.Contains(got, "5003:") {
		t.Fatal(got, e)
	}
	got, e = readPage(context.Background(), p, 7000, 2)
	if e != nil || !strings.Contains(got, "EOF; returned 1") {
		t.Fatal(got, e)
	}
	if _, e = readPage(context.Background(), p, -1, 2); e == nil {
		t.Fatal("invalid offset accepted")
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	q, unsubscribe := c.bus.Subscribe(1)
	defer unsubscribe()
	c.mu.Lock()
	c.emit("first", nil)
	c.emit("second", nil)
	c.mu.Unlock()
	<-q
	if _, ok := <-q; ok {
		t.Fatal("slow subscription not closed")
	}
}

func TestRuntimeTruncatedSSEDoesNotExecute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call1","function":{"name":"write_file","arguments":"{\"path\":\"bad.txt\",\"content\":\"bad\"}"}}]},"finish_reason":"length"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	// Enable streaming on the fixture model.
	c.mu.Lock()
	m := c.models[c.sessions[s.ID].Model.ID]
	m.Stream = true
	c.models[m.ID] = m
	c.mu.Unlock()
	request(t, c, "POST", base+"/mode", map[string]any{"mode": "workspace_edit"}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "write"}, 200)
	runFinished(t, c, s.ID)
	if c.sessions[s.ID].LastState != "failed" {
		t.Fatal(c.sessions[s.ID].LastState)
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
		t.Fatal("truncated SSE executed", e)
	}
}

func TestRuntimeInvalidToolBatchNotExecuted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(w, "", testCall("a", "write_file", `{"path":"bad.txt","content":"bad"}`), testCall("b", "list_files", `{"path":`))
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": "workspace_edit"}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "write"}, 200)
	runFinished(t, c, s.ID)
	if c.sessions[s.ID].LastState != "failed" {
		t.Fatal(c.sessions[s.ID].LastState)
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
		t.Fatal("invalid batch executed", e)
	}
}
