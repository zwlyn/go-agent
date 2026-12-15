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
	"unicode/utf8"
)

// The exact same transcript is used before and after the change. The stub
// validates the actual summary request budget and records every request.
func Test124SummaryPacking(t *testing.T) {
	var calls atomic.Int32
	var total atomic.Int64
	var seenFirst, seenLast atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Messages []ChatMessage }
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		calls.Add(1)
		n := estimateRequestWithTools(q.Messages, nil)
		total.Add(int64(n))
		if n > 10500 {
			t.Errorf("summary request exceeded input reserve: %d", n)
		}
		for _, m := range q.Messages {
			if !utf8.ValidString(m.Content) {
				t.Error("bad UTF-8")
			}
			if strings.Contains(m.Content, "FIRST-00017") {
				seenFirst.Store(true)
			}
			if strings.Contains(m.Content, "LAST-00029") {
				seenLast.Store(true)
			}
		}
		answer(w, "Preserve exact constraints and original evidence references.")
	}))
	defer srv.Close()
	raw := []ChatMessage{{Role: "user", Content: "FIRST-00017\n" + strings.Repeat("保留约束 ABC\n", 180) + "LAST-00029"}}
	for i := 0; i < 6; i++ {
		id := fmt.Sprint(i)
		raw = append(raw, ChatMessage{Role: "assistant", ToolCalls: []ToolCall{testCall(id, "read_file", `{"path":"file.txt"}`)}}, ChatMessage{Role: "tool", ToolCallID: id, Content: strings.Repeat("record ABCD 12345\n", 300)})
	}
	digest := checkpointDigest(raw)
	_, e := summarizePrefix(context.Background(), Model{BaseURL: srv.URL + "/v1", Model: "test", Context: 14000, MaxOutput: 2048}, "", raw, "")
	t.Logf("summary_requests=%d estimated_total=%d first=%v last=%v", calls.Load(), total.Load(), seenFirst.Load(), seenLast.Load())
	if e != nil || !seenFirst.Load() || !seenLast.Load() || checkpointDigest(raw) != digest {
		t.Fatal(e, "transcript lost or changed")
	}
	if calls.Load() > 3 {
		t.Errorf("avoidable fragmented summary requests: %d", calls.Load())
	}
}

func Test124CompletionHintLifecycle(t *testing.T) {
	for _, cache := range []bool{false, true} {
		t.Run(fmt.Sprint(cache), func(t *testing.T) {
			var rounds atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct{ Messages []ChatMessage }
				_ = json.NewDecoder(r.Body).Decode(&q)
				var b strings.Builder
				for _, m := range q.Messages {
					b.WriteString(m.Content)
				}
				text := b.String()
				switch rounds.Add(1) {
				case 1:
					answer(w, "Already complete.")
				case 2:
					if !strings.Contains(text, "runtime rejected the proposed completion") || !strings.Contains(text, "no successful non-checklist tool evidence") {
						t.Error("missing initial rejection")
					}
					answer(w, "", testCall("read", "read_file", `{"path":"input.txt"}`), testCall("pending", "todowrite", `{"todos":[{"content":"write report","status":"in_progress"}]}`))
				case 3:
					if strings.Contains(text, "no successful non-checklist tool evidence") || !strings.Contains(text, "goal checklist is missing or incomplete") {
						t.Error("stale evidence blocker or missing live checklist blocker")
					}
					answer(w, "", testCall("write", "write_file", `{"path":"report.txt","content":"verified"}`), testCall("done", "todowrite", `{"todos":[{"content":"write report","status":"completed"}]}`))
				default:
					if strings.Contains(text, "runtime rejected the proposed completion") || strings.Contains(text, "goal checklist is missing or incomplete") {
						t.Error("resolved blocker was retained")
					}
					answer(w, "Report written.")
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			c.mu.Lock()
			c.preferences.CacheFriendlyPrompt = &cache
			c.mu.Unlock()
			if e = os.WriteFile(filepath.Join(s.Location.Directory, "input.txt"), []byte("input"), 0600); e != nil {
				t.Fatal(e)
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal"}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "read input and write report"}, 200)
			runFinished(t, c, s.ID)
			b, e := os.ReadFile(filepath.Join(s.Location.Directory, "report.txt"))
			if e != nil || string(b) != "verified" || rounds.Load() != 4 || c.sessions[s.ID].LastState != "succeeded" {
				t.Fatal(e, rounds.Load(), c.sessions[s.ID].LastState)
			}
		})
	}
}

// A pressure projection never changes a tool argument, newly returned data,
// a binary record, or the raw transcript; extra clipping applies to older
// known reads only, and repeated call IDs do not authorize extra clipping.
func Test124TightProjection(t *testing.T) {
	big := strings.Repeat("OLD-READ data 甲乙丙\n", 1800)
	raw := []ChatMessage{{Role: "user", Content: "原始要求"},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("a", "read_file", `{"path":"a.txt"}`)}}, {Role: "tool", ToolCallID: "a", Content: big},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("b", "run_command", `{"program":"go","args":["test","./..."]}`)}}, {Role: "tool", ToolCallID: "b", Content: big},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("dup", "read_file", `{"path":"b.txt"}`)}}, {Role: "tool", ToolCallID: "dup", Content: big},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("dup", "run_command", `{"program":"go"}`)}}, {Role: "tool", ToolCallID: "dup", Content: big},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("media", "read_file", `{"path":"a.png"}`)}}, {Role: "tool", ToolCallID: "media", Content: big, Images: []ImageSnapshot{{Name: "fixture"}}},
		{Role: "assistant", ToolCalls: []ToolCall{testCall("new", "read_file", `{"path":"latest.txt"}`)}}, {Role: "tool", ToolCallID: "new", Content: big}}
	digest := checkpointDigest(raw)
	defs := []map[string]any{historyReadDefinition()}
	regular, _ := efficientHistory(raw, 0, defs, true)
	tight, _ := efficientHistory(raw, 0, defs, true, true)
	if estimateText(tight[2].Content) >= estimateText(regular[2].Content) || !strings.Contains(tight[2].Content, "index=3") || !utf8.ValidString(tight[2].Content) {
		t.Fatal("read not safely shortened")
	}
	for _, i := range []int{0, 1, 4, 6, 8, 10, 12} {
		if tight[i].Content != regular[i].Content {
			t.Fatalf("unexpected extra clip: %d", i)
		}
	}
	if checkpointDigest(raw) != digest || !safeCheckpointBoundary(tight, len(tight)) || tight[12].Content != big || tight[10].Content != big {
		t.Fatal("transcript, media, or newest result damaged")
	}
	for _, defs := range [][]map[string]any{nil, {historyReadDefinition()}} {
		if defs == nil {
			v, n := efficientHistory(raw, 0, defs, true, true)
			if n != 0 || v[2].Content != big {
				t.Fatal("shortened without history tool")
			}
		} else {
			v, n := efficientHistory(raw, 0, defs, false, true)
			if n != 0 || v[2].Content != big {
				t.Fatal("shortened with compaction disabled")
			}
		}
	}
}
