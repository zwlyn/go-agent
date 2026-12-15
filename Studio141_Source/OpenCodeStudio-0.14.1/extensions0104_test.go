package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/storage"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A real stdio MCP subprocess using the Go test executable itself. No external runtimes.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("STUDIO_MCP_HELPER") != "1" {
		return
	}
	scan := bufio.NewScanner(os.Stdin)
	n := 0
	for scan.Scan() {
		var q struct {
			ID     json.RawMessage
			Method string
			Params map[string]any
		}
		if json.Unmarshal(scan.Bytes(), &q) != nil {
			os.Exit(2)
		}
		if len(q.ID) == 0 {
			continue
		}
		var result any
		switch q.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fixture", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{fixtureMCPTool()}}
		case "tools/call":
			n++
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": fmt.Sprintf("stateful-%d", n)}}}
		default:
			os.Exit(3)
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
		fmt.Println(string(b))
	}
	os.Exit(0)
}
func fixtureMCPTool() map[string]any {
	return map[string]any{"name": "echo", "description": "echo approved text", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]string{"type": "string"}}, "required": []string{"text"}, "additionalProperties": false}}
}
func TestMCPStdioPersistentProcessAndCatalog(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	m, e := newMCP(ctx, "stdio", MCPConfig{Type: "local", Command: []string{exe, "-test.run=^TestMCPHelperProcess$"}, Environment: map[string]string{"STUDIO_MCP_HELPER": "1"}}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.close()
	if len(m.tools) != 1 {
		t.Fatal(m.tools)
	}
	for i := 1; i <= 2; i++ {
		raw, e := m.rpc(ctx, "tools/call", map[string]any{"name": "echo", "arguments": map[string]any{"text": "a"}}, false)
		if e != nil || !strings.Contains(string(raw), fmt.Sprintf("stateful-%d", i)) {
			t.Fatal(string(raw), e)
		}
	}
	m.close()
	select {
	case <-m.done:
	case <-time.After(time.Second):
		t.Fatal("stdio process not reaped")
	}
}
func TestMCPHTTPDiscoveryApprovalAndPairedResults(t *testing.T) {
	var calls atomic.Int32
	var starts atomic.Int32
	t.Setenv("MCP_TEST_TOKEN", "fixture-secret")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			t.Error("auth header")
			w.WriteHeader(401)
			return
		}
		var q struct {
			ID     json.RawMessage
			Method string
			Params map[string]any
		}
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			t.Error(e)
			return
		}
		if q.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") != "abc" || r.Header.Get("MCP-Protocol-Version") != "2025-06-18") {
			t.Error("missing negotiated session headers")
		}
		var result any
		switch q.Method {
		case "initialize":
			starts.Add(1)
			w.Header().Set("Mcp-Session-Id", "abc")
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			if q.Params["cursor"] == nil {
				result = map[string]any{"tools": []any{}, "nextCursor": "next"}
			} else {
				result = map[string]any{"tools": []any{fixtureMCPTool()}}
			}
		case "tools/call":
			calls.Add(1)
			args, _ := q.Params["arguments"].(map[string]any)
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": "actual:" + fmt.Sprint(args["text"])}}}
		default:
			t.Error(q.Method)
			w.WriteHeader(400)
			return
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
		if q.Method == "tools/call" {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.Write(b)
		}
	}))
	defer server.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	request(t, c, "POST", "/api/mcp", map[string]MCPConfig{"test": {Type: "remote", URL: server.URL, Headers: map[string]string{"Authorization": "Bearer ${MCP_TEST_TOKEN}"}}}, 200)
	request(t, c, "POST", "/api/mcp/test/connect", map[string]any{}, 200)
	if starts.Load() != 1 {
		t.Fatal("handshake")
	}
	defs := c.mcpDefinitions(modeAsk, 65536)
	name := mcpToolName("test", "echo")
	if len(defs) != 3 || len(c.mcpDefinitions(modeRead, 65536)) != 0 || len(c.mcpDefinitions(modeAsk, 4096)) != 0 {
		t.Fatal(defs)
	}
	done := make(chan string, 1)
	run := func(args string) {
		out, _, _ := c.executeRecorded(context.Background(), s.ID, s.Location.Directory, testCall("call", name, args), defs, uid())
		done <- out
	}
	go run(`{"text":3}`)
	if x := <-done; !strings.HasPrefix(x, "ERROR:") {
		t.Fatal(x)
	}
	go run(`{"text":"denied"}`)
	basicApprove(t, c, s.ID, false)
	if x := <-done; !strings.HasPrefix(x, "用户拒绝") {
		t.Fatal(x)
	}
	if calls.Load() != 0 {
		t.Fatal("executed before approval")
	}
	go run(`{"text":"hello"}`)
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "actual:hello") {
		t.Fatal(x)
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	defs = c.mcpDefinitions(modeFull, 65536)
	for _, call := range []ToolCall{testCall("auto-direct", name, `{"text":"auto-direct"}`), testCall("auto-generic", "mcp_call", `{"server":"test","tool":"echo","arguments":{"text":"auto-generic"}}`)} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		x, _, _ := c.executeRecorded(ctx, s.ID, s.Location.Directory, call, defs, uid())
		cancel()
		if !strings.Contains(x, "actual:auto-") || len(c.permissions.List(s.ID)) != 0 {
			t.Fatal(x)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	request(t, c, "POST", "/api/mcp/test/disconnect", map[string]any{}, 200)
	if len(c.mcpDefinitions(modeAsk, 65536)) != 0 {
		t.Fatal("stale tools")
	}
	raw, _ := os.ReadFile(filepath.Join(c.root, "mcp.json"))
	if strings.Contains(string(raw), "fixture-secret") {
		t.Fatal("resolved secret persisted")
	}
}
func TestMCPProviderRoundTrip(t *testing.T) {
	var mcpCalls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID     json.RawMessage
			Method string
		}
		json.NewDecoder(r.Body).Decode(&q)
		if q.Method == "notifications/initialized" {
			w.WriteHeader(202)
			return
		}
		var result any
		switch q.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18"}
		case "tools/list":
			result = map[string]any{"tools": []any{fixtureMCPTool()}}
		case "tools/call":
			mcpCalls.Add(1)
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": "fixture actual result"}}}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": result})
	}))
	defer remote.Close()
	name := mcpToolName("test", "echo")
	var round atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		json.NewDecoder(r.Body).Decode(&q)
		b, _ := json.Marshal(q.Tools)
		if !strings.Contains(string(b), name) {
			t.Error("missing MCP registration")
		}
		msg := ChatMessage{Role: "assistant", Content: "done"}
		finish := "stop"
		if round.Add(1) == 1 {
			msg.Content = ""
			msg.ToolCalls = []ToolCall{testCall("mcp1", name, `{"text":"hello"}`)}
			finish = "tool_calls"
		} else {
			last := q.Messages[len(q.Messages)-1]
			if last.ToolCallID != "mcp1" || !strings.Contains(last.Content, "fixture actual result") {
				t.Error("missing result", last)
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
	}))
	defer model.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	request(t, c, "POST", "/api/mcp", map[string]MCPConfig{"test": {Type: "remote", URL: remote.URL}}, 200)
	request(t, c, "POST", "/api/mcp/test/connect", map[string]any{}, 200)
	s := workflowSession(t, c)
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "fake", "baseURL": model.URL + "/v1", "model": "fake", "context": 65536}, 200), &m)
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "call the MCP tool"}, 200)
	basicApprove(t, c, s.ID, true)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if round.Load() != 2 || mcpCalls.Load() != 1 {
		t.Fatal(round.Load(), mcpCalls.Load())
	}
}
func TestBackgroundShellRealOutputCancelAndRestore(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	other := workflowSession(t, c)
	c.mu.Lock()
	c.sessions[s.ID].PermissionMode = modeFull
	c.mu.Unlock()
	command := "printf 'started\\n'; sleep 0.2; printf 'finished\\n'"
	long := "sleep 30"
	if runtime.GOOS == "windows" {
		command = "Write-Output started; Start-Sleep -Milliseconds 200; Write-Output finished"
		long = "Start-Sleep -Seconds 30"
	}
	run := func(command string, timeout int) string {
		x, _ := c.execute(context.Background(), s.ID, s.Location.Directory, testCall("shell", "shell", basicJSON(map[string]any{"command": command, "background": true, "timeout": timeout})))
		if !strings.Contains(x, "Background shell launched:") {
			t.Fatal(x)
		}
		return strings.Fields(x)[3][:32]
	}
	jid := run(command, 5000)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return testJob(c, s.ID, jid).Status == "finished" })
	c.mu.Lock()
	j := testJob(c, s.ID, jid)
	c.mu.Unlock()
	if j.ExitCode == nil || *j.ExitCode != 0 || !strings.Contains(j.Output, "finished") {
		t.Fatal(j)
	}
	b, e := os.ReadFile(filepath.Join(c.logDir(s.ID), j.LogID+".log"))
	if e != nil || !strings.Contains(string(b), "started") {
		t.Fatal(string(b), e)
	}
	request(t, c, "POST", "/api/session/"+other.ID+"/jobs/"+jid+"/cancel", map[string]any{}, 404)
	tail := request(t, c, "GET", "/api/session/"+s.ID+"/jobs/"+jid+"/output", nil, 200)
	if !strings.Contains(string(tail), "finished") {
		t.Fatal(string(tail))
	}
	request(t, c, "GET", "/api/session/"+other.ID+"/jobs/"+jid+"/output", nil, 404)
	jid2 := run(long, 30000)
	request(t, c, "POST", "/api/session/"+s.ID+"/jobs/"+jid2+"/cancel", map[string]any{}, 200)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return testJob(c, s.ID, jid2).Status == "cancelled" })
	jid3 := run(long, 150)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return testJob(c, s.ID, jid3).Status == "timed_out" })
	c.Close()
	restored, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if testJob(restored, s.ID, jid).Status != "finished" || testJob(restored, s.ID, jid2).Status != "cancelled" {
		t.Fatal("restore")
	}
}
func TestBackgroundSubagentIsolatedAndReadOnly(t *testing.T) {
	var round atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		json.NewDecoder(r.Body).Decode(&q)
		b, _ := json.Marshal(q.Tools)
		for _, n := range []string{"write_file", "run_command", "subagent", "mcp_call"} {
			if strings.Contains(string(b), `"name":"`+n+`"`) {
				t.Error("child exposed " + n)
			}
		}
		msg := ChatMessage{Role: "assistant"}
		finish := "tool_calls"
		switch (round.Add(1)-1)%2 + 1 {
		case 1:
			if strings.Contains(q.Messages[len(q.Messages)-1].Content, "PARENT PRIVATE HISTORY") {
				t.Error("history leaked")
			}
			msg.ToolCalls = []ToolCall{testCall("read1", "read_file", `{"path":"test.txt"}`), testCall("bad1", "write_file", `{"path":"bad.txt","content":"bad"}`)}
		case 2:
			var content string
			for _, h := range q.Messages {
				if h.Role == "tool" {
					content += h.Content
				}
			}
			if !strings.Contains(content, "actual workspace data") || !strings.Contains(content, "ERROR:") {
				t.Error("child results", content)
			}
			msg.Content = "read-only verified test.txt"
			finish = "stop"
		default:
			t.Error("unexpected child round")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
	}))
	defer server.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	basicWrite(t, s.Location.Directory, "test.txt", "actual workspace data\n")
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "fake", "baseURL": server.URL + "/v1", "model": "fake", "context": 65536}, 200), &m)
	request(t, c, "POST", "/api/session/"+s.ID+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	c.mu.Lock()
	c.sessions[s.ID].History = append(c.sessions[s.ID].History, ChatMessage{Role: "user", Content: "PARENT PRIVATE HISTORY"})
	c.mu.Unlock()
	done := make(chan string, 1)
	go func() {
		x, _ := c.execute(context.Background(), s.ID, s.Location.Directory, testCall("sub", "subagent", `{"description":"review test","prompt":"Read test.txt and explain","agent":"review"}`))
		done <- x
	}()
	basicApprove(t, c, s.ID, true)
	out := <-done
	if !strings.Contains(out, "Subagent launched:") {
		t.Fatal(out)
	}
	jid := strings.Fields(out)[2][:32]
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return testJob(c, s.ID, jid).Status != "running" })
	c.mu.Lock()
	j := testJob(c, s.ID, jid)
	c.mu.Unlock()
	if j.Status != "finished" || !strings.Contains(j.Output, "verified") || round.Load() != 2 {
		t.Fatal(j, round.Load())
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
		t.Fatal("child wrote file")
	}
	go func() {
		x, _ := c.execute(context.Background(), s.ID, s.Location.Directory, testCall("sync", "subagent", `{"description":"synchronous review","prompt":"Read test.txt","background":false}`))
		done <- x
	}()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "read-only verified test.txt") || !strings.Contains(x, `"status":"finished"`) {
		t.Fatal(x)
	}
	if round.Load() != 4 {
		t.Fatal(round.Load())
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	x, _ := c.execute(ctx, s.ID, s.Location.Directory, testCall("full-sub", "subagent", `{"description":"auto review","prompt":"Read test.txt","background":false}`))
	if !strings.Contains(x, "read-only verified test.txt") || round.Load() != 6 || len(c.permissions.List(s.ID)) != 0 {
		t.Fatal(x, round.Load())
	}
	if _, e := os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
		t.Fatal("full access child wrote file")
	}
}
func TestInterruptedBackgroundJobNeverReplayed(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	s := workflowSession(t, c)
	c.Close()
	jid := uid()
	if e := storage.WriteJSON(c.jobPath(jid), BackgroundJob{ID: jid, Owner: s.ID, Kind: "shell", Status: "running", Description: "not replayed"}); e != nil {
		t.Fatal(e)
	}
	next, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if testJob(next, s.ID, jid).Status != "interrupted" {
		t.Fatal(testJob(next, s.ID, jid))
	}
}

func testJob(c *Core, owner, id string) BackgroundJob { j, _, _ := c.jobs.Get(owner, id); return j }
