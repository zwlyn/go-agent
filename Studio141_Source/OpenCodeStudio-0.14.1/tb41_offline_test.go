package main

// Offline Harbor example, using real Runtime and path-adapted upstream verifiers.
import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTB41SessionOffline(t *testing.T) {
	base, dir := os.Getenv("STUDIO_TB41_FIXTURE"), os.Getenv("STUDIO_TB41_OUT")
	if base == "" || dir == "" {
		t.Skip("explicit fixture required")
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(base, "instruction.md"))
	if e != nil {
		t.Fatal(e)
	}
	f := benchmarkFixture{Name: "session-window-debug", Files: map[string]string{}, Writable: map[string]bool{}, Program: "python3", Args: []string{"smoke.py"}, AdditionalArgs: [][]string{{"-m", "compileall", "-q", "app"}}}
	for _, n := range []string{"DESIGN.md", "__init__.py", "types.py", "emitter.py", "events.py", "gc.py", "merger.py", "sessions.py"} {
		k := "app/" + n
		b, e := os.ReadFile(filepath.Join(base, k))
		if e != nil {
			t.Fatal(e)
		}
		f.Files[k] = string(b)
		if n != "DESIGN.md" && n != "__init__.py" && n != "types.py" {
			f.Writable[k] = true
		}
	}
	f.Files["smoke.py"] = ""
	f.Writable["smoke.py"] = true
	b := &benchBridge{dir: dir, key: uid(), fixture: &f}
	srv := httptest.NewServer(b)
	defer srv.Close()
	c, e := NewCore(filepath.Join(dir, "runtime"))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	yes, no := true, false
	c.preferences.AdaptiveTools = &yes
	c.preferences.CacheFriendlyPrompt = &yes
	c.preferences.NetworkTools = &no
	var m Model
	if e = benchRoute(c, "/api/config/models", map[string]any{"name": "TB41 offline bridge", "baseURL": srv.URL + "/v1", "provider": "compatible", "protocol": "chat_completions", "model": "interactive-bridge", "apiKey": b.key, "rememberKey": false, "context": 65536, "maxOutput": 8192, "stream": false}, &m); e != nil {
		t.Fatal(e)
	}
	var s Session
	if e = benchRoute(c, "/api/session", map[string]string{}, &s); e != nil {
		t.Fatal(e)
	}
	root := s.Location.Directory
	if e = os.WriteFile(filepath.Join(dir, "workspace.txt"), []byte(root), 0600); e != nil {
		t.Fatal(e)
	}
	for n, v := range f.Files {
		if n == "smoke.py" {
			continue
		}
		p := filepath.Join(root, n)
		if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	p := "/api/session/" + s.ID
	prompt := strings.ReplaceAll(string(raw), "/app/app/", "app/") + `
Offline mapping: original /app is workspace root. Source files: app/DESIGN.md, app/types.py, app/__init__.py, app/emitter.py, app/events.py, app/gc.py, app/merger.py, app/sessions.py. Only local read_file, list_files with path '.', write_file (editable modules or smoke.py), todowrite, and run_command (python3 args ["smoke.py"] or ["-m","compileall","-q","app"]). You may write your own smoke.py. Do not access outside workspace or verifier. No network.`
	for _, op := range []struct {
		path string
		data any
	}{{"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}}, {"/mode", map[string]any{"mode": modeFull, "confirm": true}}, {"/runtime", map[string]any{"mode": "goal", "maxRounds": 24, "taskMinutes": 10, "commandSeconds": 30}}, {"/prompt", map[string]string{"text": prompt}}} {
		if e = benchRoute(c, p+op.path, op.data, nil); e != nil {
			t.Fatal(e)
		}
	}
	deadline := time.Now().Add(10 * time.Minute)
	for {
		c.mu.Lock()
		cancel := c.active[s.ID]
		c.mu.Unlock()
		if cancel == nil {
			break
		}
		if len(c.permissions.List(s.ID)) > 0 || time.Now().After(deadline) {
			cancel()
			t.Fatal("approval or deadline")
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.mu.Lock()
	state := c.sessions[s.ID].LastState
	c.mu.Unlock()
	b.mu.Lock()
	samples := append([]benchSample{}, b.samples...)
	attempts := b.count
	b.mu.Unlock()
	protected := true
	for n, v := range f.Files {
		if f.Writable[n] {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(root, n))
		if e != nil || string(raw) != v {
			protected = false
		}
	}
	report := map[string]any{"task": f.Name, "runtime_state": state, "protected_files_unchanged": protected, "requests": samples, "attempts": attempts, "official": false, "model": "current-session interactive bridge"}
	r, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(r))
	if e = os.WriteFile(filepath.Join(dir, "report.json"), r, 0600); e != nil {
		t.Fatal(e)
	}
	if state != "succeeded" || !protected {
		t.Fail()
	}
}
