package main

import (
	"context"
	"encoding/json"
	"io"
	"opencode-studio/internal/jobs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStudioGitRealIndexAndWorktree(t *testing.T) {
	if _, e := exec.LookPath("git"); e != nil {
		t.Skip("git unavailable")
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	base := "/api/session/" + s.ID + "/git/"
	ctx := context.Background()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		b, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("%v: %v %s", args, e, b)
		}
		return string(b)
	}
	write := func(name, text string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(root, name), []byte(text), 0644); e != nil {
			t.Fatal(e)
		}
	}
	git("init", "-q")
	git("config", "user.email", "studio@example.invalid")
	git("config", "user.name", "Studio Fixture")
	git("config", "core.autocrlf", "false")
	write("代码 file.txt", "base\n")
	write("old.txt", "rename me\n")
	git("add", ".")
	git("commit", "-qm", "base")
	write("代码 file.txt", "staged\n")
	git("add", "--", "代码 file.txt")
	write("代码 file.txt", "working\n")
	write("new file.txt", "new\n")
	git("mv", "old.txt", "moved.txt")
	var changes []gitChange
	json.Unmarshal(request(t, c, "POST", base+"status", map[string]any{}, 200), &changes)
	if len(changes) != 3 {
		t.Fatal(changes)
	}
	var rename bool
	for _, v := range changes {
		if v.Path == "moved.txt" && v.Original == "old.txt" {
			rename = true
		}
	}
	if !rename {
		t.Fatal("missing rename", changes)
	}
	detail := func(path string) gitDetail {
		var d gitDetail
		json.Unmarshal(request(t, c, "POST", base+"detail", map[string]string{"path": path}, 200), &d)
		return d
	}
	d := detail("代码 file.txt")
	if d.Status != "MM" || !strings.Contains(d.Staged, "+staged") || !strings.Contains(d.Unstaged, "+working") || d.RevertToken == "" {
		t.Fatalf("detail %+v", d)
	}
	u := detail("new file.txt")
	if u.RevertToken != "" || !strings.Contains(u.Unstaged, "+new") {
		t.Fatal(u)
	}
	write("代码 file.txt", "external change\n")
	request(t, c, "POST", base+"revert", map[string]string{"path": d.Path, "token": d.RevertToken}, 409)
	d = detail(d.Path)
	request(t, c, "POST", base+"revert", map[string]string{"path": d.Path, "token": d.RevertToken}, 200)
	b, _ := os.ReadFile(filepath.Join(root, d.Path))
	if string(b) != "staged\n" {
		t.Fatal(string(b))
	}
	if git("show", ":"+d.Path) != "staged\n" {
		t.Fatal("index modified")
	}
	d = detail(d.Path)
	if d.Status != "M " || d.RevertToken != "" {
		t.Fatal(d)
	}
	if e = os.Mkdir(filepath.Join(root, "nested"), 0755); e != nil {
		t.Fatal(e)
	}
	if _, e = gitChanges(ctx, filepath.Join(root, "nested")); e == nil {
		t.Fatal("nested root unexpectedly accepted")
	}
	if _, e = reviewDetail(ctx, root, "../secret"); e == nil {
		t.Fatal("unsafe path")
	}
}
func TestStudioEditorLargeFileAndBackgroundLock(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	p := filepath.Join(s.Location.Directory, "large.java")
	text := strings.Repeat("// content 中文\r\n", 20000)
	if e = os.WriteFile(p, []byte(text), 0644); e != nil {
		t.Fatal(e)
	}
	base := "/api/session/" + s.ID + "/files/"
	var snap struct {
		Path, Hash, Text string
		Editable         bool
	}
	json.Unmarshal(request(t, c, "POST", base+"editor", map[string]string{"path": "large.java"}, 200), &snap)
	if snap.Text != text || !snap.Editable {
		t.Fatal("editor snapshot")
	}
	var part FileSnapshot
	json.Unmarshal(request(t, c, "POST", base+"preview", map[string]any{"path": "large.java", "start": 19999, "end": 20000}, 200), &part)
	if part.Hash != snap.Hash || !strings.Contains(part.Text, "中文") {
		t.Fatal(part)
	}
	q := map[string]string{"path": "large.java", "hash": snap.Hash, "text": strings.ReplaceAll(text, "\r\n", "\n") + "new\n"}
	release := make(chan struct{})
	_, done, e := c.launchJob(context.Background(), s.ID, "shell", "test", time.Minute, func(ctx context.Context, h jobs.Handle) (string, *int, string) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "", nil, "finished"
	})
	if e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", base+"save", q, 409)
	close(release)
	<-done
	request(t, c, "POST", base+"save", q, 200)
	b, _ := os.ReadFile(p)
	if string(b) != text+"new\r\n" {
		t.Fatal("CRLF changed")
	}
	request(t, c, "POST", base+"save", q, 409)
	if e = os.WriteFile(p, []byte("a\r\nb\nc"), 0644); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", base+"save", map[string]string{"path": "large.java", "hash": snapshotHash("a\r\nb\nc"), "text": "a\nb\nc"}, 409)
}
func TestStudioModelPickerPersistsValidIDs(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"name": "Fixture", "baseURL": "http://127.0.0.1:12345/v1", "model": "fixture", "context": 65536, "visionMode": "enabled"}, 200), &m)
	p := "/api/preferences/model-picker"
	request(t, c, "POST", p, map[string]any{"favorites": []string{m.ID, "missing", m.ID}, "recent": []string{m.ID}}, 200)
	c.Close()
	restored, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	var pref struct{ Favorites, Recent []string }
	json.Unmarshal(request(t, restored, "GET", p, nil, 200), &pref)
	if len(pref.Favorites) != 1 || pref.Favorites[0] != m.ID || len(pref.Recent) != 1 {
		t.Fatal(pref)
	}
	var rows []map[string]any
	json.Unmarshal(request(t, restored, "GET", "/api/model", nil, 200), &rows)
	if len(rows) != 1 || rows[0]["context"] != float64(65536) || rows[0]["model"] != "fixture" || rows[0]["visionMode"] != "enabled" {
		t.Fatal(rows)
	}
}
func TestStudioMCPConfigKeepsUnchangedConnection(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cfg := MCPConfig{Type: "local", Command: []string{exe, "-test.run=^TestMCPHelperProcess$"}, Environment: map[string]string{"STUDIO_MCP_HELPER": "1"}}
	all := map[string]MCPConfig{"first": cfg}
	request(t, c, "POST", "/api/mcp", all, 200)
	request(t, c, "POST", "/api/mcp/first/connect", map[string]any{}, 200)
	c.mu.Lock()
	first := c.mcp["first"]
	c.mu.Unlock()
	if first == nil {
		t.Fatal("no connection")
	}
	all["second"] = cfg
	request(t, c, "POST", "/api/mcp", all, 200)
	c.mu.Lock()
	same := c.mcp["first"] == first && first.ctx.Err() == nil
	c.mu.Unlock()
	if !same {
		t.Fatal("unrelated service disconnected")
	}
	off := false
	modified := cfg
	modified.Enabled = &off
	all["first"] = modified
	request(t, c, "POST", "/api/mcp", all, 200)
	c.mu.Lock()
	gone := c.mcp["first"] == nil
	c.mu.Unlock()
	if !gone || first.ctx.Err() == nil {
		t.Fatal("disabled service not disconnected")
	}
}

func TestStudioGitOutputHardLimit(t *testing.T) {
	out := &boundedGitOutput{limit: 7}
	n, e := io.Copy(out, io.LimitReader(strings.NewReader(strings.Repeat("x", 1000)), 1000))
	if e != nil || n != 1000 || !out.truncated || out.String() != "xxxxxxx" {
		t.Fatal(n, e, out.truncated, out.String())
	}
}
