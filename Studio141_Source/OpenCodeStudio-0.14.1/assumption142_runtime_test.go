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

// Real runtime and actual file/command effects, deterministic HTTP decisions.
// The same fixture runs against the original and candidate without an LLM.
// This demonstrates routing and evidence rejection, not model intelligence.
func TestAssumption142Runtime(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 needed")
	}
	baseline := os.Getenv("STUDIO142_AB_BASELINE") == "1"
	for _, scenario := range []string{"repair", "persistent_missing", "complete", "simple", "dynamic", "stale"} {
		t.Run(scenario, func(t *testing.T) {
			var builders, reviews atomic.Int32
			call := func(id, name string, args map[string]any) ToolCall {
				b, _ := json.Marshal(args)
				return testCall(id, name, string(b))
			}
			write := func(id, path, content string) ToolCall {
				return call(id, "write_file", map[string]any{"path": path, "content": content})
			}
			check := func(id string, both bool) ToolCall {
				code := "from pathlib import Path\na=int(Path('a.txt').read_text())\nassert a == 6\nprint('A checked')\n"
				if both {
					code += "b=int(Path('b.txt').read_text())\nassert a+b == 10 and b == 4\nprint('combined capacity checked')\n"
				}
				return call(id, "run_command", map[string]any{"program": py, "args": []string{"-c", code}})
			}
			todo := func(id string) ToolCall {
				return testCall(id, "todowrite", `{"todos":[{"content":"outputs verified","status":"completed"}]}`)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage    `json:"messages"`
					Tools    []map[string]any `json:"tools"`
				}
				if json.NewDecoder(r.Body).Decode(&q) != nil || len(q.Messages) < 1 {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				system := q.Messages[0].Content
				if strings.Contains(system, "skeptical independent reviewer") {
					reviews.Add(1)
					if len(q.Tools) != 0 || len(q.Messages) != 2 || strings.Contains(q.Messages[1].Content, "BUILDER_ASSERTION") || !strings.Contains(system, "existing implementation") && !strings.Contains(system, "assumptions in the old code") {
						t.Error("wrong reviewer boundary")
					}
					var p struct {
						Required string            `json:"required_command_evidence_id"`
						Evidence []ToolEvidence    `json:"evidence"`
						Criteria []json.RawMessage `json:"criteria"`
					}
					if json.Unmarshal([]byte(q.Messages[1].Content), &p) != nil || len(p.Criteria) != 0 {
						t.Error("invalid packet or synthetic immutable criteria")
					}
					source, command := "", ""
					for _, e := range p.Evidence {
						if e.Tool == "read_file" && strings.Contains(e.Output, "combined capacity=10") {
							source = e.Output
						}
						if e.ID == p.Required {
							command = e.Output
						}
					}
					if source == "" || !strings.Contains(command, "A checked") {
						t.Error("missing actual evidence", source, command)
					}
					v, reason := "NEEDS_WORK", "combined capacity assertion absent"
					if strings.Contains(command, "combined capacity checked") {
						v, reason = "PASS", "combined capacity independently checked"
					}
					out, _ := json.Marshal(map[string]any{"verdict": v, "evidence_ids": []string{p.Required}, "reason": reason})
					answer(w, string(out))
					return
				}
				n := builders.Add(1)
				prompt := strings.Contains(system, "distinguish user requirements and input/config constraints")
				wantPrompt := !baseline && scenario != "simple" && (scenario != "dynamic" || n >= 3)
				if prompt != wantPrompt {
					t.Errorf("builder round %d guidance=%v want %v", n, prompt, wantPrompt)
				}
				switch n {
				case 1:
					answer(w, "", call("read", "read_file", map[string]any{"path": "config.txt"}))
					return
				case 2:
					if scenario == "simple" {
						answer(w, "", write("a", "a.txt", "6"), write("test", "test_export.py", "# regression fixture\n"), check("a-check", false), todo("done"))
						return
					}
					b := "5"
					if scenario == "complete" || scenario == "stale" {
						b = "4"
					}
					calls := []ToolCall{write("a", "a.txt", "6"), write("b", "b.txt", b), check("a-check", scenario == "complete" || scenario == "stale"), todo("done")}
					if scenario == "stale" {
						calls = append(calls, write("late", "b.txt", "5"))
					}
					answer(w, "", calls...)
					return
				}
				if scenario == "repair" || scenario == "dynamic" || scenario == "stale" {
					for _, h := range q.Messages {
						if n == 4 && (strings.Contains(h.Content, "combined capacity assertion absent") || strings.Contains(h.Content, "缺少最近一次文件修改")) {
							answer(w, "", write(fmt.Sprint("repair-", n), "b.txt", "4"), check(fmt.Sprint("both-", n), true), todo(fmt.Sprint("done-", n)))
							return
						}
					}
				}
				answer(w, "BUILDER_ASSERTION complete")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			for name, v := range map[string]string{"config.txt": "combined capacity=10\nA=6\nB=4\n", "a.txt": "0", "b.txt": "0"} {
				if e = os.WriteFile(filepath.Join(s.Location.Directory, name), []byte(v), 0600); e != nil {
					t.Fatal(e)
				}
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 12}, 200)
			task := "Repair the broken output across two components. Read config.txt. Both outputs must satisfy the combined capacity constraint and preserve the configured values."
			if scenario == "simple" {
				task = "Fix the value in a.txt to 6."
			}
			if scenario == "dynamic" {
				task = "Repair the broken export."
			}
			request(t, c, "POST", base+"/prompt", map[string]string{"text": task}, 200)
			runFinished(t, c, s.ID)
			got := c.sessions[s.ID]
			a, _ := os.ReadFile(filepath.Join(got.Location.Directory, "a.txt"))
			b, _ := os.ReadFile(filepath.Join(got.Location.Directory, "b.txt"))
			oracle := string(a) == "6" && (scenario == "simple" || string(b) == "4")
			fmt.Printf("assumption_ab scenario=%s baseline=%t state=%s oracle=%t builder=%d reviewer=%d\n", scenario, baseline, got.LastState, oracle, builders.Load(), reviews.Load())
			wantState, wantOracle, wantReview := "succeeded", true, int32(2)
			if baseline {
				wantReview = 0
				wantOracle = scenario == "simple" || scenario == "complete"
			} else {
				switch scenario {
				case "persistent_missing":
					wantState = "failed"
					wantOracle = false
					wantReview = 1
				case "simple":
					wantReview = 0
				case "complete", "stale":
					wantReview = 1
				}
			}
			if got.LastState != wantState || oracle != wantOracle || reviews.Load() != wantReview {
				t.Fatalf("state=%s oracle=%t reviewer=%d; want %s %t %d", got.LastState, oracle, reviews.Load(), wantState, wantOracle, wantReview)
			}
		})
	}
}
