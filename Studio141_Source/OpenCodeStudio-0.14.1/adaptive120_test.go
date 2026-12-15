package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"opencode-studio/internal/toolengine"
)

func catalogNames120(tools []map[string]any) []string {
	out := []string{}
	for _, t := range tools {
		out = append(out, toolengine.Name(t))
	}
	return out
}
func has120(tools []map[string]any, name string) bool {
	for _, t := range tools {
		if toolengine.Name(t) == name {
			return true
		}
	}
	return false
}

func Test120CatalogActivationAndPermission(t *testing.T) {
	full := runtimeTools(modeFull, false, 65536, true)
	// Dynamic definitions stand in for a connected MCP server; the handler must
	// not execute at all before its definition is advertised in a later turn.
	full = append(full, toolDef("mcp_test_read", "External tool", map[string]any{}))
	calls := 0
	resolver := func(name string) (studioHandler, toolengine.Policy, bool) {
		if name != "mcp_test_read" {
			return nil, toolengine.Policy{}, false
		}
		return func(context.Context, toolScope, toolengine.Call) studioResult {
			calls++
			return successResult("actual external call")
		}, toolengine.Policy{}, true
	}
	a := newAdaptiveCatalog()
	initial, dynamic, hidden := a.project(full, resolver)
	if !has120(initial, "read_file") || !has120(initial, "shell") || !has120(initial, discoveryTool) || has120(initial, "webfetch") || has120(initial, "mcp_test_read") || hidden["mcp_test_read"] != "mcp" {
		t.Fatal(catalogNames120(initial), hidden)
	}
	snap, e := toolengine.NewSnapshot(initial)
	if e != nil {
		t.Fatal(e)
	}
	exec := func(snapshot *toolengine.Snapshot, resolve dynamicToolResolver, name, args, mode string) studioResult {
		return studioRegistry().Execute(context.Background(), toolScope{}, toolengine.Call{ID: "x", Name: name, Arguments: args}, mode, snapshot, resolve)
	}
	if r := exec(&snap, dynamic, "mcp_test_read", `{}`, modeFull); r.Status != toolengine.Failed || calls != 0 {
		t.Fatal(r, calls)
	}
	if r := exec(&snap, dynamic, discoveryTool, `{"group":"mcp"}`, modeFull); r.Status != toolengine.Finished {
		t.Fatal(r)
	}
	if r := exec(&snap, dynamic, "mcp_test_read", `{}`, modeFull); r.Status != toolengine.Failed || calls != 0 {
		t.Fatal("same-batch hidden call was executed", r, calls)
	}
	next, dynamic2, _ := a.project(full, resolver)
	if !reflect.DeepEqual(initial, next[:len(initial)]) || !has120(next, "mcp_test_read") {
		t.Fatal("catalog prefix changed on activation", catalogNames120(next))
	}
	snap2, e := toolengine.NewSnapshot(next)
	if e != nil {
		t.Fatal(e)
	}
	if r := exec(&snap2, dynamic2, "mcp_test_read", `{}`, modeRead); r.Status != toolengine.Failed || calls != 0 {
		t.Fatal("mode bypass", r, calls)
	}
	if r := exec(&snap2, dynamic2, "mcp_test_read", `{}`, modeFull); r.Status != toolengine.Finished || calls != 1 {
		t.Fatal(r, calls)
	}
	if r := exec(&snap2, dynamic2, discoveryTool, `{"group":"mcp"}`, modeFull); r.Status != toolengine.Failed {
		t.Fatal("repeated discovery should not report progress", r)
	}
	reduced, _, _ := a.project(runtimeTools(modeRead, false, 65536, false), nil)
	if has120(reduced, "mcp_test_read") || has120(reduced, "webfetch") || has120(reduced, "shell") {
		t.Fatal("live eligibility not applied", catalogNames120(reduced))
	}
	seeded := newAdaptiveCatalog()
	seeded.seed("打开浏览器访问 https://example.com 查询天气")
	visible, _, _ := seeded.project(full, resolver)
	if !has120(visible, "webfetch") || !has120(visible, "get_weather") {
		t.Fatal("web not preloaded")
	}
	disabled, _, _ := seeded.project(runtimeTools(modeFull, false, 65536, false), nil)
	if has120(disabled, "webfetch") || has120(disabled, "get_weather") {
		t.Fatal("network setting bypass")
	}
	t.Logf("catalog full=%d initial=%d after_mcp=%d", len(full), len(initial), len(next))
}

func Test120RuntimeStateBudgetAndHistory(t *testing.T) {
	raw := []ChatMessage{{Role: "user", Content: "Original objective"}, {Role: "assistant", ToolCalls: []ToolCall{testCall("a", "read_file", `{"path":"x"}`)}}, {Role: "tool", ToolCallID: "a", Content: strings.Repeat("large output\n", 5000)}}
	state := "Checklist: DO NOT LOSE THIS. " + strings.Repeat("state ", 100)
	view, b, e := prepareCacheFriendlyHistory(raw, "stable system", state, 4096, nil, 512)
	if e != nil {
		t.Fatal(e, b)
	}
	if b.Estimated+b.Reserve > 4096 || b.Estimated != estimateRequestWithTools(view, nil) || b.Shortened == 0 || view[len(view)-1].ToolCallID != "a" || !strings.Contains(view[len(view)-1].Content, state) || !strings.Contains(view[1].Content, "Original objective") {
		t.Fatal(b, view)
	}
	if strings.Contains(raw[2].Content, "Host Runtime state") || view[0].Content != "stable system" {
		t.Fatal("persisted transcript or system changed")
	}
	// Final assistant messages are not modified or attributed to the host.
	out, sys := cacheFriendlyView([]ChatMessage{{Role: "assistant", Content: "done"}}, "stable", state)
	if out[0].Content != "done" || !strings.Contains(sys, state) {
		t.Fatal(out, sys)
	}
}

func Test120CacheUsageProtocols(t *testing.T) {
	for _, tc := range []struct {
		wire string
		want int
	}{{`{"prompt_tokens":100,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":77}}`, 77}, {`{"prompt_tokens":100,"prompt_cache_hit_tokens":0}`, 0}, {`{"prompt_tokens":100}`, -1}, {`{"prompt_tokens":100,"prompt_cache_hit_tokens":110}`, -1}} {
		var u Usage
		if e := json.Unmarshal([]byte(tc.wire), &u); e != nil {
			t.Fatal(e)
		}
		got := -1
		if p := u.cachedInput(); p != nil {
			got = *p
		}
		if got != tc.want {
			t.Fatal(tc, got)
		}
	}
	var r responseResult
	_ = json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":100,"output_tokens":2,"input_tokens_details":{"cached_tokens":55}}}`), &r)
	_, u, e := parseResponse(r)
	if e != nil || u.cachedInput() == nil || *u.cachedInput() != 55 {
		t.Fatal(u, e)
	}
	var a anthropicResult
	_ = json.Unmarshal([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":90,"cache_creation_input_tokens":5}}`), &a)
	_, u, e = parseAnthropic(a)
	if e != nil || u.Prompt != 100 || u.cachedInput() == nil || *u.cachedInput() != 90 {
		t.Fatal(u, e)
	}
}

type sample120 struct {
	Messages []ChatMessage
	Tools    []map[string]any
}

func Test120AdaptiveCacheAB(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			var mu sync.Mutex
			var samples []sample120
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var q sample120
				if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				mu.Lock()
				samples = append(samples, q)
				n := len(samples)
				mu.Unlock()
				switch n {
				case 1:
					answer(w, "", testCall("todo1", "todowrite", `{"todos":[{"content":"implement and verify","status":"in_progress"}]}`), testCall("read1", "read_file", `{"path":"input.txt"}`))
				case 2:
					answer(w, "", testCall("write1", "write_file", `{"path":"done.txt","content":"actual change"}`), testCall("todo2", "todowrite", `{"todos":[{"content":"implement and verify","status":"completed"}]}`))
				case 3:
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": ChatMessage{Role: "assistant", Content: "done"}}}, "usage": map[string]any{"prompt_tokens": 1500, "completion_tokens": 10, "prompt_tokens_details": map[string]int{"cached_tokens": 1000}}})
				default:
					t.Error("unexpected model request", n)
					answer(w, "done")
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			c.preferences.AdaptiveTools = &enabled
			c.preferences.CacheFriendlyPrompt = &enabled
			s := runtimeSession(t, c, srv.URL)
			base := "/api/session/" + s.ID
			if e = os.WriteFile(filepath.Join(s.Location.Directory, "input.txt"), []byte("original data"), 0600); e != nil {
				t.Fatal(e)
			}
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "Implement the feature"}, 200)
			runFinished(t, c, s.ID)
			got := c.sessions[s.ID]
			data, e := os.ReadFile(filepath.Join(s.Location.Directory, "done.txt"))
			if e != nil || string(data) != "actual change" || got.LastState != "succeeded" {
				t.Fatal(got.LastState, string(data), e)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(samples) != 3 {
				t.Fatal(len(samples))
			}
			total, toolTokens, stableSystem, stableTools, prefixMessages := 0, 0, 0, 0, 0
			for i, sample := range samples {
				total += estimateRequestWithTools(sample.Messages, sample.Tools)
				b, _ := json.Marshal(sample.Tools)
				toolTokens += estimateText(string(b))
				if i > 0 {
					prev := samples[i-1]
					if prev.Messages[0].Content == sample.Messages[0].Content {
						stableSystem++
					}
					if reflect.DeepEqual(prev.Tools, sample.Tools) {
						stableTools++
					}
					for j := 0; j < min(len(prev.Messages), len(sample.Messages)); j++ {
						if !reflect.DeepEqual(prev.Messages[j], sample.Messages[j]) {
							break
						}
						prefixMessages++
					}
				}
			}
			t.Logf("enabled=%v requests=%d first_tools=%d total_tool_tokens_est=%d total_input_est=%d stable_system=%d/2 stable_catalog=%d/2 common_message_prefix_total=%d", enabled, len(samples), len(samples[0].Tools), toolTokens, total, stableSystem, stableTools, prefixMessages)
			if enabled && (stableSystem != 2 || stableTools != 2 || prefixMessages < 4 || !has120(samples[0].Tools, discoveryTool) || has120(samples[0].Tools, "webfetch")) {
				t.Fatal("prefix/catalog stability missing")
			}
			if !enabled && (!has120(samples[0].Tools, "webfetch") || stableSystem == 2) {
				t.Fatal("compatibility settings not applied")
			}
			for _, h := range got.History {
				if strings.Contains(h.Content, "[Host Runtime state;") {
					t.Fatal("host state persisted")
				}
			}
			if got.Budget.CachedInput == nil || *got.Budget.CachedInput != 1000 || got.Budget.MeasuredInput != 1500 {
				t.Fatal("cache statistics lost", got.Budget)
			}
		})
	}
}

// A small local Git operation demonstrates the model's direct-call fallback.
// No external network, permission bypass or hidden command is involved.
func Test120DirectHiddenCallRecovery(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("git unavailable")
	}
	var mu sync.Mutex
	var samples []sample120
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q sample120
		_ = json.NewDecoder(r.Body).Decode(&q)
		mu.Lock()
		samples = append(samples, q)
		n := len(samples)
		mu.Unlock()
		switch n {
		case 1:
			if has120(q.Tools, "opencode_worktree_list") {
				t.Error("group already advertised")
			}
			answer(w, "", testCall("hidden", "opencode_worktree_list", `{}`))
		case 2:
			if !has120(q.Tools, "opencode_worktree_list") || !strings.Contains(q.Messages[len(q.Messages)-1].Content, "no operation executed") {
				t.Error("hidden call recovery not presented")
			}
			answer(w, "", testCall("visible", "opencode_worktree_list", `{}`))
		case 3:
			if !strings.Contains(q.Messages[len(q.Messages)-1].Content, "worktree ") || strings.HasPrefix(q.Messages[len(q.Messages)-1].Content, "ERROR:") {
				t.Error("visible tool did not list the real Git worktree")
			}
			answer(w, "done")
		default:
			t.Error("unexpected request", n)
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
	if data, e := exec.Command("git", "-C", s.Location.Directory, "init", "-q").CombinedOutput(); e != nil {
		t.Fatalf("git init: %v %s", e, data)
	}
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "inspect project"}, 200)
	runFinished(t, c, s.ID)
	if c.sessions[s.ID].LastState != "succeeded" {
		t.Fatal(c.sessions[s.ID].LastState)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(samples) != 3 {
		t.Fatal(len(samples))
	}
}
