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

// Same deterministic responder and independent filesystem oracle on both versions.
func TestRecovery128Harness(t *testing.T) {
	for _, scenario := range []string{"schema_loop", "missing_program_loop", "correct_after_warning", "workspace_progress"} {
		t.Run(scenario, func(t *testing.T) {
			var requests atomic.Int32
			var tokens atomic.Int64
			var warned atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage
					Tools    []map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					http.Error(w, "bad", 400)
					return
				}
				tokens.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
				for _, m := range q.Messages {
					if strings.Contains(m.Content, "Runtime recovery: repeated pre-execution rejection") {
						warned.Store(true)
					}
				}
				n := requests.Add(1)
				id := func(x string) string { return fmt.Sprintf("%s-%d", x, n) }
				todo := func(status string) ToolCall {
					return testCall(id("todo"), "todowrite", `{"todos":[{"content":"produce result","status":"`+status+`"}]}`)
				}
				good := func() ToolCall {
					return testCall(id("good"), "write_file", `{"path":"result.txt","content":"correct\n"}`)
				}
				bad := testCall(id("bad"), "write_file", `{"content":"wrong"}`)
				if scenario == "missing_program_loop" {
					bad = testCall(id("bad"), "run_command", `{"program":"studio128-nonexistent-program-2c7e"}`)
				}
				if scenario == "correct_after_warning" && n == 3 {
					answer(w, "", good(), todo("completed"))
					return
				}
				if scenario == "correct_after_warning" && n > 3 {
					answer(w, "done")
					return
				}
				if scenario == "workspace_progress" {
					if n == 5 {
						answer(w, "", good(), todo("completed"))
						return
					}
					if n > 5 {
						answer(w, "done")
						return
					}
					a, _ := json.Marshal(map[string]string{"path": "progress.txt", "content": fmt.Sprint(n)})
					answer(w, "", bad, testCall(id("progress"), "write_file", string(a)), todo("in_progress"))
					return
				}
				answer(w, "", bad, todo("in_progress"), testCall(id("read"), "read_file", `{"path":"input.txt"}`))
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			root := s.Location.Directory
			if e = os.WriteFile(filepath.Join(root, "input.txt"), []byte("source\n"), 0600); e != nil {
				t.Fatal(e)
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 12, "taskMinutes": 1, "commandSeconds": 10}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n{\"checks\":[{\"kind\":\"file_equals\",\"path\":\"result.txt\",\"content\":\"correct\\n\"},{\"kind\":\"unchanged\",\"path\":\"input.txt\"}]}\nEND_TASK_CONTRACT\nProduce result.txt."}, 200)
			runFinished(t, c, s.ID)
			c.mu.Lock()
			state := c.sessions[s.ID].LastState
			c.mu.Unlock()
			result, err := os.ReadFile(filepath.Join(root, "result.txt"))
			input, ie := os.ReadFile(filepath.Join(root, "input.txt"))
			artifact := err == nil && string(result) == "correct\n" && ie == nil && string(input) == "source\n"
			expected := scenario != "schema_loop" && scenario != "missing_program_loop"
			row, _ := json.Marshal(map[string]any{"case": scenario, "requests": requests.Load(), "estimated_input_tokens": tokens.Load(), "warned": warned.Load(), "state": state, "artifact_pass": artifact, "expected_complete": expected})
			t.Log("RECOVERY_JSON " + string(row))
			if artifact != expected || (state == "succeeded") != expected {
				t.Fatalf("oracle mismatch %s", row)
			}
			if !expected && !os.IsNotExist(err) {
				t.Fatal("unexpected result file", err)
			}
		})
	}
}

func Test128RecoveryClassification(t *testing.T) {
	call := testCall("a", "run_command", `{"program":"missing"}`)
	zero := 0
	nonzero := 1
	for _, v := range []struct {
		name                       string
		ev                         ToolEvidence
		selection, reject, barrier bool
	}{
		{"typed preflight", ToolEvidence{Status: "failed", preflight: true}, false, true, false},
		{"launched failure", ToolEvidence{Status: "failed", preflight: true, ExitCode: &nonzero, recoveryKey: "actual"}, false, false, true},
		{"unknown", ToolEvidence{Status: "interrupted", preflight: true}, false, false, true},
		{"denied", ToolEvidence{Status: "denied", preflight: true}, false, false, true},
		{"job", ToolEvidence{Status: "failed", preflight: true, JobID: "job"}, false, false, true},
		{"discovery", ToolEvidence{Status: "failed", preflight: true}, true, false, true},
		{"success", ToolEvidence{Status: "finished", ExitCode: &zero}, false, false, true},
	} {
		t.Run(v.name, func(t *testing.T) {
			_, r, b := recoveryObservation(call, "error", v.ev, v.selection)
			if r != v.reject || b != v.barrier {
				t.Fatal(r, b)
			}
		})
	}
}
