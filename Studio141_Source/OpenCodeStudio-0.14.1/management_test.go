package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustDecode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if e := json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	return v
}
func TestProjectAndChatManagement(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	a, b := t.TempDir(), t.TempDir()
	p := mustDecode[Project](t, request(t, c, "POST", "/api/projects", map[string]any{"directory": a}, 200))
	q := mustDecode[Project](t, request(t, c, "POST", "/api/projects", map[string]any{"directory": b}, 200))
	p2 := mustDecode[Project](t, request(t, c, "POST", "/api/projects", map[string]any{"directory": a}, 200))
	if p.ID != p2.ID {
		t.Fatal("duplicate project")
	}
	s := mustDecode[Session](t, request(t, c, "POST", "/api/session", map[string]any{"title": "chat", "location": Location{Directory: a}}, 200))
	path := "/api/session/" + s.ID
	request(t, c, "PATCH", "/api/projects/"+p.ID, map[string]any{"name": "自定义项目", "pinned": true}, 200)
	request(t, c, "PATCH", path+"/metadata", map[string]any{"pinned": true, "unread": true}, 200)
	c.sessions[s.ID].Messages = append(c.sessions[s.ID].Messages, DisplayMessage{ID: "m1", Type: "assistant", Content: []Part{{Type: "text", Text: "保留聊天记录"}}})
	if e := c.save(c.sessions[s.ID]); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", path+"/move", map[string]any{"projectID": q.ID}, 400)
	c.active[s.ID] = func() {}
	request(t, c, "POST", path+"/move", map[string]any{"projectID": q.ID, "confirm": true}, 409)
	request(t, c, "DELETE", path+"?confirm=true", nil, 409)
	delete(c.active, s.ID)
	request(t, c, "POST", path+"/move", map[string]any{"projectID": q.ID, "confirm": true}, 200)
	request(t, c, "PATCH", "/api/projects/"+q.ID, map[string]any{"hidden": true}, 200)
	c.Close()
	c, e = NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	saved := c.sessions[s.ID]
	if !saved.Pinned || !saved.Unread || saved.Location.Directory != b || len(saved.Messages) != 1 || !c.projects[projectKey(b)].Hidden || !c.projects[projectKey(a)].Pinned {
		t.Fatal("metadata or chat lost")
	}
	request(t, c, "POST", "/api/projects/"+q.ID+"/archive", map[string]any{}, 200)
	if saved.Time.Archived == 0 {
		t.Fatal("not archived")
	}
	request(t, c, "DELETE", path, nil, 400)
	request(t, c, "DELETE", path+"?confirm=true", nil, 200)
	if _, e := os.Stat(filepath.Join(root, "sessions", s.ID+".json")); !os.IsNotExist(e) {
		t.Fatal("session file not removed")
	}
	if _, e := os.Stat(b); e != nil {
		t.Fatal("project removed from disk")
	}
}
func TestSearchChatContentAndArchive(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := mustDecode[Session](t, request(t, c, "POST", "/api/session", map[string]any{"title": "generic"}, 200))
	ss := c.sessions[s.ID]
	ss.Messages = []DisplayMessage{{ID: "u", Type: "user", Text: "客户数据"}, {ID: "a", Type: "assistant", Content: []Part{{Type: "text", Text: "精确匹配 FooBar"}, {Type: "reasoning", Text: "隐含规则"}, {Type: "tool", Name: "grep", State: map[string]string{"output": "稀有关键词"}}}}}
	request(t, c, "PATCH", "/api/session/"+s.ID, map[string]any{"archived": true}, 200)
	for _, x := range []struct{ query, id string }{{"客户数据", "u"}, {"foobar", "a"}, {"隐含规则", "a"}, {"稀有关键词", "a"}} {
		r := mustDecode[SearchResult](t, request(t, c, "POST", "/api/search/chats", map[string]any{"query": x.query}, 200))
		if len(r.Hits) != 1 || r.Hits[0].MessageID != x.id || !r.Hits[0].Archived {
			t.Fatalf("bad search: %+v", r)
		}
	}
	request(t, c, "POST", "/api/search/chats", map[string]any{"query": "[", "regex": true}, 400)
}
func TestSearchFilesContentPreviewAndExclusions(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	os.MkdirAll(filepath.Join(root, "src"), 0700)
	os.MkdirAll(filepath.Join(root, "node_modules"), 0700)
	os.WriteFile(filepath.Join(root, "src", "A.java"), []byte("第一行\n中文 needle NEEDLE needle2\n"), 0600)
	os.WriteFile(filepath.Join(root, "node_modules", "a.js"), []byte("needle"), 0600)
	os.WriteFile(filepath.Join(root, "binary.dat"), []byte("needle\x00"), 0600)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	os.WriteFile(outside, []byte("needle"), 0600)
	_ = os.Symlink(outside, filepath.Join(root, "outside.txt"))
	p := mustDecode[Project](t, request(t, c, "POST", "/api/projects", map[string]any{"directory": root}, 200))
	payload := map[string]any{"projectID": p.ID, "query": "needle", "wholeWord": true}
	r := mustDecode[SearchResult](t, request(t, c, "POST", "/api/search/files", payload, 200))
	if len(r.Hits) != 2 || r.Hits[0].Line != 2 || r.Hits[0].Column != 4 || !strings.HasSuffix(r.Hits[0].File, "A.java") {
		t.Fatalf("incorrect matches %+v", r)
	}
	payload["caseSensitive"] = true
	payload["includeIgnored"] = true
	r = mustDecode[SearchResult](t, request(t, c, "POST", "/api/search/files", payload, 200))
	if len(r.Hits) != 2 {
		t.Fatalf("include ignored failed %+v", r)
	}
	request(t, c, "POST", "/api/search/preview", map[string]any{"projectID": p.ID, "file": "src/A.java", "line": 2}, 200)
	request(t, c, "POST", "/api/search/preview", map[string]any{"projectID": p.ID, "file": "../outside.txt", "line": 1}, 400)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	re, _ := searchPattern("needle", false, false, false)
	if !fileSearch(ctx, p, re, false).Truncated {
		t.Fatal("cancel not observed")
	}
}
func TestGlobScopeAndRawHistory(t *testing.T) {
	inc, e := compileGlobs("*.java, src/**/*.ts")
	if e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"a.java", "src/deep/a.java", "src/a.ts", "src/nested/a.ts"} {
		if !matchesGlob(inc, name) {
			t.Fatal("missed", name)
		}
	}
	if matchesGlob(inc, "lib/a.ts") {
		t.Fatal("outside filter")
	}
	if _, e = compileGlobs("/etc/**"); e == nil {
		t.Fatal("absolute filter accepted")
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := mustDecode[Session](t, request(t, c, "POST", "/api/session", map[string]any{}, 200))
	c.sessions[s.ID].History = []ChatMessage{{Role: "assistant", Content: "legacy hidden message"}}
	r := mustDecode[SearchResult](t, request(t, c, "POST", "/api/search/chats", map[string]any{"query": "legacy hidden"}, 200))
	if len(r.Hits) != 1 || r.Hits[0].SessionID != s.ID || r.Hits[0].Match != "legacy hidden" {
		t.Fatalf("raw history missed %+v", r)
	}
}
func TestPreferencesApplyToNewSession(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", "/api/preferences", Preferences{Theme: "dark", FontSize: 16, DefaultMode: modeFull, IncludeIgnored: true}, 400)
	request(t, c, "POST", "/api/preferences", Preferences{Theme: "dark", FontSize: 16, DefaultMode: modePlan, IncludeIgnored: true}, 200)
	s := mustDecode[Session](t, request(t, c, "POST", "/api/session", map[string]any{}, 200))
	if s.PermissionMode != modePlan {
		t.Fatal("default not applied")
	}
	c.Close()
	c, e = NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if c.preferences.Theme != "dark" || c.preferences.FontSize != 16 || !c.preferences.IncludeIgnored {
		t.Fatal("prefs lost")
	}
}

func TestUILayoutPersistenceAndPreferenceIsolation(t *testing.T) {
	root := t.TempDir()
	c, e := NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	initial := mustDecode[UILayout](t, request(t, c, "GET", "/api/preferences/layout", nil, 200))
	if initial != defaultUILayout() {
		t.Fatalf("unexpected default: %+v", initial)
	}
	layout := UILayout{300, 420, false, true}
	request(t, c, "POST", "/api/preferences/layout", layout, 200)
	request(t, c, "POST", "/api/preferences/layout", UILayout{100, 420, true, true}, 400)
	request(t, c, "POST", "/api/preferences", Preferences{Theme: "dark", FontSize: 16, DefaultMode: modePlan}, 200)
	if got := mustDecode[UILayout](t, request(t, c, "GET", "/api/preferences/layout", nil, 200)); got != layout {
		t.Fatalf("layout lost on settings save: %+v", got)
	}
	c.Close()
	c, e = NewCore(root)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if got := mustDecode[UILayout](t, request(t, c, "GET", "/api/preferences/layout", nil, 200)); got != layout {
		t.Fatalf("layout lost on restart: %+v", got)
	}
	request(t, c, "POST", "/api/preferences/layout", UILayout{244, 330, true, false}, 200)
	if c.preferences.Theme != "dark" || c.preferences.FontSize != 16 || c.preferences.DefaultMode != modePlan {
		t.Fatal("layout write changed unrelated preferences")
	}
}
