package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/toolengine"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func Test136GroupSchema(t *testing.T) {
	defs := runtimeTools(modeFull, false, 65536, true)
	for _, a := range []string{`{"description":"investigate","prompt":"scope","investigations":["code","tests"],"parallelism":2}`, `{"description":"legacy","prompt":"scope"}`} {
		if e := validateAdvertisedCall(testCall("x", "subagent", a), defs); e != nil {
			t.Fatal(e)
		}
	}
	for _, a := range []string{`{"description":"x","prompt":"x","investigations":"bad"}`, `{"description":"x","prompt":"x","investigations":[42]}`, `{"description":"x","prompt":"x","parallelism":3}`} {
		if e := validateAdvertisedCall(testCall("x", "subagent", a), defs); e == nil {
			t.Fatal(a)
		}
	}
	for _, a := range [][]string{{"one"}, {"one", " ONE "}, {"one", ""}, {"a", "b", "c", "d"}} {
		if validateInvestigations(a, 1, "scope") == nil {
			t.Fatal(a)
		}
	}
}
func Test136SharedReadEvidence(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "shared.txt")
	basicWrite(t, root, "shared.txt", "FIRST\nSecond\n")
	store := newInvestigationStore(3)
	ctx := context.Background()
	read := func(branch int, path string) string {
		t.Helper()
		s, err := store.read(ctx, branch, root, path, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first, second := read(0, path), read(1, path)
	if !strings.Contains(first, "FIRST") || !strings.Contains(second, "current bytes checked") || store.hits != 1 || store.parses != 1 {
		t.Fatal(first, second, store.hits, store.parses)
	}
	st, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	basicWrite(t, root, "shared.txt", "THIRD\nSecond\n")
	if e = os.Chtimes(path, st.ModTime(), st.ModTime()); e != nil {
		t.Fatal(e)
	}
	third := read(2, path)
	if strings.Contains(third, "FIRST") || !strings.Contains(third, "THIRD") || store.parses != 2 {
		t.Fatal(third)
	}
	// Verify actual registry checks still reject traversal and mutation.
	snap, e := toolengine.NewSnapshot(studioRegistry().Definitions(toolengine.Selection{Child: true}))
	if e != nil {
		t.Fatal(e)
	}
	scope := toolScope{root: root, child: true, investigation: store}
	for _, call := range []toolengine.Call{{Name: "read_file", Arguments: `{"path":"../outside"}`}, {Name: "write_file", Arguments: `{"path":"bad.txt","content":"bad"}`}} {
		r := studioRegistry().Execute(ctx, scope, call, modeRead, &snap, nil)
		if r.Status == toolengine.Finished {
			t.Fatal(r)
		}
	}
	findings := []investigationFinding{{Branch: 1, Status: "finished", Finding: strings.Repeat("重复结论😀", 6000)}, {Branch: 2, Status: "finished", Finding: strings.Repeat("重复结论😀", 6000)}, {Branch: 3, Status: "failed", Finding: "model failed"}}
	raw := store.report(findings, 2, 1200, "")
	var rep investigationReport
	if e = json.Unmarshal([]byte(raw), &rep); e != nil {
		t.Fatal(e)
	}
	if estimateText(raw) > 1200 || len(rep.Findings) != 3 || rep.Findings[1].DuplicateOf != 1 || rep.Findings[2].Status != "failed" || rep.UniquePages != 2 {
		t.Fatal(raw)
	}
	if len(rep.Evidence) != 2 || !rep.Evidence[0].VersionConflict || !rep.Evidence[1].VersionConflict {
		t.Fatal("missing version conflict", raw)
	}
	t.Logf("shared reads: parses=%d cache_hits=%d unique=%d report_estimate=%d", store.parses, store.hits, len(store.pages), estimateText(raw))
}
func Test136BranchScheduling(t *testing.T) {
	for _, parallel := range []int{1, 2} {
		t.Run(fmt.Sprint(parallel), func(t *testing.T) {
			var active, peak atomic.Int32
			out := runInvestigationBranches(context.Background(), 3, parallel, func(ctx context.Context, i int) (string, error) {
				n := active.Add(1)
				defer active.Add(-1)
				for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
				}
				time.Sleep(10 * time.Millisecond)
				if i == 1 {
					return "", errors.New("failed branch")
				}
				return fmt.Sprint(i), nil
			})
			if int(peak.Load()) != parallel || out[0].Finding != "0" || out[1].Status != "failed" || out[2].Finding != "2" {
				t.Fatal(peak.Load(), out)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := runInvestigationBranches(ctx, 3, 1, func(ctx context.Context, i int) (string, error) { cancel(); return "", ctx.Err() })
	if out[0].Status != "cancelled" || out[1].Status != "not_started" || out[2].Status != "not_started" {
		t.Fatal(out)
	}
}

// Real parent Runtime and Tool Engine with a deterministic local HTTP model.
// Only the parent writes, after receiving the group's independently sourced data.
func Test136InvestigationRuntime(t *testing.T) {
	for _, tc := range []struct {
		parallel int
		reuse    bool
	}{{0, false}, {1, false}, {2, false}, {0, true}, {1, true}, {2, true}} {
		parallel, reuse := tc.parallel, tc.reuse
		t.Run(fmt.Sprintf("parallel%d_reuse%t", parallel, reuse), func(t *testing.T) {
			var parent, child, input atomic.Int32
			questions := []string{"code", "dependency", "tests"}
			if reuse {
				for i := range questions {
					questions[i] += " shared.txt"
				}
			}
			expectedProjections := 0
			if reuse && parallel > 0 {
				expectedProjections = 3 - parallel
			}
			expectedChild := 6 - expectedProjections
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage
					Tools    []map[string]any
				}
				if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				input.Add(int32(estimateRequestWithTools(q.Messages, q.Tools)))
				msg := ChatMessage{Role: "assistant"}
				finish := "tool_calls"
				last := q.Messages[len(q.Messages)-1]
				user := ""
				for _, m := range q.Messages {
					if m.Role == "user" {
						user = m.Content
						break
					}
				}
				if strings.Contains(user, "Independent question:") {
					child.Add(1)
					for _, d := range q.Tools {
						switch toolengine.Name(d) {
						case "write_file", "run_command", "subagent", "mcp_call":
							t.Error("unsafe child catalog")
						}
					}
					if last.Role == "user" && !strings.Contains(user, "[Host shared read observations,") {
						msg.ToolCalls = []ToolCall{testCall("child-read", "read_file", `{"path":"shared.txt"}`)}
					} else {
						if !strings.Contains(last.Content, "00Ab-007") || parallel > 0 && !strings.Contains(last.Content, "Shared observation E-") {
							t.Error("missing read evidence", last.Content)
						}
						msg.Content = "shared.txt:1 ID=00Ab-007; " + strings.Split(strings.Split(user, "Independent question: ")[1], "\n")[0]
						finish = "stop"
					}
				} else {
					switch parent.Add(1) {
					case 1:
						if parallel == 0 {
							for i, question := range questions {
								args, _ := json.Marshal(map[string]any{"description": question, "prompt": "Inspect shared source\nIndependent question: " + question, "background": false})
								msg.ToolCalls = append(msg.ToolCalls, testCall(fmt.Sprint(i+1), "subagent", string(args)))
							}
						} else {
							args, _ := json.Marshal(map[string]any{"description": "Investigate three aspects", "prompt": "Inspect shared source", "investigations": questions, "parallelism": parallel})
							msg.ToolCalls = []ToolCall{testCall("group", "subagent", string(args))}
						}
					case 2:
						if parallel == 0 {
							count, tokens := 0, 0
							for _, h := range q.Messages {
								if h.Role != "tool" {
									continue
								}
								count++
								tokens += estimateText(h.Content)
								var j BackgroundJob
								if e := json.NewDecoder(strings.NewReader(h.Content)).Decode(&j); e != nil || j.Status != "finished" || !strings.Contains(j.Output, "00Ab-007") {
									t.Error("legacy result", e, h.Content)
								}
							}
							if count != 3 {
								t.Error(count)
							}
							t.Logf("separate reports: %d estimated tokens, %d tools; %d child turns", tokens, count, child.Load())
						} else {
							var job BackgroundJob
							if e := json.NewDecoder(strings.NewReader(last.Content)).Decode(&job); e != nil {
								t.Error("job response", e, last.Content)
							}
							var report investigationReport
							if e := json.Unmarshal([]byte(job.Output), &report); e != nil {
								t.Error(e, job.Output)
							}
							if job.Status != "finished" || report.UniquePages != 1 || report.PageParses != 1 || report.CacheHits != 2 || report.ProjectedPages != expectedProjections || len(report.Evidence) != 1 || len(report.Evidence[0].Branches) != 3 || len(report.Findings) != 3 {
								t.Error("bad aggregation", job.Output)
							}
							for i, v := range report.Findings {
								want := 2
								if reuse && i >= parallel {
									want = 1
								}
								if v.Status != "finished" || v.Usage.Turns != want || v.Usage.UsageTurns != want {
									t.Error(v)
								}
							}
							if !strings.Contains(job.Output, "00Ab-007") {
								t.Error("missing ID")
							}
							t.Logf("parent group report: %d estimated tokens, %d parses, %d hits; %d child turns", estimateText(last.Content), report.PageParses, report.CacheHits, child.Load())
						}
						msg.ToolCalls = []ToolCall{testCall("write", "write_file", `{"path":"result.txt","content":"00Ab-007"}`)}
					case 3:
						msg.Content = "Done"
						finish = "stop"
					default:
						t.Error("extra parent round")
						msg.Content = "stop"
						finish = "stop"
					}
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 10}})
			}))
			defer server.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := workflowSession(t, c)
			basicWrite(t, s.Location.Directory, "shared.txt", "ID=00Ab-007\n")
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "fake", "baseURL": server.URL + "/v1", "model": "fake", "context": 65536}, 200), &m)
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "Inspect source and write result.txt"}, 200)
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
			data, e := os.ReadFile(filepath.Join(s.Location.Directory, "result.txt"))
			if e != nil || string(data) != "00Ab-007" || parent.Load() != 3 || child.Load() != int32(expectedChild) {
				t.Fatal(string(data), e, parent.Load(), child.Load())
			}
			t.Logf("comparison: parent=%d child=%d cumulative input estimate=%d", parent.Load(), child.Load(), input.Load())
			data, e = os.ReadFile(filepath.Join(s.Location.Directory, "shared.txt"))
			if e != nil || string(data) != "ID=00Ab-007\n" {
				t.Fatal(string(data), e)
			}
		})
	}
}

func Test136ProjectionFreshness(t *testing.T) {
	root := t.TempDir()
	basicWrite(t, root, "shared.txt", "FIRST\n")
	store := newInvestigationStore(3)
	ctx := context.Background()
	if _, e := store.read(ctx, 0, root, filepath.Join(root, "shared.txt"), 0, 0); e != nil {
		t.Fatal(e)
	}
	c := &Core{}
	snap, e := toolengine.NewSnapshot(studioRegistry().Definitions(toolengine.Selection{Child: true}))
	if e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"othershared.txt", "shared.txt.bak", "foo/shared.txt", "No path here"} {
		if p, n := c.projectInvestigationRead(ctx, "", root, q, store, 1, 1, &snap); n != 0 || p != "" {
			t.Fatal(q, p)
		}
	}
	if p, n := c.projectInvestigationRead(ctx, "", root, "Inspect shared.txt", store, 1, 0, &snap); n != 0 || p != "" {
		t.Fatal("same wave reused", p)
	}
	basicWrite(t, root, "shared.txt", "THIRD\n")
	if p, n := c.projectInvestigationRead(ctx, "", root, "Inspect shared.txt", store, 1, 1, &snap); n != 0 || p != "" {
		t.Fatal("stale reuse", p)
	}
	// Previously observed partial file must never be automatically projected.
	basicWrite(t, root, "partial.txt", "one\ntwo\n")
	if _, e := store.read(ctx, 0, root, filepath.Join(root, "partial.txt"), 1, 1); e != nil {
		t.Fatal(e)
	}
	if p, n := c.projectInvestigationRead(ctx, "", root, "Inspect partial.txt", store, 2, 2, &snap); n != 0 || p != "" {
		t.Fatal("partial page", p)
	}
}
func Test136GlobalChildSlots(t *testing.T) {
	c := &Core{}
	a, e := c.acquireChildModel(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer a()
	b, e := c.acquireChildModel(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer b()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if release, e := c.acquireChildModel(ctx); !errors.Is(e, context.DeadlineExceeded) || release != nil {
		t.Fatal("third child did not wait", e)
	}
}
