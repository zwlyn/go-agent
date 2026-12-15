package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/toolengine"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRepoMapSafety132(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, f := range []struct{ p, v string }{{"a.go", "package p\nfunc Visible(){}"}, {"node_modules/skip.go", "package p\nfunc Excluded(){}"}, {".git/hidden.go", "package p\nfunc Hidden(){}"}} {
		p := filepath.Join(root, f.p)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(f.v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	os.WriteFile(filepath.Join(outside, "external.go"), []byte("package p\nfunc Outside(){}"), 0600)
	_ = os.Symlink(outside, filepath.Join(root, "alias"))
	out, e := repoMap(context.Background(), root, ".", "Visible", 10)
	if e != nil || !strings.Contains(out, "a.go:2 Visible") || strings.Contains(out, "Outside") || strings.Contains(out, "Excluded") || strings.Contains(out, "Hidden") {
		t.Fatal(out, e)
	}
	if _, e := repoMap(context.Background(), root, "../", "Visible", 10); e == nil {
		t.Fatal("traversal accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := repoMap(ctx, root, ".", "Visible", 10); e == nil {
		t.Fatal("cancel ignored")
	}
	for _, defs := range [][]map[string]any{runtimeTools(modeFull, false, 65536), studioRegistry().Definitions(toolengine.Selection{CodeMap: true, Child: true, Mode: modeFull, Window: 65536}), studioRegistry().Definitions(toolengine.Selection{CodeMap: true, Mode: modeRead, Window: 4096})} {
		for _, d := range defs {
			if toolengine.Name(d) == "repo_map" {
				t.Fatal("map leaked into unselected tools")
			}
		}
	}
}

// Same deterministic policy, chooses a map if available, otherwise lexical
// search with a wider second search when the limited one misses the definition.
// Independent result oracle; not a claim about live model decision quality.
func TestRepoMap132Harness(t *testing.T) {
	for _, mode := range []string{"goal", "goal_targeted", "auto"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			var tokens atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q struct {
					Messages []ChatMessage
					Tools    []map[string]any
				}
				if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
					http.Error(w, "bad", 400)
					return
				}
				n := int(calls.Add(1))
				tokens.Add(int64(estimateRequestWithTools(q.Messages, q.Tools)))
				id := func(k string) string { return fmt.Sprintf("%s-%d", k, n) }
				latest, latestID := "", ""
				for i := len(q.Messages) - 1; i >= 0; i-- {
					if q.Messages[i].Role == "tool" {
						latest = q.Messages[i].Content
						latestID = q.Messages[i].ToolCallID
						break
					}
				}
				// When a real source read contains the marker, derive the artifact from it.
				if p := strings.Index(latest, `return "`); p >= 0 && strings.HasPrefix(latestID, "read-") {
					v := latest[p+len(`return "`):]
					if end := strings.Index(v, `"`); end >= 0 {
						args, _ := json.Marshal(map[string]string{"path": "result.txt", "content": v[:end] + "\n"})
						answer(w, "", testCall(id("write"), "write_file", string(args)))
						return
					}
				}
				if strings.Contains(latest, "Successfully") || strings.Contains(latest, "Wrote") || strings.Contains(latest, "写入") {
					answer(w, "", testCall(id("todo"), "todowrite", `{"todos":[{"content":"locate and extract","status":"completed"}]}`))
					return
				}
				if strings.Contains(latest, "Checklist updated: 1/1") {
					answer(w, "done")
					return
				}
				if strings.Contains(latest, "z_invoice.go:") {
					answer(w, "", testCall(id("read"), "read_file", `{"path":"z_invoice.go"}`))
					return
				}
				if n == 1 {
					for _, d := range q.Tools {
						if toolengine.Name(d) == "repo_map" {
							answer(w, "", testCall(id("map"), "repo_map", `{"query":"SettleInvoice","limit":8}`))
							return
						}
					}
					if mode == "goal_targeted" {
						answer(w, "", testCall(id("grep"), "grep_text", `{"query":"func SettleInvoice","limit":8}`))
						return
					}
					answer(w, "", testCall(id("grep"), "grep_text", `{"query":"SettleInvoice","limit":8}`))
					return
				}
				if n == 2 {
					answer(w, "", testCall(id("grep"), "grep_text", `{"query":"func SettleInvoice","limit":8}`))
					return
				}
				// Detect the actual preceding write from tool-call history; completion is
				// still independently checked by the contract and filesystem oracle.
				for i := len(q.Messages) - 1; i >= 0; i-- {
					for _, tc := range q.Messages[i].ToolCalls {
						if tc.Function.Name == "write_file" {
							answer(w, "", testCall(id("todo"), "todowrite", `{"todos":[{"content":"locate and extract","status":"completed"}]}`))
							return
						}
					}
				}
				answer(w, "unexpected policy state")
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			root := s.Location.Directory
			for i := 0; i < 180; i++ {
				p := filepath.Join(root, fmt.Sprintf("a%03d.go", i))
				if e := os.WriteFile(p, []byte(fmt.Sprintf("package p\nfunc Caller%d() { SettleInvoice() }\n", i)), 0600); e != nil {
					t.Fatal(e)
				}
			}
			const source = "package p\nfunc SettleInvoice() string {\n return \"00Ab-17\"\n}\n"
			if e := os.WriteFile(filepath.Join(root, "z_invoice.go"), []byte(source), 0600); e != nil {
				t.Fatal(e)
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			runtimeMode := mode
			if mode == "goal_targeted" {
				runtimeMode = "goal"
			}
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": runtimeMode, "maxRounds": 12}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n{\"checks\":[{\"kind\":\"file_equals\",\"path\":\"result.txt\",\"content\":\"00Ab-17\\n\"},{\"kind\":\"unchanged\",\"path\":\"z_invoice.go\"}]}\nEND_TASK_CONTRACT\nFind the SettleInvoice definition and extract its return value."}, 200)
			runFinished(t, c, s.ID)
			actual, e := os.ReadFile(filepath.Join(root, "result.txt"))
			original, _ := os.ReadFile(filepath.Join(root, "z_invoice.go"))
			state := c.sessions[s.ID]
			if e != nil || string(actual) != "00Ab-17\n" || string(original) != source || state.LastState != "succeeded" {
				t.Fatalf("state=%s artifact=%q error=%v calls=%d history=%+v", state.LastState, actual, e, calls.Load(), state.History)
			}
			expected := int32(6)
			if mode == "goal_targeted" {
				expected = 5
			}
			if mode == "auto" {
				expected = 5
				if state.Task.RouteMode != "goal" || state.Runtime.Mode != "auto" {
					t.Fatal(state.Task.RouteMode, state.Runtime.Mode)
				}
			}
			if calls.Load() != expected {
				t.Fatal("unexpected request count", calls.Load(), expected)
			}
			t.Logf("mode=%s calls=%d estimated_input=%d artifact=pass", mode, calls.Load(), tokens.Load())
		})
	}
}

func TestAuto132PermissionsAndContracts(t *testing.T) {
	var calls atomic.Int32
	var mapSeen atomic.Bool
	var unsafe atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Tools []map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&q)
		calls.Add(1)
		for _, d := range q.Tools {
			switch toolengine.Name(d) {
			case "repo_map":
				mapSeen.Store(true)
			case "write_file", "run_command":
				unsafe.Store(true)
			}
		}
		answer(w, "read only response")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/runtime", map[string]any{"mode": "auto", "maxRounds": 8}, 200)
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeRead}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "先规划再执行，读取代码"}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 1 || unsafe.Load() || !mapSeen.Load() || c.sessions[s.ID].Task.RouteMode != "normal" || c.sessions[s.ID].Task.Plan != nil {
		t.Fatal("route or permission violation")
	}
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n{\"checks\":[{\"kind\":\"file_equals\",\"path\":\"result.txt\",\"content\":\"OK\"}]}\nEND_TASK_CONTRACT\nCreate result.txt"}, 400)
	if calls.Load() != 1 {
		t.Fatal("contract should be rejected before model request")
	}
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	mapSeen.Store(false)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "你好"}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 2 || mapSeen.Load() || c.sessions[s.ID].Task.RouteMode != "normal" {
		t.Fatal("greeting route failed")
	}
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1 malformed"}, 400)
	if calls.Load() != 2 {
		t.Fatal("invalid contract sent to model")
	}
}
