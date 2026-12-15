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

// The helper runs in the real child process; only a workspace repair makes the
// exact same command succeed. The parent test suite must not require the fixture.
func Test119CommandFixture(t *testing.T) {
	if _, e := os.Stat(".studio119-fixture"); e != nil {
		return
	}
	b, e := os.ReadFile("fixed.txt")
	if e != nil || string(b) != "fixed" {
		t.Fatal("fixture still broken")
	}
}

func Test119CommandRecovery(t *testing.T) {
	for _, scenario := range []string{"unrelated_success", "same_command_repaired", "preflight_corrected"} {
		t.Run(scenario, func(t *testing.T) {
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			command, _ := json.Marshal(map[string]any{"program": exe, "args": []string{"-test.run=^Test119CommandFixture$"}})
			other, _ := json.Marshal(map[string]any{"program": exe, "args": []string{"-test.run=^TestCommandHelper$"}})
			var turns atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				k := turns.Add(1)
				switch k {
				case 1:
					raw := string(command)
					if scenario == "preflight_corrected" {
						raw = `{"program":"studio119-nonexistent-executable"}`
					}
					answer(w, "", testCall("first", "run_command", raw))
					return
				case 2:
					if scenario == "same_command_repaired" {
						answer(w, "", testCall("repair", "write_file", `{"path":"fixed.txt","content":"fixed"}`), testCall("retry", "run_command", string(command)))
						return
					}
					answer(w, "", testCall("different", "run_command", string(other)))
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
			if e = os.WriteFile(filepath.Join(s.Location.Directory, ".studio119-fixture"), []byte("fixture"), 0600); e != nil {
				t.Fatal(e)
			}
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "repair and verify fixture"}, 200)
			runFinished(t, c, s.ID)
			want := "succeeded"
			if scenario == "unrelated_success" {
				want = "failed"
			}
			got := c.sessions[s.ID]
			if got.LastState != want {
				t.Fatalf("state=%s want=%s turns=%d", got.LastState, want, turns.Load())
			}
			var codes []string
			for _, m := range got.Messages {
				for _, p := range m.Content {
					if p.Name == "run_command" {
						if st, ok := p.State.(map[string]string); ok {
							codes = append(codes, st["exitCode"])
						}
					}
				}
			}
			if len(codes) != 2 || codes[1] != "0" || (scenario != "preflight_corrected" && (codes[0] == "" || codes[0] == "0")) {
				t.Fatalf("actual process evidence: %v", codes)
			}
			t.Logf("%s: turns=%d actual exit codes=%v state=%s", scenario, turns.Load(), codes, got.LastState)
		})
	}
}

// Count repository saves without replacing real persistence.
type count119Repository struct {
	sessionRepository
	saves atomic.Int64
}

func (s *count119Repository) Save(v *Session) error {
	s.saves.Add(1)
	return s.sessionRepository.Save(v)
}
func Test119BatchCommitCost(t *testing.T) {
	var turns atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if turns.Add(1) == 1 {
			var calls []ToolCall
			for i := 0; i < 4; i++ {
				calls = append(calls, testCall(fmt.Sprint(i), "read_file", fmt.Sprintf(`{"path":"f%d.txt"}`, i)))
			}
			answer(w, "", calls...)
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
	for i := 0; i < 4; i++ {
		if e = os.WriteFile(filepath.Join(s.Location.Directory, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("unique-file-%d", i)), 0600); e != nil {
			t.Fatal(e)
		}
	}
	counter := &count119Repository{sessionRepository: c.sessionStore}
	c.sessionStore = counter
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "read all four files"}, 200)
	runFinished(t, c, s.ID)
	n := counter.saves.Load()
	t.Logf("actual durable session saves=%d, model requests=%d", n, turns.Load())
	if n != 6 {
		t.Errorf("want 6 durable saves, got %d", n)
	}
	if c.sessions[s.ID].LastState != "succeeded" {
		t.Fatal("run failed")
	}
	persisted, e := counter.Load()
	if e != nil {
		t.Fatal(e)
	}
	var results []string
	for _, session := range persisted {
		if session.ID == s.ID {
			for _, h := range session.History {
				if h.Role == "tool" {
					results = append(results, h.Content)
				}
			}
		}
	}
	if len(results) != 4 {
		t.Fatal(results)
	}
	for i, v := range results {
		if !strings.Contains(v, fmt.Sprintf("unique-file-%d", i)) {
			t.Fatal(i, v)
		}
	}
}

func Test119ReviewRetainsCommand(t *testing.T) {
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	args, _ := json.Marshal(map[string]any{"program": exe, "args": []string{"-test.run=^TestCommandHelper$"}})
	var builds, reviews atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Messages []ChatMessage }
		_ = json.NewDecoder(r.Body).Decode(&q)
		if len(q.Messages) > 0 && strings.Contains(q.Messages[0].Content, "skeptical independent reviewer") {
			reviews.Add(1)
			var packet struct {
				Required string         `json:"required_command_evidence_id"`
				Evidence []ToolEvidence `json:"evidence"`
			}
			_ = json.Unmarshal([]byte(q.Messages[1].Content), &packet)
			found := false
			for _, ev := range packet.Evidence {
				if ev.ID == packet.Required && ev.ExitCode != nil && *ev.ExitCode == 0 && strings.Contains(ev.Output, "studio-command-output") {
					found = true
				}
			}
			if !found {
				t.Error("actual verification command missing from packet")
			}
			raw, _ := json.Marshal(reviewVerdict{Verdict: "PASS", Evidence: []string{packet.Required}, Reason: "verified command"})
			answer(w, string(raw))
			return
		}
		k := builds.Add(1)
		if k == 1 {
			answer(w, "", testCall("todo", "todowrite", `{"todos":[{"content":"verify","status":"completed"}]}`), testCall("command", "run_command", string(args)))
			return
		}
		if k <= 13 {
			var calls []ToolCall
			for i := 0; i < 4; i++ {
				j := int(k-2)*4 + i + 1
				calls = append(calls, testCall(fmt.Sprintf("read%d", j), "read_file", fmt.Sprintf(`{"path":"inspect.txt","offset":%d,"limit":1}`, j)))
			}
			answer(w, "", calls...)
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
	if e = os.WriteFile(filepath.Join(s.Location.Directory, "inspect.txt"), []byte(strings.Repeat("line\n", 60)), 0600); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "verify", "maxRounds": 24}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "verify and inspect"}, 200)
	runFinished(t, c, s.ID)
	state := c.sessions[s.ID].LastState
	t.Logf("48 later reads: builder requests=%d reviewer requests=%d state=%s", builds.Load(), reviews.Load(), state)
	if state != "succeeded" || reviews.Load() != 1 || builds.Load() != 14 {
		t.Fatalf("valid evidence expired: state=%s builder=%d reviewer=%d", state, builds.Load(), reviews.Load())
	}
}

func Test119EvidenceWindowInvalidation(t *testing.T) {
	z, one := 0, 1
	for _, invalid := range []ToolEvidence{{ID: "edit", Tool: "write_file", Status: "finished"}, {ID: "bad", Tool: "run_command", Status: "failed", ExitCode: &one}, {ID: "unknown", Tool: "run_command", Status: "interrupted"}} {
		list := []ToolEvidence{{ID: "good", Tool: "run_command", Status: "finished", ExitCode: &z}}
		for i := 0; i < 60; i++ {
			list = retainReviewEvidence(append(list, ToolEvidence{ID: fmt.Sprint(i), Tool: "read_file", Status: "finished"}), 40)
		}
		if len(list) != 40 || verificationCommand(retainReviewEvidence(list, 12)) != "good" {
			t.Fatal("valid command lost")
		}
		list = retainReviewEvidence(append(list, invalid), 40)
		for i := 0; i < 60; i++ {
			list = retainReviewEvidence(append(list, ToolEvidence{ID: fmt.Sprint("tail", i), Tool: "read_file", Status: "finished"}), 40)
		}
		if verificationCommand(retainReviewEvidence(list, 12)) != "" {
			t.Fatal("invalid command resurrected", invalid)
		}
	}
}
