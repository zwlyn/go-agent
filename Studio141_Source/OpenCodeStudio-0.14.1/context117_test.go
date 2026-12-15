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

// Reproduce the reported 30k input budget, using a single long user turn.
func TestActiveContext117EndToEnd(t *testing.T) {
	for _, truncate := range []bool{false, true} {
		t.Run(fmt.Sprintf("truncated=%v", truncate), func(t *testing.T) {
			var main, summaries atomic.Int32
			var projected atomic.Bool
			task := "Repair GIF black frames; retain all tests; inspect actual output."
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
				if len(q.Tools) == 0 {
					summaries.Add(1)
					if truncate {
						fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","reasoning_content":"thinking","content":"partial"},"finish_reason":"length"}]}`)
					} else {
						answer(w, "Original GIF task retained. Existing marker.txt written; inspect remaining frames and verify before finishing.")
					}
					return
				}
				if estimateRequestWithTools(q.Messages, q.Tools) > 30000 {
					t.Errorf("over-budget main request: %d", estimateRequestWithTools(q.Messages, q.Tools))
					w.WriteHeader(400)
					return
				}
				if len(q.Messages) < 2 || q.Messages[1].Role != "user" || q.Messages[1].Content != task {
					t.Errorf("exact current request lost")
				}
				if !safeCheckpointBoundary(q.Messages, len(q.Messages)) {
					t.Error("orphan tool pair in request")
				}
				if strings.Contains(q.Messages[0].Content, "Conversation checkpoint") {
					projected.Store(true)
					if truncate && !strings.Contains(q.Messages[0].Content, "LOCAL EXTRACT") {
						t.Error("missing fallback provenance")
					}
				}
				n := main.Add(1)
				if n > 7 {
					answer(w, "Verified final output.")
					return
				}
				tc := testCall(fmt.Sprintf("read-%d", n), "read_file", fmt.Sprintf(`{"path":"marker.txt","offset":%d,"limit":1}`, n))
				if n == 1 {
					tc = testCall("write-once", "write_file", `{"path":"marker.txt","content":"marker\nsecond\nthird\nfourth\nfifth\nsixth\nseventh\n"}`)
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", Content: fmt.Sprint("round ", n), Reasoning: strings.Repeat("analysis ", 3200), ToolCalls: []ToolCall{tc}}, "finish_reason": "tool_calls"}}})
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			c.mu.Lock()
			m := c.models[c.sessions[s.ID].Model.ID]
			m.Context = 40000
			m.MaxOutput = 10000
			c.models[m.ID] = m
			c.mu.Unlock()
			request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": task}, 200)
			runFinished(t, c, s.ID)
			v := c.sessions[s.ID]
			if v.LastState != "succeeded" || main.Load() != 8 || summaries.Load() == 0 || !projected.Load() || v.Checkpoint == nil || !validCheckpoint(v.Checkpoint, v.History, m) {
				t.Fatalf("state=%s main=%d summaries=%d projected=%v cp=%v budget=%+v", v.LastState, main.Load(), summaries.Load(), projected.Load(), v.Checkpoint != nil, v.Budget)
			}
			if len(v.History) != 16 || v.History[0].Content != task {
				t.Fatalf("original transcript lost: %d", len(v.History))
			}
			writes := 0
			for _, h := range v.History {
				for _, tc := range h.ToolCalls {
					if tc.Function.Name == "write_file" {
						writes++
					}
				}
			}
			if writes != 1 {
				t.Fatal("write replay", writes)
			}
			b, e := os.ReadFile(filepath.Join(s.Location.Directory, "marker.txt"))
			if e != nil || !strings.HasPrefix(string(b), "marker\n") {
				t.Fatal("write missing", e)
			}
			if truncate && !strings.Contains(v.Checkpoint.Summary, "LOCAL EXTRACT") {
				t.Fatal("fallback not persisted")
			}
			restored, e := NewCore(c.root)
			if e != nil {
				t.Fatal(e)
			}
			defer restored.Close()
			rs := restored.sessions[s.ID]
			if !validCheckpoint(rs.Checkpoint, rs.History, m) || checkpointDigest(rs.History) != checkpointDigest(v.History) {
				t.Fatal("checkpoint or raw history corrupted on reload")
			}
		})
	}
}
func TestActiveContext117Boundaries(t *testing.T) {
	h := []ChatMessage{{Role: "user", Content: "exact"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("a", "read_file", `{}`), testCall("b", "read_file", `{}`)}}, {Role: "tool", ToolCallID: "a", Content: "a"}, {Role: "tool", ToolCallID: "b", Content: "b"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("c", "read_file", `{}`)}}, {Role: "tool", ToolCallID: "c", Content: "c"}}
	if safeCheckpointBoundary(h, 2) || safeCheckpointBoundary(h, 3) || !safeCheckpointBoundary(h, 4) || !safeCheckpointBoundary(h, 6) {
		t.Fatal("invalid multi-tool boundary")
	}
	if activeCheckpointBoundary(h, 0, false) != 4 || activeCheckpointBoundary(h, 0, true) != 6 {
		t.Fatal("incorrect boundary selection")
	}
	tail := checkpointTail(h, 4)
	if len(tail) != 3 || tail[0].Content != "exact" || tail[1].ToolCalls[0].ID != tail[2].ToolCallID {
		t.Fatal("wrong projection")
	}
	h = append(h, ChatMessage{Role: "user", Content: "继续"})
	if tail = checkpointTail(h, 6); len(tail) != 1 || tail[0].Content != "继续" {
		t.Fatal("old anchor duplicated after new user turn")
	}
	h[3].ToolCallID = "a"
	if safeCheckpointBoundary(h, 4) || activeCheckpointBoundary(h, 0, true) != 0 {
		t.Fatal("duplicate result accepted")
	}
}
func TestActiveContext117FilterAndDisabled(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		t.Run(fmt.Sprint(disabled), func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"partial"},"finish_reason":"content_filter"}]}`)
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := workflowSession(t, c)
			if disabled {
				v := false
				c.preferences.CompactionAuto = &v
			}
			m := Model{ID: "test", BaseURL: srv.URL + "/v1", Model: "test", Context: 8192}
			raw := []ChatMessage{{Role: "user", Content: "exact"}, {Role: "assistant", Reasoning: strings.Repeat("大", 10000), ToolCalls: []ToolCall{testCall("a", "read_file", `{}`)}}, {Role: "tool", ToolCallID: "a", Content: "result"}}
			c.sessions[s.ID].History = raw
			digest := checkpointDigest(raw)
			_, _, e = c.compactHistory(context.Background(), s.ID, m, "", "system", raw, nil, []map[string]any{historyReadDefinition()})
			if e == nil || c.sessions[s.ID].Checkpoint != nil || checkpointDigest(raw) != digest {
				t.Fatal("failure was swallowed or history changed", e)
			}
			if disabled && calls.Load() != 0 || !disabled && calls.Load() != 1 {
				t.Fatal("unexpected summary retry", calls.Load())
			}
		})
	}
}
