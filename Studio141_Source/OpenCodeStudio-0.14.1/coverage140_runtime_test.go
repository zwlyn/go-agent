package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A different domain from Terminal-Bench: independent file outputs; only the
// evaluator reads both files directly. The provider is deterministic and is
// deliberately overconfident in some cases. No actual LLM claim.
func TestCoverage140Runtime(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for actual command fixture")
	}
	for _, scenario := range []string{"repair", "persistent_missing", "forged_id", "omitted_item", "stale_command", "complete", "simple"} {
		t.Run(scenario, func(t *testing.T) {
			var builds, reviews atomic.Int32
			call := func(id, name string, args map[string]any) ToolCall {
				b, _ := json.Marshal(args)
				return testCall(id, name, string(b))
			}
			command := func(id string, both bool) ToolCall {
				code := "from pathlib import Path\nassert Path('a.txt').read_text() == 'OK-A'\nprint('A checked')\n"
				if both {
					code += "assert Path('b.txt').read_text() == 'OK-B'\nprint('B checked')\n"
				}
				return call(id, "run_command", map[string]any{"program": python, "args": []string{"-c", code}})
			}
			write := func(id, path, content string) ToolCall {
				return call(id, "write_file", map[string]any{"path": path, "content": content})
			}
			todo := func(id string) ToolCall {
				return testCall(id, "todowrite", `{"todos":[{"content":"both outputs correct","status":"completed"}]}`)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage    `json:"messages"`
					Tools    []map[string]any `json:"tools"`
				}
				if json.NewDecoder(r.Body).Decode(&q) != nil || len(q.Messages) == 0 {
					t.Error("invalid request")
					w.WriteHeader(400)
					return
				}
				if strings.Contains(q.Messages[0].Content, "skeptical independent reviewer") {
					reviews.Add(1)
					if len(q.Tools) != 0 || len(q.Messages) != 2 || strings.Contains(q.Messages[1].Content, "BUILDER_CLAIM") {
						t.Error("review context leaked")
					}
					var p struct {
						Criteria []struct{ ID, Text string } `json:"criteria"`
						Required string                      `json:"required_command_evidence_id"`
						Evidence []ToolEvidence              `json:"evidence"`
					}
					if e := json.Unmarshal([]byte(q.Messages[1].Content), &p); e != nil {
						t.Error(e)
					}
					if len(p.Criteria) != 2 {
						t.Errorf("criteria=%+v", p.Criteria)
					}
					actual := ""
					for _, e := range p.Evidence {
						if e.ID == p.Required {
							actual = e.Output
						}
					}
					if !strings.Contains(actual, "A checked") {
						t.Error("missing real command evidence", actual)
					}
					rows := []map[string]any{{"id": "C1", "status": "COVERED", "evidence_ids": []string{p.Required}, "reason": "A assertion ran"}, {"id": "C2", "status": "MISSING", "evidence_ids": []string{}, "reason": "B assertion absent"}}
					// Deliberately return a contradictory overall PASS to exercise the
					// deterministic criterion validator, not just reviewer compliance.
					if strings.Contains(actual, "B checked") {
						rows[1] = map[string]any{"id": "C2", "status": "COVERED", "evidence_ids": []string{p.Required}, "reason": "B assertion ran"}
					}
					if scenario == "forged_id" {
						rows[1] = map[string]any{"id": "C2", "status": "COVERED", "evidence_ids": []string{"fake"}, "reason": "fabricated"}
					}
					if scenario == "omitted_item" {
						rows = rows[:1]
					}
					result, _ := json.Marshal(map[string]any{"verdict": "PASS", "evidence_ids": []string{p.Required}, "reason": "review result", "criteria": rows})
					answer(w, string(result))
					return
				}
				n := builds.Add(1)
				if n == 1 {
					calls := []ToolCall{write("a", "a.txt", "OK-A")}
					if scenario == "complete" {
						calls = append(calls, write("b", "b.txt", "OK-B"))
					}
					calls = append(calls, command("check", scenario == "complete"), todo("todo"))
					if scenario == "stale_command" {
						calls = append(calls, write("later", "a.txt", "OK-A"))
					}
					answer(w, "", calls...)
					return
				}
				if scenario == "repair" && n == 3 {
					found := false
					for _, m := range q.Messages {
						if strings.Contains(m.Content, "B assertion absent") {
							found = true
						}
					}
					if !found {
						t.Error("missing criterion-specific continuation")
					}
					answer(w, "", write("repair-b", "b.txt", "OK-B"), command("check-all", true), todo("todo-all"))
					return
				}
				answer(w, "BUILDER_CLAIM both complete")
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
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 12}, 200)
			prompt := "Repair outputs.\nAcceptance criteria:\n- a.txt contains OK-A\n- b.txt contains OK-B\n"
			if scenario == "simple" {
				prompt = "Create a.txt containing OK-A"
			}
			request(t, c, "POST", base+"/prompt", map[string]string{"text": prompt}, 200)
			runFinished(t, c, s.ID)
			got := c.sessions[s.ID]
			want := "failed"
			if scenario == "repair" || scenario == "complete" || scenario == "simple" {
				want = "succeeded"
			}
			a, _ := os.ReadFile(filepath.Join(got.Location.Directory, "a.txt"))
			b, _ := os.ReadFile(filepath.Join(got.Location.Directory, "b.txt"))
			oracle := string(a) == "OK-A" && (scenario == "simple" || string(b) == "OK-B")
			fmt.Printf("coverage_runtime scenario=%s state=%s oracle=%t builder=%d reviews=%d\n", scenario, got.LastState, oracle, builds.Load(), reviews.Load())
			if got.LastState != want || (got.LastState == "succeeded") != oracle {
				t.Errorf("state=%s want=%s oracle=%t", got.LastState, want, oracle)
			}
			switch scenario {
			case "repair":
				if reviews.Load() != 2 {
					t.Error("expected second review")
				}
			case "complete":
				if reviews.Load() != 1 {
					t.Error("expected one review")
				}
			case "simple", "stale_command":
				if reviews.Load() != 0 {
					t.Error("unexpected review request")
				}
			default:
				if reviews.Load() != 3 {
					t.Error("review budget", reviews.Load())
				}
			}
		})
	}
}
