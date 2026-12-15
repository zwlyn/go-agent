package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func Test121BridgeFixtureGuard(t *testing.T) {
	q := benchRequest{Tools: runtimeTools(modeFull, false, 30000, true)}
	for _, tc := range []struct {
		name, args string
		valid      bool
	}{
		{"read_file", `{"path":"pricing.go"}`, true}, {"read_file", `{"path":"../outside"}`, false},
		{"write_file", `{"path":"pricing.go","content":"package pricing"}`, true}, {"write_file", `{"path":"pricing_test.go","content":"changed"}`, false},
		{"run_command", `{"program":"go","args":["test","./..."]}`, true}, {"run_command", `{"program":"go","args":["test","./..."],"workdir":".."}`, false},
		{"run_command", `{"program":"go","args":["run","."]}`, false}, {"shell", `{"command":"echo x"}`, false},
		{"list_files", `{"path":"."}`, true}, {"list_files", `{"path":"/"}`, false}, {"read_file", `null`, false},
	} {
		t.Run(tc.name+tc.args, func(t *testing.T) {
			m := ChatMessage{Role: "assistant", ToolCalls: []ToolCall{testCall("x", tc.name, tc.args)}}
			if got := benchValidate(m, q) == nil; got != tc.valid {
				t.Fatalf("allowed=%v wanted=%v", got, tc.valid)
			}
		})
	}
	m := ChatMessage{Role: "assistant", ToolCalls: []ToolCall{testCall("x", "read_file", `{"path":"pricing.go"}`), testCall("x", "read_file", `{"path":"go.mod"}`)}}
	if benchValidate(m, q) == nil {
		t.Fatal("duplicate ID accepted")
	}
}
func Test121BridgeExchange(t *testing.T) {
	b := &benchBridge{dir: t.TempDir(), key: "test-local"}
	q := benchRequest{Messages: []ChatMessage{{Role: "user", Content: "fixture"}}, Tools: runtimeTools(modeFull, false, 30000, true)}
	raw, _ := json.Marshal(q)
	send := func(key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+key)
		b.ServeHTTP(w, r)
		return w
	}
	if w := send("wrong"); w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	for n, m := range []ChatMessage{{Role: "assistant", ToolCalls: []ToolCall{testCall("a", "read_file", `{"path":"pricing.go"}`)}}, {Role: "assistant", ToolCalls: []ToolCall{testCall("b", "write_file", `{"path":"go.mod","content":"bad"}`)}}} {
		prefix := filepath.Join(b.dir, []string{"001", "002"}[n])
		v, _ := json.Marshal(m)
		if e := os.WriteFile(prefix+".response.json", v, 0600); e != nil {
			t.Fatal(e)
		}
		w := send(b.key)
		want := []int{200, 400}[n]
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		if _, e := os.Stat(prefix + ".request.json"); e != nil {
			t.Fatal(e)
		}
	}
	if b.count != 2 || len(b.samples) != 1 {
		t.Fatal(b.count, b.samples)
	}
}
