//go:build linux

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInteractivePTYRealSession(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var s, other Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "Terminal"}, 200), &s)
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "Other"}, 200), &other)
	base := "/api/terminal/" + s.ID + "/"
	request(t, c, "POST", base+"start", map[string]any{"shell": "shell", "cols": 80, "rows": 24}, 400)
	var info terminalInfo
	json.Unmarshal(request(t, c, "POST", base+"start", map[string]any{"shell": "shell", "cols": 80, "rows": 24, "confirm": true}, 200), &info)
	route := base + info.ID + "/"
	request(t, c, "POST", "/api/terminal/"+other.ID+"/"+info.ID+"/input", map[string]string{"data": "echo bad\r"}, 404)
	request(t, c, "POST", route+"resize", map[string]int{"cols": 100, "rows": 33}, 200)
	request(t, c, "POST", route+"input", map[string]string{"data": "test -t 0 && test -t 1 && printf '\\120\\124\\131_OK\\n'; stty size; pwd; printf 'ready>' ; read value; printf 'GOT_%s\\n' \"$value\"; printf 'terminal data' > test-pty.txt; exit 7\r"}, 200)
	c.mu.Lock()
	term := c.terminals[info.ID]
	c.mu.Unlock()
	snapshot := func() string { term.mu.Lock(); defer term.mu.Unlock(); return string(term.output) }
	waitFor(t, func() bool { return strings.Contains(snapshot(), "33 100") && strings.Contains(snapshot(), "PTY_OK") })
	request(t, c, "POST", route+"input", map[string]string{"data": "中文交互\r"}, 200)
	waitFor(t, func() bool { return !term.info().Running })
	if term.info().Exit != 7 || !strings.Contains(snapshot(), "GOT_中文交互") || !strings.Contains(snapshot(), s.Location.Directory) {
		t.Fatalf("bad output %q; %+v", snapshot(), term.info())
	}
	if b, e := os.ReadFile(filepath.Join(s.Location.Directory, "test-pty.txt")); e != nil || string(b) != "terminal data" {
		t.Fatalf("actual cwd write: %s %v", b, e)
	}
	request(t, c, "POST", route+"forget", map[string]any{}, 200)
}
func TestInteractivePTYStop(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var s Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "Stop"}, 200), &s)
	c.mu.Lock()
	p, e := c.startTerminal(&s, "shell", 80, 24)
	c.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	p.send("sleep 300\r")
	time.Sleep(100 * time.Millisecond)
	p.stop()
	waitFor(t, func() bool { return !p.info().Running })
}

func TestAgentPTYApprovalAndIsolation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	var s, other Session
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "AgentPTY"}, 200), &s)
	json.Unmarshal(request(t, c, "POST", "/api/session", map[string]string{"title": "OtherPTY"}, 200), &other)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	invoke := func(owner Session, name string, args any) string {
		b, _ := json.Marshal(args)
		out, _ := c.execute(ctx, owner.ID, owner.Location.Directory, ToolCall{ID: uid(), Type: "function", Function: FunctionCall{Name: name, Arguments: string(b)}})
		return out
	}
	approved := func(name string, args any, allow bool) string {
		ch := make(chan string, 1)
		go func() { ch <- invoke(s, name, args) }()
		var p *Permission
		waitFor(t, func() bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			for _, v := range c.pendingPermissions() {
				if v.Action == name {
					p = v
					return true
				}
			}
			return false
		})
		resolveTestPermission(c, p, allow)
		select {
		case out := <-ch:
			return out
		case <-time.After(8 * time.Second):
			t.Fatal("tool result timeout")
		}
		return ""
	}
	c.mu.Lock()
	manual, e := c.startTerminal(&s, "shell", 80, 24)
	c.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	if out := invoke(s, "write_stdin", map[string]any{"terminal_id": manual.ID}); !strings.Contains(out, "无权访问") {
		t.Fatal(out)
	}
	out := approved("terminal_exec", map[string]any{"command": "printf 'PROMPT>'; read value; printf 'GOT_%s\\n' \"$value\"; exit 5", "yield_ms": 100}, false)
	if !strings.Contains(out, "用户拒绝") {
		t.Fatal(out)
	}
	c.mu.Lock()
	n := len(c.terminals)
	c.mu.Unlock()
	if n != 1 {
		t.Fatal("denied command started")
	}
	out = approved("terminal_exec", map[string]any{"command": "printf 'PROMPT>'; read value; printf 'GOT_%s\\n' \"$value\"; exit 5", "yield_ms": 100}, true)
	var result struct {
		TerminalID string `json:"terminal_id"`
		Next       int64  `json:"next_offset"`
		Output     string
		Info       terminalInfo
	}
	if e := json.Unmarshal([]byte(out), &result); e != nil || !result.Info.Agent || !strings.Contains(result.Output, "PROMPT>") {
		t.Fatalf("start result %s: %v", out, e)
	}
	id := result.TerminalID
	offset := result.Next
	if out := invoke(other, "write_stdin", map[string]any{"terminal_id": id}); !strings.Contains(out, "无权访问") {
		t.Fatal(out)
	}
	request(t, c, "POST", "/api/terminal/"+s.ID+"/"+id+"/input", map[string]string{"data": "manual input"}, 403)
	out = approved("write_stdin", map[string]any{"terminal_id": id, "chars": "denied\r", "offset": offset}, false)
	if !strings.Contains(out, "用户拒绝") {
		t.Fatal(out)
	}
	out = approved("write_stdin", map[string]any{"terminal_id": id, "chars": "agent中文\r", "offset": offset, "yield_ms": 1000}, true)
	if e := json.Unmarshal([]byte(out), &result); e != nil || result.Info.Running || result.Info.Exit != 5 || !strings.Contains(result.Output, "GOT_agent中文") || strings.Contains(result.Output, "denied") {
		t.Fatalf("stdin result %s: %v", out, e)
	}
	out = approved("terminal_exec", map[string]any{"command": "sleep 300", "yield_ms": 50}, true)
	if e := json.Unmarshal([]byte(out), &result); e != nil {
		t.Fatal(out)
	}
	c.mu.Lock()
	child := c.terminals[result.TerminalID]
	c.mu.Unlock()
	cancel()
	waitFor(t, func() bool { return !child.info().Running })
	if !manual.info().Running {
		t.Fatal("manual terminal killed by agent cancellation")
	}
	manual.stop()
}

func TestFullAccessAgentPTY116(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	call := func(name string, args any) string {
		b, _ := json.Marshal(args)
		v, _ := c.execute(ctx, s.ID, s.Location.Directory, testCall(uid(), name, string(b)))
		return v
	}
	out := call("terminal_exec", map[string]any{"command": "printf 'READY>'; read value; printf 'GOT_%s\\n' \"$value\"; exit 0", "yield_ms": 300})
	var r struct {
		ID     string `json:"terminal_id"`
		Next   int64  `json:"next_offset"`
		Output string
		Info   terminalInfo
	}
	if e := json.Unmarshal([]byte(out), &r); e != nil || !strings.Contains(r.Output, "READY>") {
		t.Fatal(out, e)
	}
	out = call("write_stdin", map[string]any{"terminal_id": r.ID, "chars": "fullaccess\r", "offset": r.Next, "yield_ms": 1000})
	if e := json.Unmarshal([]byte(out), &r); e != nil || !strings.Contains(r.Output, "GOT_fullaccess") || r.Info.Running || r.Info.Exit != 0 || len(c.permissions.List(s.ID)) != 0 {
		t.Fatal(out, e)
	}
}
