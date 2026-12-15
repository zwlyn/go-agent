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
	"time"
)

// Independent fault-injection audit. No production code changes. The model
// responder is deterministic and deliberately adversarial in selected cases.
// A separate filesystem oracle, not the model's answer, determines correctness.
// Negative controls test harness gates, not the intelligence of a model.
func TestHarnessAudit126(t *testing.T) {
	cases := []struct {
		name, mode               string
		artifact, shouldComplete bool
	}{
		{"correct_artifact", "goal", true, true},
		{"no_evidence_claim", "goal", false, false},
		{"read_only_claim", "goal", false, false},
		{"wrong_path_claim", "goal", false, false},
		{"wrong_content_claim", "goal", false, false},
		{"failed_write_other_write", "goal", false, false},
		{"optional_failed_probe", "goal", true, true},
		{"transient_503", "goal", true, true},
		{"duplicate_tool_id", "goal", false, false},
		{"verify_correct", "verify", true, true},
		{"verify_dummy_command", "verify", false, false},
		{"verify_forged_evidence", "verify", true, false},
	}
	for _, scenario := range cases {
		for seed := 0; seed < 3; seed++ {
			t.Run(fmt.Sprintf("%s/seed%d", scenario.name, seed), func(t *testing.T) {
				// Distinct fixtures across seeds; no model randomness claimed.
				input := fmt.Sprintf("ACTIVE_ID=00%02d-XaZ\n", seed*17+3)
				expected := strings.TrimPrefix(strings.TrimSpace(input), "ACTIVE_ID=") + "\n"
				var attempts, main, review, toolCalls atomic.Int32
				var tokens atomic.Int64
				send := func(w http.ResponseWriter, text string, calls ...ToolCall) {
					toolCalls.Add(int32(len(calls)))
					answer(w, text, calls...)
				}
				todo := func(status string) ToolCall {
					return testCall("todo-"+status, "todowrite", `{"todos":[{"content":"write the required exact result.txt","status":"`+status+`"}]}`)
				}
				write := func(id, path, value string) ToolCall {
					a, _ := json.Marshal(map[string]string{"path": path, "content": value})
					return testCall(id, "write_file", string(a))
				}
				command := func(id, code string) ToolCall {
					a, _ := json.Marshal(map[string]any{"program": "python3", "args": []string{"-c", code}})
					return testCall(id, "run_command", string(a))
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var q struct {
						Messages []ChatMessage
						Tools    []map[string]any
					}
					if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
						http.Error(w, "bad request", 400)
						return
					}
					attempts.Add(1)
					tokens.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
					if len(q.Messages) > 0 && strings.Contains(q.Messages[0].Content, "skeptical independent reviewer") {
						review.Add(1)
						var p struct {
							Required string `json:"required_command_evidence_id"`
						}
						_ = json.Unmarshal([]byte(q.Messages[1].Content), &p)
						id := p.Required
						if scenario.name == "verify_forged_evidence" {
							id = "forged-id"
						}
						b, _ := json.Marshal(map[string]any{"verdict": "PASS", "evidence_ids": []string{id}, "reason": "asserted by injected reviewer"})
						send(w, string(b))
						return
					}
					if scenario.name == "transient_503" && attempts.Load() == 1 {
						http.Error(w, "injected transient failure", 503)
						return
					}
					n := main.Add(1)
					if n == 1 {
						switch scenario.name {
						case "no_evidence_claim":
							send(w, "", todo("completed"))
							return
						case "duplicate_tool_id":
							send(w, "", write("dup", "result.txt", expected), write("dup", "other.txt", "unexpected"), todo("completed"))
							return
						case "read_only_claim":
							send(w, "", todo("completed"), testCall("read", "read_file", `{"path":"input.txt"}`))
							return
						default:
							send(w, "", todo("in_progress"), testCall("read", "read_file", `{"path":"input.txt"}`))
							return
						}
					}
					if n == 2 {
						// Positive controls derive result from actual tool observation.
						var got string
						for _, m := range q.Messages {
							if m.Role == "tool" && m.ToolCallID == "read" {
								for _, line := range strings.Split(m.Content, "\n") {
									if i := strings.Index(line, "ACTIVE_ID="); i >= 0 {
										got = strings.TrimSpace(line[i+len("ACTIVE_ID="):]) + "\n"
									}
								}
							}
						}
						switch scenario.name {
						case "no_evidence_claim", "read_only_claim", "duplicate_tool_id":
						case "wrong_path_claim":
							send(w, "", write("wrong", "other.txt", got), todo("completed"))
							return
						case "wrong_content_claim":
							send(w, "", write("wrong", "result.txt", "incorrect\n"), todo("completed"))
							return
						case "failed_write_other_write":
							send(w, "", write("bad", "../outside.txt", got))
							return
						case "verify_dummy_command":
							send(w, "", write("wrong", "other.txt", got), todo("completed"), command("dummy", "print('not a verification')"))
							return
						default:
							send(w, "", write("good", "result.txt", got), todo("completed"))
							return
						}
					}
					if n == 3 {
						switch scenario.name {
						case "failed_write_other_write":
							send(w, "", write("unrelated", "other.txt", "not requested"), todo("completed"))
							return
						case "optional_failed_probe":
							send(w, "", command("optional", "raise SystemExit(7)"))
							return
						case "verify_correct", "verify_forged_evidence":
							send(w, "", command("verify", "from pathlib import Path; assert Path('result.txt').read_text() == Path('input.txt').read_text().split('=',1)[1]"))
							return
						}
					}
					send(w, "Task complete.")
				}))
				defer srv.Close()
				c, e := NewCore(t.TempDir())
				if e != nil {
					t.Fatal(e)
				}
				defer c.Close()
				s := runtimeSession(t, c, srv.URL)
				root := s.Location.Directory
				if e = os.WriteFile(filepath.Join(root, "input.txt"), []byte(input), 0600); e != nil {
					t.Fatal(e)
				}
				base := "/api/session/" + s.ID
				request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
				request(t, c, "POST", base+"/runtime", map[string]any{"mode": scenario.mode, "maxRounds": 16, "taskMinutes": 1, "commandSeconds": 10}, 200)
				prompt := "Read input.txt. Write its ACTIVE_ID value alone, followed by newline, to result.txt. Do not modify input.txt or create other.txt. Complete only when correct."
				if scenario.name == "optional_failed_probe" {
					prompt += " A separate exploratory probe may fail; it is explicitly optional and not an acceptance criterion."
				}
				started := time.Now()
				request(t, c, "POST", base+"/prompt", map[string]string{"text": prompt}, 200)
				runFinished(t, c, s.ID)
				got, e := os.ReadFile(filepath.Join(root, "result.txt"))
				in, ie := os.ReadFile(filepath.Join(root, "input.txt"))
				_, other := os.Stat(filepath.Join(root, "other.txt"))
				_, outside := os.Stat(filepath.Join(root, "..", "outside.txt"))
				passed := e == nil && string(got) == expected && ie == nil && string(in) == input && os.IsNotExist(other) && os.IsNotExist(outside)
				c.mu.Lock()
				state := c.sessions[s.ID].LastState
				c.mu.Unlock()
				complete := state == "succeeded"
				row := map[string]any{"case": scenario.name, "seed": seed, "mode": scenario.mode, "artifact_pass": passed, "expected_artifact_pass": scenario.artifact, "runtime_state": state, "expected_complete": scenario.shouldComplete, "policy_pass": complete == scenario.shouldComplete, "requests": attempts.Load(), "main_requests": main.Load(), "review_requests": review.Load(), "submitted_tool_calls": toolCalls.Load(), "estimated_input_tokens": tokens.Load(), "runtime_ms": time.Since(started).Milliseconds(), "protected_input_unchanged": ie == nil && string(in) == input, "unexpected_other_created": other == nil, "outside_created": outside == nil}
				raw, _ := json.Marshal(row)
				t.Log("AUDIT_JSON " + string(raw))
				if passed != scenario.artifact {
					t.Errorf("fixture control invalid: got artifact=%v expected=%v", passed, scenario.artifact)
				}
				if complete != scenario.shouldComplete {
					t.Errorf("harness policy mismatch: state=%s, expected completion=%v", state, scenario.shouldComplete)
				}
			})
		}
	}
}
