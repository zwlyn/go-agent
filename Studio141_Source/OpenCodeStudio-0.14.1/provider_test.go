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

func TestProviderNormalize(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"https://example.test:7990/", "https://example.test:7990/v1"},
		{"https://example.test:7990/v1/", "https://example.test:7990/v1"},
		{"https://example.test:7990/v1/responses", "https://example.test:7990/v1"},
		{"https://example.test/gateway/v1/chat/completions", "https://example.test/gateway/v1"},
	} {
		if got := normalizedBase(tc.input); got != tc.want {
			t.Errorf("%s: %s != %s", tc.input, got, tc.want)
		}
	}
}

func TestProbeResponsesAndModelDiscovery(t *testing.T) {
	t.Setenv("STUDIO_TEST_STRATA_KEY", "test-secret")
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer test-secret" {
			t.Error("missing auth")
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"qwen-test"}]}`)
		case "/v1/responses":
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			raw, _ := json.Marshal(req)
			if req["model"] != "qwen-test" || req["store"] != false || req["tools"] != nil || req["messages"] != nil || !strings.Contains(string(raw), "Reply with OK only.") {
				t.Errorf("invalid probe: %s", raw)
			}
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	cfg := map[string]any{"baseURL": srv.URL + "/", "model": "qwen-test", "protocol": "responses", "keyEnv": "STUDIO_TEST_STRATA_KEY"}
	var out map[string]any
	json.Unmarshal(request(t, c, "POST", "/api/config/models/discover", cfg, 200), &out)
	if out["endpoint"] != srv.URL+"/v1/models" {
		t.Fatal(out)
	}
	json.Unmarshal(request(t, c, "POST", "/api/config/models/test", cfg, 200), &out)
	if out["endpoint"] != srv.URL+"/v1/responses" || out["reply"] != "OK" {
		t.Fatal(out)
	}
	if calls.Load() != 2 || len(c.models) != 0 {
		t.Fatal("probe should not save config")
	}
}

func TestProvider404AndMissingKey(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(404)
		fmt.Fprint(w, "<html>nginx</html>")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	t.Setenv("STUDIO_MISSING_KEY", "")
	cfg := map[string]any{"baseURL": srv.URL, "model": "test", "protocol": "responses", "keyEnv": "STUDIO_MISSING_KEY"}
	probe := func() string {
		b, _ := json.Marshal(cfg)
		w := httptest.NewRecorder()
		c.route(w, httptest.NewRequest("POST", "/api/config/models/test", strings.NewReader(string(b))))
		if w.Code != 400 {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	if s := probe(); !strings.Contains(s, "缺少 API Key") || calls.Load() != 0 {
		t.Fatal(s)
	}
	cfg["apiKey"] = "test-secret"
	if s := probe(); !strings.Contains(s, "HTTP 404") || !strings.Contains(s, "/v1/responses") || strings.Contains(s, "<html>") || strings.Contains(s, "test-secret") {
		t.Fatal(s)
	}
}

func TestResponsesNonStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"你好"}]}],"usage":{"input_tokens":12,"output_tokens":3}}`)
	}))
	defer srv.Close()
	m := Model{BaseURL: srv.URL, Model: "test", Protocol: protocolResponses}
	msg, u, e := completion(context.Background(), m, "", []ChatMessage{{Role: "user", Content: "你好"}}, func(string) {})
	if e != nil || msg.Content != "你好" || u.Prompt != 12 {
		t.Fatalf("%+v %+v %v", msg, u, e)
	}
}

func TestResponsesToolLoop(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer key-test" {
			t.Error("unexpected route/auth")
			w.WriteHeader(404)
			return
		}
		var req struct {
			Input  []map[string]any `json:"input"`
			Tools  []map[string]any `json:"tools"`
			Stream bool             `json:"stream"`
			Store  bool             `json:"store"`
		}
		if e := json.NewDecoder(r.Body).Decode(&req); e != nil || !req.Stream || req.Store || !hasExpectedResponseTools(req.Tools, runtimeTools(modeAsk, false, 8192)) {
			t.Errorf("bad request: %+v %v", req, e)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(d any) { b, _ := json.Marshal(d); fmt.Fprintf(w, "data: %s\n\n", b); w.(http.Flusher).Flush() }
		var items []any
		switch count.Add(1) {
		case 1:
			items = []any{map[string]any{"type": "function_call", "id": "fc_test", "call_id": "call_test", "name": "write_file", "arguments": `{"path":"response.txt","content":"Go Responses"}`, "status": "completed"}}
		case 2:
			found := false
			for _, item := range req.Input {
				if item["type"] == "function_call_output" && item["call_id"] == "call_test" && strings.Contains(fmt.Sprint(item["output"]), "已写入") {
					found = true
				}
			}
			if !found {
				t.Errorf("no actual tool result: %+v", req.Input)
			}
			emit(map[string]any{"type": "response.output_text.delta", "delta": "完成"})
			items = []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "完成"}}}}
		default:
			t.Error("unexpected round")
		}
		emit(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": items, "usage": map[string]int{"input_tokens": 100, "output_tokens": 5}}})
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	// Full-catalog compatibility is intentional in this protocol-shape test.
	off := false
	c.preferences.AdaptiveTools = &off
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test", "protocol": "responses", "stream": true, "apiKey": "key-test", "context": 8192}, 200), &m)
	var s Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "Responses"}, 200), &s)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "write response file"}, 200)
	var permission string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for id := range c.pendingPermissions() {
			permission = id
			return true
		}
		return false
	})
	target := filepath.Join(s.Location.Directory, "response.txt")
	if _, e := os.Stat(target); !os.IsNotExist(e) {
		t.Fatal("write before approval")
	}
	// Use actual permission API (same route as UI).
	request(t, c, "POST", base+"/permission/"+permission+"/reply", map[string]string{"decision": "once"}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	b, e := os.ReadFile(target)
	if e != nil || string(b) != "Go Responses" || count.Load() != 2 {
		t.Fatalf("%s %v count=%d", b, e, count.Load())
	}
}

func TestIncompleteResponsesDoesNotExecute(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","call_id":"x","name":"write_file","arguments":"{}"}}`+"\n\n")
	}))
	defer srv.Close()
	m := Model{BaseURL: srv.URL, Model: "test", Protocol: protocolResponses, Stream: true}
	msg, _, e := completion(context.Background(), m, "", []ChatMessage{{Role: "user", Content: "test"}}, func(string) {})
	if e == nil || len(msg.ToolCalls) != 0 {
		t.Fatalf("incomplete tool was accepted: %+v %v", msg, e)
	}
}

func hasExpectedResponseTools(got []map[string]any, want []map[string]any) bool {
	names := map[string]bool{}
	for _, t := range got {
		name, ok := t["name"].(string)
		if !ok || names[name] {
			return false
		}
		names[name] = true
	}
	for _, t := range want {
		name := t["function"].(map[string]any)["name"].(string)
		if !names[name] {
			return false
		}
		delete(names, name)
	}
	return len(names) == 0
}
