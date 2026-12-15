package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/taskstate"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// The final value is derived from the actual projected request rather than
// supplied in a predetermined answer. Model requests are simulated here.
func Test125WorkingMemoryRuntime(t *testing.T) {
	const value = "ACTIVE_ID=00aZ-007"
	var rounds, summaries atomic.Int32
	var pinnedVisible, staleVisible atomic.Bool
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
			answer(w, "", testCall("pin", "todowrite", `{"todos":[{"content":"collect and write exact value","status":"in_progress"}],"memory":["ACTIVE_ID=00aZ-007"]}`), testCall("next1", "read_file", `{"path":"second.txt"}`))
		case 3:
			answer(w, "", testCall("next2", "read_file", `{"path":"third.txt"}`))
		case 4:
			if strings.Contains(text, "Task working memory") && strings.Contains(text, value) {
				pinnedVisible.Store(true)
			}
			if !strings.Contains(text, value) {
				t.Error("exact data not delivered after long history")
				answer(w, "Missing data.")
				return
			}
			// Extract from actual delivered content (not the test fixture).
			start := strings.Index(text, "ACTIVE_ID=") + len("ACTIVE_ID=")
			got := text[start:]
			if at := strings.IndexAny(got, "\n\r\" "); at >= 0 {
				got = got[:at]
			}
			args, _ := json.Marshal(map[string]string{"path": "result.txt", "content": got})
			answer(w, "", testCall("write", "write_file", string(args)))
		case 5:
			if strings.Contains(text, "Task working memory") && strings.Contains(text, `"possible_change_since_observation":true`) {
				staleVisible.Store(true)
			}
			answer(w, "", testCall("done", "todowrite", `{"todos":[{"content":"collect and write exact value","status":"completed"}]}`))
		default:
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
	t.Logf("rounds=%d summary=%d main_input_est=%d summary_input_est=%d state=%s memory=%v stale=%v", rounds.Load(), summaries.Load(), mainInput.Load(), summaryInput.Load(), v.LastState, pinnedVisible.Load(), staleVisible.Load())
	if e != nil || string(b) != "00aZ-007" || v.LastState != "succeeded" || !pinnedVisible.Load() || !staleVisible.Load() {
		t.Fatal(e, string(b), v.LastState)
	}
	var state struct {
		State string
		Task  *taskstate.State
	}
	json.Unmarshal(request(t, c, "GET", base+"/task-state", nil, 200), &state)
	if state.Task == nil || len(state.Task.Notes) != 1 || state.Task.Notes[0].Text != value || state.Task.Rounds != 6 || state.Task.Progress.WorkEvidence != true {
		t.Fatal(state.Task)
	}
	n := state.Task.Notes[0]
	if n.Record > len(v.History) || !strings.Contains(v.History[n.Record-1].Content, value) {
		t.Fatal("missing original evidence")
	}
	restored, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	rv := restored.sessions[s.ID]
	if rv.Task == nil || rv.Task.Notes[0] != n || rv.Task.Rounds != 6 || rv.PermissionMode != modeAsk {
		t.Fatal("reloaded state mismatch")
	}
	var branch Session
	json.Unmarshal(request(t, c, "POST", base+"/fork", nil, 200), &branch)
	if c.sessions[branch.ID].Task != nil {
		t.Fatal("task state leaked to branch")
	}
}
