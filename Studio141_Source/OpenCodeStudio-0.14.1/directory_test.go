package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectoryValidationAndTaskCreation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	dir := filepath.Join(t.TempDir(), "中文 项目")
	if e = os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f := filepath.Join(dir, "file.txt")
	if e = os.WriteFile(f, []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, test := range []struct{ path, contains string }{{"relative", "绝对目录"}, {filepath.Join(dir, "missing"), "文件夹不存在"}, {f, "所选路径是文件"}, {"", "请选择"}} {
		if _, e = checkedDirectory(test.path); e == nil || !strings.Contains(e.Error(), test.contains) {
			t.Fatalf("%s: %v", test.path, e)
		}
	}
	raw := request(t, c, "POST", "/api/directories/check", map[string]string{"directory": ` "` + dir + `" `}, 200)
	var picked directorySelection
	json.Unmarshal(raw, &picked)
	canonical, _ := filepath.EvalSymlinks(dir)
	if picked.Directory != canonical {
		t.Fatalf("got %q want %q", picked.Directory, canonical)
	}
	request(t, c, "POST", "/api/session", map[string]any{"location": map[string]string{"directory": filepath.Join(dir, "missing")}}, 400)
	if len(c.sessions) != 0 {
		t.Fatal("invalid path created task")
	}
	request(t, c, "POST", "/api/session", map[string]any{"title": "  task  ", "location": map[string]string{"directory": `"` + dir + `"`}}, 200)
	if len(c.projects) != 1 || len(c.sessions) != 1 {
		t.Fatal("project/task not created")
	}
	for _, s := range c.sessions {
		if s.Location.Directory != canonical || s.Title != "task" {
			t.Fatal(s)
		}
	}
	request(t, c, "POST", "/api/projects", map[string]string{"directory": dir}, 200)
	if len(c.projects) != 1 {
		t.Fatal("duplicate project")
	}
	raw = request(t, c, "GET", "/api/directories/default", nil, 200)
	json.Unmarshal(raw, &picked)
	if _, e = checkedDirectory(picked.Directory); e != nil {
		t.Fatal(e)
	}
	request(t, c, "POST", "/api/session", map[string]any{}, 200)
	if len(c.sessions) != 2 {
		t.Fatal("default task missing")
	}
}

func TestDirectoryPickerContractAndConcurrency(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	folder := t.TempDir()
	canonical, _ := filepath.EvalSymlinks(folder)
	body, _ := json.Marshal(map[string]string{"directory": filepath.Join(folder, "not-created", "nested")})
	run := func(pick func(string) (directorySelection, error)) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		if !c.directoryRoute(w, httptest.NewRequest("POST", "/api/directories/pick", bytes.NewReader(body)), pick) {
			t.Error("route unhandled")
		}
		return w
	}
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- run(func(initial string) (directorySelection, error) {
			if initial != folder {
				t.Errorf("initial %s != %s", initial, folder)
			}
			close(entered)
			<-release
			return directorySelection{Directory: folder}, nil
		})
	}()
	<-entered
	w := run(func(string) (directorySelection, error) {
		t.Error("duplicate picker invoked")
		return directorySelection{}, nil
	})
	if w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	available := make(chan bool, 1)
	go func() {
		q := httptest.NewRecorder()
		c.route(q, httptest.NewRequest("GET", "/api/projects", nil))
		available <- q.Code == 200
	}()
	select {
	case v := <-available:
		if !v {
			t.Error("projects request failed")
		}
	case <-time.After(time.Second):
		t.Error("picker blocked core")
	}
	close(release)
	w = <-done
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"cancelled":false`) {
		t.Fatal(w.Body.String())
	}
	var response struct{ Data directorySelection }
	json.Unmarshal(w.Body.Bytes(), &response)
	if response.Data.Directory != canonical {
		t.Fatal(response)
	}
	w = run(func(string) (directorySelection, error) {
		return directorySelection{Cancelled: true, Directory: folder}, nil
	})
	json.Unmarshal(w.Body.Bytes(), &response)
	if w.Code != 200 || !response.Data.Cancelled || response.Data.Directory != "" {
		t.Fatal(w.Body.String())
	}
	w = run(func(string) (directorySelection, error) {
		return directorySelection{Directory: filepath.Join(folder, "nope")}, nil
	})
	if w.Code != 400 {
		t.Fatal(w.Body.String())
	}
	if len(c.projects) != 0 || len(c.sessions) != 0 {
		t.Fatal("picker mutated workspace")
	}
}

func TestDirectoryRouteAuthentication(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	b := &bridge{host: "localhost:1234", token: uid(), life: newPageLifecycle(), core: c}
	for _, origin := range []string{"", "https://untrusted.invalid"} {
		r := httptest.NewRequest("POST", "http://localhost:1234/api/directories/pick", strings.NewReader(`{}`))
		r.Header.Set("Origin", origin)
		if origin != "" {
			r.Header.Set("X-Studio-Token", b.token)
		}
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal(w.Code)
		}
	}
}

func TestRecentProjectOrdering(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	a, b := t.TempDir(), t.TempDir()
	request(t, c, "POST", "/api/projects", map[string]string{"directory": a}, 200)
	request(t, c, "POST", "/api/session", map[string]any{"location": map[string]string{"directory": b}}, 200)
	var projects []Project
	json.Unmarshal(request(t, c, "GET", "/api/projects", nil, 200), &projects)
	canonical, _ := filepath.EvalSymlinks(b)
	if len(projects) != 2 || projects[0].Directory != canonical || projects[0].LastUsed == 0 {
		t.Fatal(projects)
	}
	request(t, c, "PATCH", "/api/projects/"+projects[1].ID, map[string]bool{"pinned": true}, 200)
	json.Unmarshal(request(t, c, "GET", "/api/projects", nil, 200), &projects)
	if !projects[0].Pinned {
		t.Fatal(projects)
	}
}
