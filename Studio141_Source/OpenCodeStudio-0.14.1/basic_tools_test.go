package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func basicJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func basicWrite(t *testing.T, root, name, data string) {
	t.Helper()
	p := filepath.Join(root, name)
	if e := os.MkdirAll(filepath.Dir(p), 0755); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
}
func basicRead(t *testing.T, root, name string) string {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(root, name))
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func basicApprove(t *testing.T, c *Core, id string, allow bool) {
	t.Helper()
	var p string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k, v := range c.pendingPermissions() {
			if v.SessionID == id {
				p = k
				return true
			}
		}
		return false
	})
	decision := "reject"
	if allow {
		decision = "once"
	}
	request(t, c, "POST", "/api/session/"+id+"/permission/"+p+"/reply", map[string]string{"decision": decision}, 200)
}
func TestBasicFileToolParity(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	c.sessions[s.ID].PermissionMode = modeEdit
	ctx := context.Background()
	run := func(name string, v any) string {
		x, _ := c.execute(ctx, s.ID, root, testCall("id", name, basicJSON(v)))
		return x
	}
	for _, x := range []string{"src/A.go", "src/sub/B.go", "src/sub/C.ts", "src/.hidden.go"} {
		basicWrite(t, root, x, "Timeout=30\nother\n")
	}
	out := run("glob_files", map[string]any{"pattern": "**/*.go", "path": "src"})
	if !strings.Contains(out, "src/A.go") || !strings.Contains(out, "src/sub/B.go") || strings.Contains(out, "hidden") {
		t.Fatal(out)
	}
	out = run("grep_text", map[string]any{"query": "timeout=[0-9]+", "literal": false, "caseSensitive": false, "path": "src/sub", "include": "*.{go,ts}"})
	if !strings.Contains(out, "B.go:1") || !strings.Contains(out, "C.ts:1") || strings.Contains(out, "A.go") {
		t.Fatal(out)
	}
	out = run("glob_files", map[string]any{"pattern": "**/*.go", "path": "src", "hidden": true, "limit": 1})
	if !strings.Contains(out, "达到上限") {
		t.Fatal(out)
	}
	out = run("read_file", map[string]any{"path": "src", "offset": 2, "limit": 1})
	if !strings.Contains(out, "next_offset=3") {
		t.Fatal(out)
	}
	basicWrite(t, root, "long.txt", strings.Repeat("汉", 20000)+"\r\nnext\n")
	out = run("read_file", map[string]any{"path": "long.txt", "limit": 2})
	if !strings.Contains(out, "truncated at 2000") || !strings.Contains(out, "2: next") {
		t.Fatal(out)
	}
	out = run("write_file", map[string]any{"path": "created/deep/new.txt", "content": "repeat\r\nrepeat\r\n"})
	if !strings.Contains(out, "已写入") {
		t.Fatal(out)
	}
	out = run("edit_file", map[string]any{"path": "created/deep/new.txt", "old_text": "repeat\n", "new_text": "changed\n", "replaceAll": true})
	if !strings.Contains(out, "已写入") || basicRead(t, root, "created/deep/new.txt") != "changed\r\nchanged\r\n" {
		t.Fatal(out)
	}
	for _, p := range []string{"../outside/a", "bad/.git/new", "bad/CON.txt"} {
		if out = run("write_file", map[string]any{"path": p, "content": "x"}); !strings.HasPrefix(out, "ERROR:") {
			t.Fatal(p, out)
		}
	}
	if _, e := os.Stat(filepath.Join(root, "bad")); !os.IsNotExist(e) {
		t.Fatal("unsafe parent created")
	}
}
func TestBasicPatchMultiFileAndApproval(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	basicWrite(t, root, "a.txt", "head\r\nold\r\ntail\r\n")
	basicWrite(t, root, "move.txt", "before\n")
	basicWrite(t, root, "delete.txt", "delete me\n")
	patch := "*** Begin Patch\n*** Update File: a.txt\n@@\n head\n-old\n+new\n tail\n*** Update File: move.txt\n*** Move to: nested/moved.txt\n@@\n-before\n+after\n*** Add File: nested/new.txt\n+created\n*** Delete File: delete.txt\n*** End Patch\n"
	run := func(p string) string {
		x, _ := c.execute(context.Background(), s.ID, root, testCall("patch", "patch", basicJSON(map[string]string{"patchText": p})))
		return x
	}
	done := make(chan string, 1)
	go func() { done <- run(patch) }()
	basicApprove(t, c, s.ID, false)
	if x := <-done; !strings.HasPrefix(x, "用户拒绝") {
		t.Fatal(x)
	}
	if _, e := os.Stat(filepath.Join(root, "nested")); !os.IsNotExist(e) {
		t.Fatal("created before approval")
	}
	if basicRead(t, root, "a.txt") != "head\r\nold\r\ntail\r\n" {
		t.Fatal("changed before approval")
	}
	go func() { done <- run(patch) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "Patch applied") {
		t.Fatal(x)
	}
	if basicRead(t, root, "a.txt") != "head\r\nnew\r\ntail\r\n" || basicRead(t, root, "nested/moved.txt") != "after\n" || basicRead(t, root, "nested/new.txt") != "created\n" {
		t.Fatal("patch content mismatch")
	}
	for _, p := range []string{"move.txt", "delete.txt"} {
		if _, e := os.Stat(filepath.Join(root, p)); !os.IsNotExist(e) {
			t.Fatal("not removed", p)
		}
	}
	bad := "*** Begin Patch\n*** Add File: never.txt\n+not written\n*** Update File: a.txt\n@@\n-missing\n+new\n*** End Patch"
	if out := run(bad); !strings.HasPrefix(out, "ERROR:") {
		t.Fatal(out)
	}
	if _, e := os.Stat(filepath.Join(root, "never.txt")); !os.IsNotExist(e) {
		t.Fatal("partial invalid patch applied")
	}
	stale := "*** Begin Patch\n*** Update File: a.txt\n@@\n-new\n+fresh\n*** End Patch"
	go func() { done <- run(stale) }()
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.pendingPermissions()) > 0 })
	basicWrite(t, root, "a.txt", "externally changed\n")
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.HasPrefix(x, "ERROR:") {
		t.Fatal(x)
	}
	if basicRead(t, root, "a.txt") != "externally changed\n" {
		t.Fatal("overwrote changed file")
	}
}
func TestBasicQuestionRoundTrip(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []ChatMessage
			Tools    []map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls.Add(1) == 1 {
			answer(w, "", testCall("q1", "question", `{"questions":[{"header":"API","question":"Choose API","options":[{"label":"A","description":"A option"},{"label":"B","description":"B option"}]},{"header":"Other","question":"Choose multiple","multiple":true,"options":[{"label":"X","description":"one"},{"label":"Y","description":"two"}]}]}`))
			return
		}
		last := body.Messages[len(body.Messages)-1]
		if last.Role != "tool" || last.ToolCallID != "q1" || !strings.Contains(last.Content, `[["custom"],["X","Y"]]`) {
			t.Errorf("incorrect question result: %+v", last)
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
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "Ask me"}, 200)
	var pid string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for k, p := range c.pendingPermissions() {
			if p.Action == "question" {
				pid = k
				return true
			}
		}
		return false
	})
	var perms []Permission
	_ = json.Unmarshal(request(t, c, "GET", base+"/permission", nil, 200), &perms)
	if len(perms) != 1 || len(perms[0].Questions) != 2 {
		t.Fatal(perms)
	}
	request(t, c, "POST", base+"/permission/"+pid+"/reply", map[string]any{"decision": "answer", "answers": [][]string{{"A", "B"}, {"X"}}}, 400)
	request(t, c, "POST", base+"/permission/"+pid+"/reply", map[string]any{"decision": "answer", "answers": [][]string{{"custom"}, {"X", "Y"}}}, 200)
	runFinished(t, c, s.ID)
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
func TestBasicShellAndNativeMedia(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	c.sessions[s.ID].PermissionMode = modeFull
	basicWrite(t, root, "sub/a.txt", "ok")
	command := "pwd"
	if runtime.GOOS == "windows" {
		command = "(Get-Location).Path"
	}
	r, _, ev := c.executeRecorded(context.Background(), s.ID, root, testCall("shell", "shell", basicJSON(map[string]any{"command": command, "workdir": "sub", "timeout": 5000})), runtimeTools(modeFull, false, 65536), uid())
	if ev.ExitCode == nil || *ev.ExitCode != 0 || !strings.Contains(r, "sub") {
		t.Fatal(r, ev)
	}
	im, _, e := visionProbeImage()
	if e != nil {
		t.Fatal(e)
	}
	b, _ := base64.StdEncoding.DecodeString(im.Data)
	basicWrite(t, root, "probe.png", string(b))
	pdf := []byte("%PDF-1.4\n%%EOF\n")
	basicWrite(t, root, "doc.pdf", string(pdf))
	m := Model{ID: "native", Model: "native", PDF: true, VisionMode: "enabled"}
	c.sessions[s.ID].Model.ID = m.ID
	c.models[m.ID] = m
	_, _, ev = c.executeRecorded(context.Background(), s.ID, root, testCall("media", "read_file", `{"path":"probe.png"}`), runtimeTools(modeFull, false, 65536), uid())
	if len(ev.images) != 1 || ev.images[0].Hash != im.Hash {
		t.Fatal(ev.Status, ev.Output)
	}
	_, _, pe := c.executeRecorded(context.Background(), s.ID, root, testCall("pdf", "read_file", `{"path":"doc.pdf"}`), runtimeTools(modeFull, false, 65536), uid())
	if len(pe.pdfs) != 1 || pe.pdfs[0].Data != base64.StdEncoding.EncodeToString(pdf) {
		t.Fatal(pe.Status, pe.Output)
	}
	history := []ChatMessage{{Role: "assistant", ToolCalls: []ToolCall{testCall("media", "read_file", `{"path":"probe.png"}`), testCall("pdf", "read_file", `{"path":"doc.pdf"}`)}}, {Role: "tool", ToolCallID: "media", Content: "image", Images: ev.images}, {Role: "tool", ToolCallID: "pdf", Content: "pdf", PDFs: pe.pdfs}}
	wire, e := chatWire(history, true)
	if e != nil || len(wire) != 4 {
		t.Fatal(e, wire)
	}
	chat := basicJSON(wire)
	if !strings.Contains(chat, `"type":"image_url"`) || !strings.Contains(chat, `"type":"file"`) {
		t.Fatal("missing native chat file")
	}
	resp, _ := responseInput(history)
	if x := basicJSON(resp); !strings.Contains(x, `"output":[`) || !strings.Contains(x, `"type":"input_image"`) || !strings.Contains(x, `"type":"input_file"`) {
		t.Fatal(x)
	}
	anth, _, e := anthropicInput(history)
	if e != nil || !strings.Contains(basicJSON(anth), `"type":"document"`) {
		t.Fatal(e)
	}
	m.PDF = false
	c.models[m.ID] = m
	out, _ := c.execute(context.Background(), s.ID, root, testCall("x", "read_file", `{"path":"doc.pdf"}`))
	if !strings.HasPrefix(out, "ERROR:") {
		t.Fatal(out)
	}
}
func TestBasicGitWorktreeAndMove(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("Git unavailable")
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, args := range [][]string{{"init"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "Studio test"}} {
		if _, e := gitText(ctx, root, args...); e != nil {
			t.Fatal(e)
		}
	}
	basicWrite(t, root, "a.txt", "original\n")
	if _, e := gitText(ctx, root, "add", "a.txt"); e != nil {
		t.Fatal(e)
	}
	if _, e := gitText(ctx, root, "commit", "-m", "initial"); e != nil {
		t.Fatal(e)
	}
	run := func(name string, v any) string {
		r, _ := c.execute(ctx, s.ID, root, testCall("git", name, basicJSON(v)))
		return r
	}
	done := make(chan string, 1)
	go func() { done <- run("opencode_worktree_create", map[string]string{"name": "feature"}) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "Created worktree:") {
		t.Fatal(x)
	}
	trees, e := c.trees()
	if e != nil || len(trees) != 1 {
		t.Fatal(e, trees)
	}
	dest := trees[0].Directory
	if basicRead(t, dest, "a.txt") != "original\n" {
		t.Fatal("worktree not checked out")
	}
	if x := run("opencode_worktree_list", map[string]any{}); !strings.Contains(x, "studio/feature") {
		t.Fatal(x)
	}
	go func() { done <- run("opencode_session_move", map[string]string{"directory": dest}) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "scheduled") {
		t.Fatal(x)
	}
	if c.sessions[s.ID].Location.Directory != root {
		t.Fatal("moved too early")
	}
	c.mu.Lock()
	e = c.applyPendingMove(c.sessions[s.ID])
	c.mu.Unlock()
	if e != nil || c.sessions[s.ID].Location.Directory != dest {
		t.Fatal(e)
	}
	go func() { done <- run("opencode_worktree_remove", map[string]any{"directory": dest}) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "referenced by a session") {
		t.Fatal(x)
	}
	c.mu.Lock()
	c.sessions[s.ID].Location.Directory = root
	c.mu.Unlock()
	basicWrite(t, dest, "a.txt", "modified\n")
	go func() { done <- run("opencode_worktree_remove", map[string]any{"directory": dest}) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.HasPrefix(x, "ERROR:") {
		t.Fatal("dirty tree removed", x)
	}
	go func() { done <- run("opencode_worktree_remove", map[string]any{"directory": dest, "force": true}) }()
	basicApprove(t, c, s.ID, true)
	if x := <-done; !strings.Contains(x, "Removed worktree") {
		t.Fatal(x)
	}
	if _, e := os.Stat(dest); !os.IsNotExist(e) {
		t.Fatal("worktree remains", e)
	}
}
func TestBasicWebMarkdownAndToolVisibility(t *testing.T) {
	r, e := pageText(`<h2>Title</h2><p>hello <a href="https://example.org/x">link</a></p><script>evil()</script><ul><li>item</li></ul>`, "text/html", "markdown")
	if e != nil || !strings.Contains(r, "## Title") || !strings.Contains(r, "[link](https://example.org/x)") || strings.Contains(r, "evil()") || !strings.Contains(r, "- item") {
		t.Fatal(r, e)
	}
	for _, name := range []string{"patch", "shell", "opencode_session_move", "opencode_worktree_create"} {
		if e := validateAdvertisedCall(testCall("x", name, "{}"), runtimeTools(modeRead, false, 65536)); e == nil || !strings.Contains(e.Error(), "未开放工具") {
			t.Fatal(name, e)
		}
	}
	for _, name := range []string{"question", "opencode_worktree_list"} {
		defs := runtimeTools(modeRead, false, 65536)
		found := false
		for _, d := range defs {
			if d["function"].(map[string]any)["name"] == name {
				found = true
			}
		}
		if !found {
			t.Fatal(name)
		}
	}
	js, _ := assets.ReadFile("web/app.js")
	if !strings.Contains(string(js), "questionForm(p)") {
		t.Fatal(fmt.Errorf("question UI binding missing"))
	}
}
