package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/planexecute"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Fixed model policy with real Runtime and independent filesystem oracle.
// This measures orchestration and the actual gate, NOT live model competence.
func TestPlanExecute131Harness(t *testing.T) {
	for _, scenario := range []string{"goal_baseline", "planned_success", "replan_recovery", "no_evidence_recovery", "planner_side_effect", "no_replan", "wrong_artifact", "budget", "batch_order_recovery", "fast_advance", "failed_step_replan", "unresolved_failure"} {
		t.Run(scenario, func(t *testing.T) {
			var calls atomic.Int32
			var tokens atomic.Int64
			var projectionErrors atomic.Int32
			var rejectedEarly atomic.Bool
			var root string
			plan1 := `{"todos":[{"content":"read source","status":"pending"},{"content":"produce result","status":"pending"}]}`
			plan2 := `{"todos":[{"content":"read source","status":"completed"},{"content":"produce result","status":"pending"}]}`
			plan3 := `{"todos":[{"content":"read source","status":"completed"},{"content":"write and verify result","status":"pending"}]}`
			plan4 := `{"todos":[{"content":"read source","status":"completed"},{"content":"write and verify result","status":"completed"}]}`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage
					Tools    []map[string]any
				}
				if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
					http.Error(w, "bad", 400)
					return
				}
				tokens.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
				n := int(calls.Add(1))
				id := func(k string) string { return fmt.Sprintf("%s-%d", k, n) }
				todo := func(a string) ToolCall { return testCall(id("todo"), "todowrite", a) }
				read := func() ToolCall { return testCall(id("read"), "read_file", `{"path":"input.txt"}`) }
				write := func() ToolCall {
					a := `{"path":"result.txt","content":"correct\n"}`
					if scenario == "wrong_artifact" {
						a = `{"path":"result.txt","content":"wrong\n"}`
					}
					return testCall(id("write"), "write_file", a)
				}
				var phase string
				for _, m := range q.Messages {
					for _, p := range []string{"PLANNING", "EXECUTING", "REPLANNING", "FINAL"} {
						if strings.Contains(m.Content, "PlanExecute phase "+p+":") {
							phase = p
						}
					}
				}
				if scenario == "goal_baseline" {
					if phase != "" {
						projectionErrors.Add(1)
					}
					switch n {
					case 1:
						answer(w, "", read(), todo(plan2))
					case 2:
						answer(w, "", write(), todo(`{"todos":[{"content":"read source","status":"completed"},{"content":"produce result","status":"completed"}]}`))
					default:
						answer(w, "done")
					}
					return
				}
				if phase == "PLANNING" || phase == "REPLANNING" {
					if len(q.Tools) != 1 {
						projectionErrors.Add(1)
					} else {
						f, _ := q.Tools[0]["function"].(map[string]any)
						if f["name"] != "todowrite" {
							projectionErrors.Add(1)
						}
					}
				} else if phase == "EXECUTING" || phase == "FINAL" {
					if len(q.Tools) < 2 {
						projectionErrors.Add(1)
					}
				} else {
					projectionErrors.Add(1)
				}
				if scenario == "planner_side_effect" {
					answer(w, "", write(), todo(plan1))
					return
				}
				if scenario == "fast_advance" {
					switch n {
					case 1:
						answer(w, "", todo(plan1))
					case 2:
						answer(w, "", read(), todo(`{"todos":[{"content":"read source","status":"completed"},{"content":"produce result","status":"in_progress"}]}`))
					case 3:
						answer(w, "", write(), todo(`{"todos":[{"content":"read source","status":"completed"},{"content":"produce result","status":"completed"}]}`))
					case 4:
						answer(w, "", todo(`{"todos":[{"content":"read source","status":"completed"},{"content":"produce result","status":"completed"}]}`))
					default:
						answer(w, "done")
					}
					return
				}
				if scenario == "failed_step_replan" || scenario == "unresolved_failure" {
					// The first observation is a real tool failure. A cancelled
					// step must not be counted as completed. A critical failure
					// must still be resolved even after replacing the plan.
					switch n {
					case 1:
						answer(w, "", todo(plan1))
					case 2:
						fail := testCall(id("missing"), "read_file", `{"path":"missing-source.txt"}`)
						if scenario == "unresolved_failure" {
							fail = testCall(id("badedit"), "edit_file", `{"path":"input.txt","old_text":"NOT_PRESENT","new_text":"bad"}`)
						}
						answer(w, "", fail, todo(`{"todos":[{"content":"read source","status":"cancelled"},{"content":"produce result","status":"pending"}]}`))
					case 3:
						answer(w, "", todo(`{"todos":[{"content":"read alternate source","status":"pending"},{"content":"produce result","status":"pending"}]}`))
					case 4:
						answer(w, "", read(), todo(`{"todos":[{"content":"read alternate source","status":"completed"},{"content":"produce result","status":"in_progress"}]}`))
					case 5:
						answer(w, "", write(), todo(`{"todos":[{"content":"read alternate source","status":"completed"},{"content":"produce result","status":"completed"}]}`))
					case 6:
						answer(w, "", todo(`{"todos":[{"content":"read alternate source","status":"completed"},{"content":"produce result","status":"completed"}]}`))
					default:
						answer(w, "done")
					}
					return
				}
				if n == 1 {
					answer(w, "", todo(plan1))
					return
				}
				k := n
				if scenario == "no_evidence_recovery" {
					if n == 2 {
						answer(w, "", todo(plan2))
						return
					}
					k--
				}
				if scenario == "batch_order_recovery" {
					if n == 2 {
						answer(w, "", todo(plan2), write())
						return
					}
					if n == 3 {
						_, e := os.Stat(filepath.Join(root, "result.txt"))
						rejectedEarly.Store(os.IsNotExist(e))
					}
					k--
				}
				if scenario == "replan_recovery" {
					if n == 3 {
						answer(w, "", todo(`{"todos":[{"content":"write and verify result","status":"pending"}]}`))
						return
					}
					if n > 3 {
						k--
					}
				}
				switch k {
				case 2:
					answer(w, "", read(), todo(plan2))
				case 3:
					answer(w, "", todo(plan3))
				case 4:
					answer(w, "", write(), todo(plan4))
				case 5:
					if scenario == "no_replan" {
						answer(w, "done")
						return
					}
					answer(w, "", todo(plan4))
				default:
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
			root = s.Location.Directory
			if e = os.WriteFile(filepath.Join(root, "input.txt"), []byte("source\n"), 0600); e != nil {
				t.Fatal(e)
			}
			mode := "planned"
			rounds := 14
			if scenario == "goal_baseline" {
				mode = "goal"
			}
			if scenario == "budget" {
				rounds = 3
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": mode, "maxRounds": rounds, "taskMinutes": 1, "commandSeconds": 10}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n{\"checks\":[{\"kind\":\"file_equals\",\"path\":\"result.txt\",\"content\":\"correct\\n\"},{\"kind\":\"unchanged\",\"path\":\"input.txt\"}]}\nEND_TASK_CONTRACT\nRead source and produce result.txt."}, 200)
			runFinished(t, c, s.ID)
			c.mu.Lock()
			state := c.sessions[s.ID].LastState
			plan := c.sessions[s.ID].Task.Plan.Clone()
			hist := append([]ChatMessage(nil), c.sessions[s.ID].History...)
			c.mu.Unlock()
			result, err := os.ReadFile(filepath.Join(root, "result.txt"))
			input, ie := os.ReadFile(filepath.Join(root, "input.txt"))
			artifact := err == nil && string(result) == "correct\n" && ie == nil && string(input) == "source\n"
			expected := scenario == "goal_baseline" || scenario == "planned_success" || scenario == "replan_recovery" || scenario == "no_evidence_recovery" || scenario == "batch_order_recovery" || scenario == "fast_advance" || scenario == "failed_step_replan"
			if scenario == "no_replan" || scenario == "unresolved_failure" {
				if !artifact {
					t.Fatal("expected correct artifact but unfinished protocol")
				}
			} else if artifact != expected {
				t.Fatalf("artifact mismatch %s (%s) %v", scenario, state, err)
			}
			phase := ""
			steps := 0
			fast := 0
			aborted := 0
			if plan != nil {
				phase = plan.Phase
				steps = len(plan.Executed)
				fast = plan.FastAdvances
				aborted = len(plan.Aborted)
			}
			row, _ := json.Marshal(map[string]any{"case": scenario, "requests": calls.Load(), "estimated_input_tokens": tokens.Load(), "state": state, "artifact_pass": artifact, "expected_complete": expected, "phase": phase, "executed_steps": steps, "projection_errors": projectionErrors.Load(), "fast_advances": fast, "aborted_steps": aborted})
			t.Log("PLAN131_JSON " + string(row))
			if (state == "succeeded") != expected || projectionErrors.Load() != 0 {
				t.Fatalf("oracle mismatch %s; history=%+v", row, hist)
			}
			if expected && mode == "planned" && (plan == nil || plan.Phase != planexecute.Final || len(plan.Executed) != 2) {
				t.Fatal("plan not final", plan)
			}
			if scenario == "planner_side_effect" && (!os.IsNotExist(err) || calls.Load() != 3) {
				t.Fatal("side effect or budget", err, calls.Load())
			}
			if scenario == "fast_advance" && (calls.Load() != 5 || fast != 1) {
				t.Fatal("fast advance not exercised", calls.Load(), fast)
			}
			if (scenario == "failed_step_replan" || scenario == "unresolved_failure") && (aborted != 1 || fast != 1 || plan.Executed[0].Step != "read alternate source") {
				t.Fatal("failed step was not replaced", plan)
			}
			if scenario == "budget" && calls.Load() != 3 {
				t.Fatal("planner did not share round budget", calls.Load())
			}
			if scenario == "batch_order_recovery" && !rejectedEarly.Load() {
				t.Fatal("invalid mixed batch performed a side effect")
			}
		})
	}
}
