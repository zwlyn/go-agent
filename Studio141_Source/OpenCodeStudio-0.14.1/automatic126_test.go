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
)

// The final value is derived from the actual projected request rather than
// supplied in a predetermined answer. Model requests are simulated here.
func Test126AutomaticRecallRuntime(t *testing.T) {
	const value = "ACTIVE_ID=00aZ-007"
	var rounds, summaries atomic.Int32
	var recalled, fallback atomic.Bool
	var mainInput, summaryInput atomic.Int64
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
			summaryInput.Add(int64(estimateRequestWithTools(q.Messages, nil)))
			answer(w, "Historical summary intentionally omits exact values. Continue task using current checklist and trusted local data.")
			return
		}
		mainInput.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
		var b strings.Builder
		for _, m := range q.Messages {
			b.WriteString(m.Content)
			b.WriteByte('\n')
		}
		text := b.String()
		switch n := rounds.Add(1); n {
		case 1:
			answer(w, "", testCall("todo", "todowrite", `{"todos":[{"content":"collect and write exact value","status":"in_progress"}]}`), testCall("read", "read_file", `{"path":"first.txt"}`))
		case 2:
			if !strings.Contains(text, value) {
				t.Error("first read missing exact data")
			}
			answer(w, "", testCall("next1", "read_file", `{"path":"second.txt"}`))
		case 3:
			answer(w, "", testCall("next2", "read_file", `{"path":"third.txt"}`))
		default:
			n := rounds.Load()
			// At the first decision after three reads, extract the actual
			// supplied value. If absent, request the original record instead.
			if n == 4 || (n == 5 && fallback.Load()) {
				if strings.Contains(text, "Automatically recalled task-local observations") && strings.Contains(text, value) {
					recalled.Store(true)
				}
				start := strings.Index(text, "ACTIVE_ID=")
				if start < 0 && n == 4 {
					fallback.Store(true)
					answer(w, "", testCall("recover", "read_session_history", `{"index":4,"char_offset":4500,"chars":1500}`))
					return
				}
				if start < 0 {
					t.Error("exact data missing after explicit recall")
					answer(w, "Missing data.")
					return
				}
				got := text[start+len("ACTIVE_ID="):]
				if at := strings.IndexAny(got, "\n\r\" \\"); at >= 0 {
					got = got[:at]
				}
				args, _ := json.Marshal(map[string]string{"path": "result.txt", "content": got})
				answer(w, "", testCall("write", "write_file", string(args)))
				return
			}
			if n == 5 || (n == 6 && fallback.Load()) {
				answer(w, "", testCall("done", "todowrite", `{"todos":[{"content":"collect and write exact value","status":"completed"}]}`))
				return
			}
			answer(w, "Result written.")

		}
	}))
	defer srv.Close()
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	c.mu.Lock()
	m := c.models[c.sessions[s.ID].Model.ID]
	m.Context = 14000
	m.MaxOutput = 2048
	c.models[m.ID] = m
	c.preferences.CompactionBuffer = 40
	c.mu.Unlock()
	for i, name := range []string{"first.txt", "second.txt", "third.txt"} {
		var b strings.Builder
		for j := 0; j < 100; j++ {
			if i == 0 && j == 46 {
				b.WriteString(value + "\n")
			}
			fmt.Fprintf(&b, "line %03d other records synthetic archive irrelevant old identifier repeated noise NOT_ACTIVE-%03d\n", j, j)
		}
		if e = os.WriteFile(filepath.Join(s.Location.Directory, name), []byte(b.String()), 0600); e != nil {
			t.Fatal(e)
		}
	}
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal"}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "Read three records, preserve exact active identifier and write result.txt"}, 200)
	runFinished(t, c, s.ID)
	b, e := os.ReadFile(filepath.Join(s.Location.Directory, "result.txt"))
	v := c.sessions[s.ID]
	t.Logf("rounds=%d summary=%d main_input_est=%d summary_input_est=%d state=%s auto_recalled=%v explicit_recall=%v", rounds.Load(), summaries.Load(), mainInput.Load(), summaryInput.Load(), v.LastState, recalled.Load(), fallback.Load())
	if e != nil || string(b) != "00aZ-007" || v.LastState != "succeeded" {
		t.Fatal(e, string(b), v.LastState)
	}
	if os.Getenv("STUDIO126_BASELINE") == "1" {
		if !fallback.Load() {
			t.Fatal("baseline did not need explicit recall")
		}
		return
	}
	if !recalled.Load() || fallback.Load() {
		t.Fatal("automatic recall did not avoid explicit call")
	}
}
