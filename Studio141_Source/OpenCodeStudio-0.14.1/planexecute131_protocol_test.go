package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/planexecute"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Exercise the real protocol adapters, including Responses SSE completion.
func TestPlanExecute131NativeProtocols(t *testing.T) {
	for _, strategy := range []string{"planned", "auto"} {
		for _, proto := range []string{protocolResponses, protocolMessages} {
			t.Run(strategy+"/"+proto, func(t *testing.T) {
				var calls atomic.Int32
				var bad atomic.Int32
				phases := []string{"PLANNING", "EXECUTING", "REPLANNING", "FINAL"}
				pending := `{"todos":[{"content":"write result","status":"pending"}]}`
				complete := `{"todos":[{"content":"write result","status":"completed"}]}`
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, e := io.ReadAll(r.Body)
					if e != nil {
						http.Error(w, "read", 400)
						return
					}
					var q struct{ Tools []map[string]any }
					if json.Unmarshal(raw, &q) != nil {
						http.Error(w, "json", 400)
						return
					}
					n := int(calls.Add(1))
					if n > 4 {
						bad.Add(1)
						http.Error(w, "too many", 400)
						return
					}
					if !strings.Contains(string(raw), "PlanExecute phase "+phases[n-1]+":") {
						bad.Add(1)
					}
					if n == 1 || n == 3 {
						if len(q.Tools) != 1 || q.Tools[0]["name"] != "todowrite" {
							bad.Add(1)
						}
					} else if len(q.Tools) < 2 {
						bad.Add(1)
					}
					var toolCalls []ToolCall
					todo := func(a string) ToolCall { return testCall(fmt.Sprint("todo-", n), "todowrite", a) }
					switch n {
					case 1:
						toolCalls = []ToolCall{todo(pending)}
					case 2:
						toolCalls = []ToolCall{testCall("write-2", "write_file", `{"path":"result.txt","content":"OK"}`), todo(complete)}
					case 3:
						toolCalls = []ToolCall{todo(complete)}
					}
					if n == 3 && !strings.Contains(string(raw), "write-2") {
						bad.Add(1)
					}
					if proto == protocolResponses {
						if r.URL.Path != "/v1/responses" {
							bad.Add(1)
						}
						var items []any
						for _, c := range toolCalls {
							items = append(items, map[string]any{"type": "function_call", "call_id": c.ID, "name": c.Function.Name, "arguments": c.Function.Arguments, "status": "completed"})
						}
						if len(items) == 0 {
							items = append(items, map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "done"}}})
						}
						w.Header().Set("Content-Type", "text/event-stream")
						b, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed", "output": items, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10}}})
						fmt.Fprintf(w, "data: %s\n\n", b)
					} else {
						if r.URL.Path != "/v1/messages" {
							bad.Add(1)
						}
						var items []any
						stop := "tool_use"
						for _, c := range toolCalls {
							items = append(items, map[string]any{"type": "tool_use", "id": c.ID, "name": c.Function.Name, "input": json.RawMessage(c.Function.Arguments)})
						}
						if len(items) == 0 {
							items = append(items, map[string]any{"type": "text", "text": "done"})
							stop = "end_turn"
						}
						w.Header().Set("Content-Type", "application/json")
						json.NewEncoder(w).Encode(map[string]any{"stop_reason": stop, "content": items, "usage": map[string]int{"input_tokens": 100, "output_tokens": 10}})
					}
				}))
				defer srv.Close()
				c, e := NewCore(t.TempDir())
				if e != nil {
					t.Fatal(e)
				}
				defer c.Close()
				var m Model
				json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "native-plan", "baseURL": srv.URL, "model": "test", "context": 65536, "protocol": proto, "stream": proto == protocolResponses}, 200), &m)
				s := workflowSession(t, c)
				base := "/api/session/" + s.ID
				request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
				request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
				request(t, c, "POST", base+"/runtime", map[string]any{"mode": strategy, "maxRounds": 8}, 200)
				request(t, c, "POST", base+"/prompt", map[string]string{"text": "TASK_CONTRACT_V1\n{\"checks\":[{\"kind\":\"file_equals\",\"path\":\"result.txt\",\"content\":\"OK\"}]}\nEND_TASK_CONTRACT\nPlan and execute creation of result.txt"}, 200)
				runFinished(t, c, s.ID)
				c.mu.Lock()
				state := c.sessions[s.ID].LastState
				p := c.sessions[s.ID].Task.Plan.Clone()
				route := c.sessions[s.ID].Task.RouteMode
				c.mu.Unlock()
				b, err := os.ReadFile(filepath.Join(s.Location.Directory, "result.txt"))
				if strategy == "auto" && route != "planned" {
					t.Fatal("unexpected auto route", route)
				}
				if err != nil || string(b) != "OK" || state != "succeeded" || p == nil || p.Phase != planexecute.Final || calls.Load() != 4 || bad.Load() != 0 {
					t.Fatalf("native protocol %s state=%s plan=%+v calls=%d projection_errors=%d output=%q err=%v", proto, state, p, calls.Load(), bad.Load(), b, err)
				}
				t.Logf("PLAN131_WIRE protocol=%s requests=%d projection_errors=%d artifact_pass=true", proto, calls.Load(), bad.Load())
			})
		}
	}
}
