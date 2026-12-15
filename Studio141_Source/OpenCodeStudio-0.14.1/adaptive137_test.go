package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	sessionstore "opencode-studio/internal/session"
	"opencode-studio/internal/taskstate"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func Test137MeasuredBudgetUnit(t *testing.T) {
	m := Model{ID: "one", BaseURL: "http://local", Model: "q", Context: 14000, MaxOutput: 2048}
	h := []ChatMessage{{Role: "user", Content: strings.Repeat("exact source data\n", 300)}}
	est := estimateRequestWithTools(h, nil)
	c := updateCalibration(sessionstore.TokenCalibration{}, m, h, nil, Usage{Prompt: est * 2})
	limit, reserve, f := calibratedLimit(m, c)
	if f != 2100 || reserve != 3500 || limit != 8500 || c.Samples != 1 {
		t.Fatal(c, limit, reserve, f)
	}
	if got := updateCalibration(c, m, h, nil, Usage{}); got != c {
		t.Fatal("missing usage altered estimate", got)
	}
	if got := updateCalibration(c, m, h, nil, Usage{Prompt: 1}); got.Factor != c.Factor {
		t.Fatal("optimistic sample loosened safety")
	}
	media := append([]ChatMessage(nil), h...)
	media[0].Images = []ImageSnapshot{{Width: 10, Height: 10}}
	if got := updateCalibration(c, m, media, nil, Usage{Prompt: est * 4}); got != c {
		t.Fatal("media contaminated text estimate")
	}
	other := m
	other.Model = "other"
	l, _, f := calibratedLimit(other, c)
	if l != 14000 || f != 1000 {
		t.Fatal("cross model calibration")
	}
}

// The local HTTP test double simulates a provider tokenizer which reports
// 1.5x the raw estimator, then rejects actual input above 10500 tokens.
func Test137MeasuredBudgetRuntime(t *testing.T) {
	var rounds, summaries, overflows atomic.Int32
	var actualMax atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		est := estimateRequestWithTools(q.Messages, q.Tools)
		actual := est * 3 / 2
		if int64(actual) > actualMax.Load() {
			actualMax.Store(int64(actual))
		}
		if actual > 10500 {
			overflows.Add(1)
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"message":"maximum context length exceeded","code":"context_length_exceeded"}}`)
			return
		}
		if len(q.Tools) == 0 {
			summaries.Add(1)
			answer(w, "Read files in prior steps; continue original task. Exact original history retained.")
			return
		}
		var calls []ToolCall
		text := ""
		switch n := rounds.Add(1); n {
		case 1, 2, 3:
			calls = []ToolCall{testCall(fmt.Sprint(n), "read_file", fmt.Sprintf(`{"path":"page%d.txt"}`, n))}
		case 4:
			calls = []ToolCall{testCall("write", "write_file", `{"path":"result.txt","content":"verified"}`)}
		default:
			text = "Result written."
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", Content: text, ToolCalls: calls}}}, "usage": map[string]int{"prompt_tokens": actual, "completion_tokens": 20}})
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	c.mu.Lock()
	m := c.models[c.sessions[s.ID].Model.ID]
	m.Context = 14000
	m.MaxOutput = 2048
	c.models[m.ID] = m
	c.mu.Unlock()
	for n := 1; n <= 3; n++ {
		if e = os.WriteFile(filepath.Join(s.Location.Directory, fmt.Sprintf("page%d.txt", n)), []byte(strings.Repeat("record synthetic archive noise abcdefghijklmnop\n", 160)), 0600); e != nil {
			t.Fatal(e)
		}
	}
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "Read three pages, write a verified report to result.txt"}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	b, e := os.ReadFile(filepath.Join(s.Location.Directory, "result.txt"))
	t.Logf("rounds=%d summaries=%d overflows=%d max_actual=%d factor=%d limit=%d physical=%d state=%s", rounds.Load(), summaries.Load(), overflows.Load(), actualMax.Load(), v.Calibration.Factor, v.Budget.Limit, v.Budget.PhysicalLimit, v.LastState)
	if e != nil || string(b) != "verified" || v.LastState != "succeeded" || v.Calibration.Factor < 1500 || v.Budget.PhysicalLimit != 14000 || overflows.Load() != 0 {
		t.Fatal(e, string(b), v.LastState, v.Budget, v.Calibration)
	}
}

func Test137CalibratedProjectionBudget(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	m := Model{ID: "a", Context: 12000, MaxOutput: 4096}
	s := &Session{ID: "s", Calibration: &sessionstore.TokenCalibration{Scope: calibrationScope(m), Factor: 2000}}
	c.sessions[s.ID] = s
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.active[s.ID] = cancel
	h := []ChatMessage{{Role: "user", Content: "hello"}}
	_, b, e := c.compactHistory(ctx, s.ID, m, "", "sys", h, nil, nil)
	delete(c.active, s.ID)
	if e != nil || b.Limit != 8048 || b.PhysicalLimit != 12000 || b.Reserve != 4096 || b.CalibrationFactor != 2000 {
		t.Fatal(e, b)
	}
}

func Test137ResumeRealRuntime(t *testing.T) {
	var rounds atomic.Int32
	waiting := make(chan struct{})
	var sawHint atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Messages []ChatMessage }
		json.NewDecoder(r.Body).Decode(&q)
		var text strings.Builder
		for _, m := range q.Messages {
			text.WriteString(m.Content)
		}
		switch rounds.Add(1) {
		case 1:
			answer(w, "", testCall("todo", "todowrite", `{"todos":[{"content":"write first and second","status":"in_progress"}]}`), testCall("first", "write_file", `{"path":"first.txt","content":"first"}`))
		case 2:
			close(waiting)
			<-r.Context().Done()
		case 3:
			if !strings.Contains(text.String(), "Explicit user-authorized continuation") {
				t.Error("missing resume instruction")
			}
			answer(w, "", testCall("duplicate", "write_file", `{"content":"first","path":"./first.txt"}`))
		case 4:
			sawHint.Store(strings.Contains(text.String(), "repeats a completed mutation"))
			answer(w, "", testCall("read", "read_file", `{"path":"first.txt"}`), testCall("second", "write_file", `{"path":"second.txt","content":"second"}`), testCall("done", "todowrite", `{"todos":[{"content":"write first and second","status":"completed"}]}`))
		default:
			answer(w, "Both files written.")
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 8}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "Write first and second files"}, 200)
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		c.Close()
		t.Fatal("model did not enter second request")
	}
	request(t, c, "POST", base+"/interrupt", map[string]any{}, 200)
	runFinished(t, c, s.ID)
	first := filepath.Join(s.Location.Directory, "first.txt")
	before, e := os.Stat(first)
	if e != nil {
		t.Fatal(e)
	}
	originalID := c.sessions[s.ID].Task.ID
	c.Close()
	c, e = NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	v := c.sessions[s.ID]
	if v.LastState != "interrupted" || v.PermissionMode != modeAsk || v.Task.Rounds != 1 || !c.taskState(v).ResumeAvailable {
		t.Fatal(v.LastState, v.PermissionMode, v.Task, c.taskState(v))
	}
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeEdit}, 200)
	request(t, c, "POST", base+"/resume-task", map[string]any{}, 200)
	runFinished(t, c, s.ID)
	after, e := os.Stat(first)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(s.Location.Directory, "second.txt"))
	v = c.sessions[s.ID]
	t.Logf("requests=%d task=%s resume_count=%d rounds=%d state=%s duplicate_hint=%v", rounds.Load(), v.Task.ID, v.Task.ResumeCount, v.Task.Rounds, v.LastState, sawHint.Load())
	if e != nil || string(b) != "second" || v.LastState != "succeeded" || !before.ModTime().Equal(after.ModTime()) || v.Task.ID != originalID || v.Task.ResumeCount != 1 || !sawHint.Load() || rounds.Load() != 5 {
		t.Fatal(e, string(b), v.LastState, v.Task, sawHint.Load())
	}
	for _, r := range v.Task.Records {
		if r.CallID == "duplicate" {
			t.Fatal("duplicate batch entered actual tool ledger")
		}
	}
}

func Test137ResumeCheckpointGuards(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := &Session{ID: "test", Location: Location{Directory: t.TempDir()}, LastState: "interrupted"}
	m := Model{ID: "test", Model: "test", BaseURL: "http://localhost"}
	s.Task = taskstate.New("anchor", 1)
	call := testCall("old", "write_file", `{"path":"file.txt","content":"x"}`)
	s.History = []ChatMessage{{Role: "user", Content: "write a file"}, {Role: "assistant", ToolCalls: []ToolCall{call}}, {Role: "tool", ToolCallID: call.ID, Content: pendingToolResult}}
	s.Task.ResumeBinding = resumeBinding(s, m)
	s.Task.Records = []taskstate.Record{{Index: 3, ID: "evidence", CallID: call.ID, Tool: call.Function.Name, Status: "running"}}
	s.LastState = "running"
	s.PermissionMode = modeFull
	s.Recover()
	if s.Task.Records[0].Status != "unknown" || s.PermissionMode != modeAsk {
		t.Fatal(s.Task, s.PermissionMode)
	}
	if _, e = c.resumeCandidate(s, m); e == nil {
		t.Fatal("unknown operation admitted")
	}
	s.Task.Records[0].Status = "not_started"
	s.History[2].Content = notStartedToolResult
	if prev, e := c.resumeCandidate(s, m); e != nil || len(prev) != 0 {
		t.Fatal("never-started action was not recoverable", e, prev)
	}
	s.Task.Records[0].Status = "finished"
	s.History[2].Content = "written"
	if _, e = c.resumeCandidate(s, m); e == nil {
		t.Fatal("legacy unverified mutation admitted")
	}
	if e = os.WriteFile(filepath.Join(s.Location.Directory, "file.txt"), []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	s.Task.JournalVersion = 1
	s.Task.RecordFileResult(3, "file.txt", textDigest("x"))
	if prev, e := c.resumeCandidate(s, m); e != nil || !prev[resumeSignature(call)] {
		t.Fatal(e, prev)
	}
	other := m
	other.Model = "new"
	if _, e = c.resumeCandidate(s, other); e == nil {
		t.Fatal("different model admitted")
	}
	s.History[0].Content = "TASK_CONTRACT_V1\n{}\nEND_TASK_CONTRACT"
	if _, e = c.resumeCandidate(s, m); e == nil {
		t.Fatal("contract baseline recaptured")
	}
	s.History[0].Content = "write a file"
	s.Task.Records[0].Tool = "run_command"
	s.History[1].ToolCalls[0].Function.Name = "run_command"
	if _, e = c.resumeCandidate(s, m); e == nil {
		t.Fatal("completed external command admitted")
	}
}

// Kill a separate process while the first write is waiting for approval and
// the second is still pending. This tests actual durable bytes, not just a
// fabricated in-memory interrupted status.
func Test137CrashCheckpointRuntime(t *testing.T) {
	if root := os.Getenv("STUDIO137_CRASH_ROOT"); root != "" {
		c, e := NewCore(root)
		if e != nil {
			t.Fatal(e)
		}
		s := runtimeSession(t, c, os.Getenv("STUDIO137_CRASH_URL"))
		base := "/api/session/" + s.ID
		request(t, c, "POST", base+"/prompt", map[string]string{"text": "Write two files"}, 200)
		waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.permissions.List(s.ID)) > 0 })
		if e = os.WriteFile(filepath.Join(root, "ready"), []byte(s.ID), 0600); e != nil {
			t.Fatal(e)
		}
		time.Sleep(30 * time.Second)
		t.Fatal("parent did not kill crash fixture")
	}
	var modelCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls.Add(1)
		answer(w, "", testCall("one", "write_file", `{"path":"first.txt","content":"first"}`), testCall("two", "write_file", `{"path":"second.txt","content":"second"}`))
	}))
	defer srv.Close()
	root := t.TempDir()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.Command(exe, "-test.run=^Test137CrashCheckpointRuntime$", "-test.v")
	cmd.Env = append(os.Environ(), "STUDIO137_CRASH_ROOT="+root, "STUDIO137_CRASH_URL="+srv.URL)
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var sid []byte
	waitFor(t, func() bool { sid, e = os.ReadFile(filepath.Join(root, "ready")); return e == nil && len(sid) > 0 })
	if e = cmd.Process.Kill(); e != nil {
		t.Fatal(e)
	}
	_ = cmd.Wait()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := c.sessions[string(sid)]
	if s == nil || s.Task == nil || len(s.Task.Records) != 2 {
		t.Fatal("missing durable skeleton")
	}
	if s.LastState != "interrupted" || s.Task.Records[0].Status != "unknown" || s.Task.Records[1].Status != "not_started" {
		t.Fatal(s.LastState, s.Task.Records)
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/resume-task", map[string]any{}, 409)
	if modelCalls.Load() != 1 || c.active[s.ID] != nil {
		t.Fatal("crash replayed inference")
	}
	for _, name := range []string{"first.txt", "second.txt"} {
		if _, e = os.Stat(filepath.Join(s.Location.Directory, name)); !os.IsNotExist(e) {
			t.Fatal("unexpected side effect", name, e)
		}
	}
	t.Logf("killed child process: %s, %s; resume refused; model requests=%d", s.Task.Records[0].Status, s.Task.Records[1].Status, modelCalls.Load())
}

func Test137NativeUsageCalibration(t *testing.T) {
	for _, proto := range []string{protocolResponses, protocolMessages} {
		t.Run(proto, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				i := n.Add(1)
				if proto == protocolResponses {
					var items []any
					if i == 1 {
						items = []any{map[string]any{"type": "function_call", "call_id": "read", "name": "read_file", "arguments": `{"path":"source.txt"}`, "status": "completed"}}
					} else {
						items = []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}}}
					}
					w.Header().Set("Content-Type", "text/event-stream")
					b, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": items, "usage": map[string]any{"input_tokens": 9000, "output_tokens": 20, "input_tokens_details": map[string]int{"cached_tokens": 4000}}}})
					fmt.Fprintf(w, "data: %s\n\n", b)
				} else {
					var items []any
					stop := "end_turn"
					if i == 1 {
						stop = "tool_use"
						items = []any{map[string]any{"type": "tool_use", "id": "read", "name": "read_file", "input": map[string]string{"path": "source.txt"}}}
					} else {
						items = []any{map[string]any{"type": "text", "text": "done"}}
					}
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"stop_reason": stop, "content": items, "usage": map[string]int{"input_tokens": 4000, "cache_read_input_tokens": 4000, "cache_creation_input_tokens": 1000, "output_tokens": 20}})
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "native usage", "baseURL": srv.URL, "model": "test", "context": 65536, "protocol": proto, "stream": proto == protocolResponses}, 200), &m)
			s := workflowSession(t, c)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			if e = os.WriteFile(filepath.Join(s.Location.Directory, "source.txt"), []byte("source"), 0600); e != nil {
				t.Fatal(e)
			}
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "Inspect source.txt"}, 200)
			runFinished(t, c, s.ID)
			v := c.sessions[s.ID]
			if v.LastState != "succeeded" || n.Load() != 2 || v.Calibration.Samples != 2 || v.Calibration.LastMeasured != 9000 || v.Budget.MeasuredInput != 9000 || v.Budget.PhysicalLimit != 65536 || v.Budget.CachedInput == nil || *v.Budget.CachedInput != 4000 {
				t.Fatal(v.LastState, n.Load(), v.Calibration, v.Budget)
			}
			t.Logf("protocol=%s measured=%d cached=%d factor=%d", proto, v.Budget.MeasuredInput, *v.Budget.CachedInput, v.Calibration.Factor)
		})
	}
}
