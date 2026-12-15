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

func TestTB41MVCCOffline(t *testing.T) {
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
	f := benchmarkFixture{Name: "mvcc-lsm-compaction", Files: map[string]string{}, Writable: map[string]bool{}, Program: "make", Args: []string{"test"}, AdditionalArgs: [][]string{{"repro"}}}
	e = filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		k, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		k = filepath.ToSlash(k)
		if k == "instruction.md" {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		f.Files[k] = string(raw)
		f.Writable[k] = strings.HasPrefix(k, "src/") || strings.HasPrefix(k, "include/") || k == "tests/regression_test.cc"
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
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

		p := filepath.Join(root, n)
		if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	p := "/api/session/" + s.ID
	prompt := string(raw) + `
Offline mapping: /app is workspace root. Only local list_files path '.', read_file for existing fixture files, write_file for src/, include/ or tests/regression_test.cc, todowrite, and run_command with program make and args ["test"] or ["repro"] are permitted. Do not access outside workspace or verifier. No network.`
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
