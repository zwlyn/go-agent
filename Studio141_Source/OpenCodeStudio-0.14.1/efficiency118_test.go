package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func Test118ContextProjection(t *testing.T) {
	old := strings.Repeat("早期原始输出 ABC ", 2000)
	recent := strings.Repeat("最近输出 DEF ", 2000)
	raw := []ChatMessage{{Role: "user", Content: "original"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("a", "read_file", `{"path":"a"}`)}}, {Role: "tool", ToolCallID: "a", Content: old}, {Role: "assistant", ToolCalls: []ToolCall{testCall("b", "read_file", `{"path":"b"}`)}}, {Role: "tool", ToolCallID: "b", Content: recent}}
	defs := []map[string]any{historyReadDefinition()}
	view, n := efficientHistory(raw, 0, defs, true)
	if n != 1 || raw[2].Content != old || view[4].Content != recent || !safeCheckpointBoundary(view, len(view)) || !utf8.ValidString(view[2].Content) || !strings.Contains(view[2].Content, "index=3") || estimateText(view[2].Content) > 2200 {
		t.Fatal("projection corrupted data or budget", n)
	}
	for _, tc := range []struct {
		tools   []map[string]any
		enabled bool
	}{{nil, true}, {defs, false}} {
		v, n := efficientHistory(raw, 0, tc.tools, tc.enabled)
		if n != 0 || v[2].Content != old {
			t.Fatal("unrecoverable shortening")
		}
	}
	raw[2].Images = []ImageSnapshot{{Name: "sample"}}
	if _, n := efficientHistory(raw, 0, defs, true); n != 0 {
		t.Fatal("media result shortened")
	}
}

// Real paged reads + mocked model. All main requests are budgeted, and the
// original text can be retrieved by record index without running the file tool again.
func Test118LargeReadWorkload(t *testing.T) {
	var main, summaries, peak atomic.Int32
	var total atomic.Int64
	var recovered atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		if len(q.Tools) == 0 {
			summaries.Add(1)
			answer(w, "Previous file pages inspected; continue reading.")
			return
		}
		cost := estimateRequestWithTools(q.Messages, q.Tools)
		total.Add(int64(cost))
		if int32(cost) > peak.Load() {
			peak.Store(int32(cost))
		}
		if cost > 30000 {
			t.Error("over budget", cost)
		}
		n := main.Add(1)
		if n <= 6 {
			answer(w, "", testCall(fmt.Sprint(n), "read_file", fmt.Sprintf(`{"path":"large.txt","offset":%d,"limit":150}`, 1+(n-1)*150)))
			return
		}
		if n == 7 {
			answer(w, "", testCall("recover", "read_session_history", `{"index":3,"char_offset":6000,"chars":100}`))
			return
		}
		if n == 8 {
			last := q.Messages[len(q.Messages)-1]
			if last.Role == "tool" && strings.Contains(last.Content, "PAGE-DATA") {
				recovered.Store(true)
			}
			answer(w, "done")
			return
		}
		t.Error("unexpected model request", n)
		answer(w, "done")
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
	var lines strings.Builder
	for i := 1; i <= 900; i++ {
		fmt.Fprintf(&lines, "PAGE-DATA-%04d %s\n", i, strings.Repeat("abcdef", 16))
	}
	if e = os.WriteFile(filepath.Join(s.Location.Directory, "large.txt"), []byte(lines.String()), 0600); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "Read six file pages and recover early evidence."}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	t.Logf("main=%d summary=%d estimated_prompt_total=%d peak=%d state=%s recovered=%v", main.Load(), summaries.Load(), total.Load(), peak.Load(), v.LastState, recovered.Load())
	if main.Load() != 8 || summaries.Load() != 0 || v.LastState != "succeeded" || !recovered.Load() || !strings.Contains(v.History[2].Content, "PAGE-DATA-0150") {
		t.Fatal("large workload did not finish efficiently", v.LastState)
	}
}

func Test118SteeringSkipsUnstartedWrites(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			answer(w, "", testCall("first", "write_file", `{"path":"first.txt","content":"first"}`), testCall("second", "write_file", `{"path":"second.txt","content":"second"}`))
			return
		}
		var q struct{ Messages []ChatMessage }
		_ = json.NewDecoder(r.Body).Decode(&q)
		if !safeCheckpointBoundary(q.Messages, len(q.Messages)) || q.Messages[len(q.Messages)-1].Content != "Do not write the second file" {
			t.Error("steering or pairing lost")
		}
		found := false
		for _, h := range q.Messages {
			if h.ToolCallID == "second" && strings.Contains(h.Content, "not started because new user steering") {
				found = true
			}
		}
		if !found {
			t.Error("missing skipped result")
		}
		answer(w, "Understood, second file not written")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "write two files"}, 200)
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
	request(t, c, "POST", base+"/inbox/steer", map[string]string{"text": "Do not write the second file"}, 200)
	request(t, c, "POST", base+"/permission/"+pid+"/reply", map[string]string{"decision": "once"}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	if v.LastState != "succeeded" || calls.Load() != 2 {
		t.Fatal(v.LastState, calls.Load())
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "first.txt")); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "second.txt")); !os.IsNotExist(e) {
		t.Fatal("unstarted write executed", e)
	}
	found := false
	for _, m := range v.Messages {
		for _, p := range m.Content {
			if st, ok := p.State.(map[string]string); ok && st["toolCallID"] == "second" && st["status"] == "skipped" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("missing skipped evidence")
	}
}

func Test118ReadBatchAndWriteBarrier(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			answer(w, "", testCall("a", "read_file", `{"path":"a.txt"}`), testCall("b", "read_file", `{"path":"b.txt"}`), testCall("c", "list_files", `{"path":"."}`), testCall("write", "write_file", `{"path":"a.txt","content":"updated"}`), testCall("d", "read_file", `{"path":"a.txt"}`), testCall("e", "read_file", `{"path":"b.txt"}`))
			return
		}
		var q struct{ Messages []ChatMessage }
		_ = json.NewDecoder(r.Body).Decode(&q)
		if !safeCheckpointBoundary(q.Messages, len(q.Messages)) {
			t.Error("batch invalid")
		}
		want := []string{"a", "b", "c", "write", "d", "e"}
		i := 0
		for _, h := range q.Messages {
			if h.Role == "tool" {
				if i >= len(want) || h.ToolCallID != want[i] {
					t.Error("reordered tool", h.ToolCallID)
				}
				i++
				if h.ToolCallID == "a" && !strings.Contains(h.Content, "original") {
					t.Error("read raced write")
				}
				if h.ToolCallID == "d" && !strings.Contains(h.Content, "updated") {
					t.Error("read crossed write barrier")
				}
			}
		}
		if i != len(want) {
			t.Error("missing results", i)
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
	for _, p := range []string{"a.txt", "b.txt", "x.pdf"} {
		if e = os.WriteFile(filepath.Join(s.Location.Directory, p), []byte("original"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if !parallelLocalRead(testCall("x", "read_file", `{"path":"a.txt"}`), false, s.Location.Directory) || parallelLocalRead(testCall("x", "read_file", `{"path":"x.pdf"}`), false, s.Location.Directory) {
		t.Fatal("unsafe admission")
	}
	for _, name := range []string{"write_file", "shell", "question", "opencode_session_rename", "mcp", "browser", "read_session_history"} {
		if parallelLocalRead(testCall("x", name, `{}`), false, s.Location.Directory) {
			t.Fatal("unsafe parallel tool", name)
		}
	}
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "read and write"}, 200)
	runFinished(t, c, s.ID)
	if c.sessions[s.ID].LastState != "succeeded" {
		t.Fatal(c.sessions[s.ID].LastState)
	}
}
