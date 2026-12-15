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

func Test115CompletionGate(t *testing.T) {
	for _, scenario := range []string{"normal_checklist", "goal_no_evidence", "failed_write", "repair_write", "empty_reply", "cleared_checklist", "failed_loop"} {
		t.Run(scenario, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				k := n.Add(1)
				var q struct{ Messages []ChatMessage }
				_ = json.NewDecoder(r.Body).Decode(&q)
				todo := func(status string) ToolCall {
					return testCall(fmt.Sprint(k, "todo"), "todowrite", `{"todos":[{"content":"implement","status":"`+status+`"}]}`)
				}
				switch scenario {
				case "normal_checklist":
					if k == 1 {
						answer(w, "", todo("in_progress"))
						return
					}
					if k == 3 {
						answer(w, "", testCall("write", "write_file", `{"path":"done.txt","content":"done"}`), todo("completed"))
						return
					}
				case "goal_no_evidence":
					if k == 1 {
						answer(w, "", todo("completed"))
						return
					}
				case "failed_write", "repair_write":
					if k == 1 {
						answer(w, "", testCall("bad", "write_file", `{"path":"../outside.txt","content":"bad"}`), todo("completed"))
						return
					}
					if scenario == "repair_write" && k == 3 {
						answer(w, "", testCall("good", "write_file", `{"path":"done.txt","content":"done"}`))
						return
					}
				case "empty_reply":
					if k <= 2 {
						answer(w, "   ")
						return
					}
				case "cleared_checklist":
					if k == 1 {
						answer(w, "", todo("pending"))
						return
					}
					if k == 2 {
						answer(w, "", testCall("clear", "todowrite", `{"todos":[]}`))
						return
					}
				case "failed_loop":
					answer(w, "", testCall(fmt.Sprint(k), "write_file", `{"path":"../outside.txt","content":"bad"}`))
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
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			if scenario == "goal_no_evidence" {
				request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal"}, 200)
			}
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "run task"}, 200)
			runFinished(t, c, s.ID)
			want := "failed"
			if scenario == "normal_checklist" || scenario == "repair_write" || scenario == "empty_reply" {
				want = "succeeded"
			}
			got := c.sessions[s.ID]
			if got.LastState != want {
				t.Fatalf("%s want %s, calls=%d, messages=%+v", got.LastState, want, n.Load(), got.Messages)
			}
			if scenario == "normal_checklist" || scenario == "repair_write" {
				b, e := os.ReadFile(filepath.Join(s.Location.Directory, "done.txt"))
				if e != nil || string(b) != "done" || n.Load() != 4 {
					t.Fatal("real repair not executed", e, n.Load())
				}
			}
			if scenario == "failed_loop" && n.Load() != 5 {
				t.Fatal("failed loop not bounded", n.Load())
			}
			if scenario == "empty_reply" && n.Load() != 3 {
				t.Fatal("empty reply not retried", n.Load())
			}
			if scenario == "goal_no_evidence" && n.Load() != 4 {
				t.Fatal("unexpected continuation count", n.Load())
			}
		})
	}
}

func Test115ChildSharedValidationRetry(t *testing.T) {
	for _, scenario := range []string{"duplicate", "retry", "all_failed"} {
		t.Run(scenario, func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				k := n.Add(1)
				switch scenario {
				case "duplicate":
					answer(w, "", testCall("x", "list_files", `{"path":"."}`), testCall("x", "list_files", `{"path":"."}`))
					return
				case "retry":
					if k == 1 {
						w.WriteHeader(503)
						return
					}
				case "all_failed":
					if k == 1 {
						answer(w, "", testCall("x", "read_file", `{"path":"missing.txt"}`))
						return
					}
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
			m := c.models[c.sessions[s.ID].Model.ID]
			_, e = c.runReadAgent(context.Background(), s.ID, s.Location.Directory, m, "", "review", "inspect")
			if scenario == "retry" {
				if e != nil || n.Load() != 2 {
					t.Fatal(e, n.Load())
				}
			} else if e == nil {
				t.Fatal("child incorrectly succeeded")
			}
			if scenario == "duplicate" && n.Load() != 1 {
				t.Fatal(n.Load())
			}
		})
	}
}

func Test115GoalBackgroundRequiresRetrievedResult(t *testing.T) {
	for _, retrieve := range []bool{false, true} {
		t.Run(fmt.Sprint(retrieve), func(t *testing.T) {
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct{ Messages []ChatMessage }
				_ = json.NewDecoder(r.Body).Decode(&q)
				k := n.Add(1)
				if k == 1 {
					answer(w, "", testCall("job", "shell", `{"command":"echo actual-job-output","background":true}`), testCall("todo", "todowrite", `{"todos":[{"content":"run job","status":"completed"}]}`))
					return
				}
				if retrieve && k == 2 {
					for _, h := range q.Messages {
						if strings.HasPrefix(h.Content, "Background shell launched: ") {
							id := strings.Fields(h.Content)[3]
							id = strings.TrimSuffix(id, ".")
							answer(w, "", testCall("get", "job_status", fmt.Sprintf(`{"id":%q,"wait_ms":3000}`, id)))
							return
						}
					}
					t.Error("no launch result")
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
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal"}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "run job"}, 200)
			runFinished(t, c, s.ID)
			want := "failed"
			if retrieve {
				want = "succeeded"
			}
			got := c.sessions[s.ID]
			if got.LastState != want {
				t.Fatalf("state=%s want=%s messages=%+v", got.LastState, want, got.Messages)
			}
		})
	}
}

func Test115FailedCommandCannotComplete(t *testing.T) {
	for _, repair := range []bool{false, true} {
		t.Run(fmt.Sprint(repair), func(t *testing.T) {
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			var n atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				k := n.Add(1)
				if k == 1 || repair && k == 3 {
					flag := "-test.unknown_flag"
					if k == 3 {
						flag = "-test.run=^TestCommandHelper$"
					}
					a, _ := json.Marshal(map[string]any{"program": exe, "args": []string{flag}})
					answer(w, "", testCall(fmt.Sprint(k), "run_command", string(a)))
					return
				}
				answer(w, "all tests pass")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "run tests"}, 200)
			runFinished(t, c, s.ID)
			// A different command with exit 0 cannot establish that the original
			// failed invocation was repaired. The real same-command recovery is
			// covered by Test119CommandRecovery below.
			if c.sessions[s.ID].LastState != "failed" {
				t.Fatal(c.sessions[s.ID].LastState, "failed invocation masked")
			}
			if repair && n.Load() < 4 {
				t.Fatal("alternate command never executed", n.Load())
			}
		})
	}
}
