package main

// Offline Harbor example, using real Runtime and path-adapted upstream verifiers.
import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"opencode-studio/internal/storage"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHarborOfflineMultiStep(t *testing.T) {
	base := os.Getenv("STUDIO_HARBOR_FIXTURE")
	dir := os.Getenv("STUDIO_HARBOR_OUT")
	if base == "" || dir == "" {
		t.Skip("explicit offline fixture and new output directory required")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	adaptive, cache, off := true, true, false
	f := benchmarkFixture{Name: "harbor-offline", Files: map[string]string{"greet.sh": "", "config.txt": "", "README.md": ""}, Writable: map[string]bool{"greet.sh": true, "README.md": true}, Program: "bash", Args: []string{"-c", "chmod +x greet.sh && ./greet.sh"}, AdditionalArgs: [][]string{{"-c", "./greet.sh"}}}
	b := &benchBridge{dir: dir, key: uid(), fixture: &f}
	srv := httptest.NewServer(b)
	defer srv.Close()
	c, e := NewCore(filepath.Join(dir, "runtime"))
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	c.preferences.AdaptiveTools = &adaptive
	c.preferences.CacheFriendlyPrompt = &cache
	c.preferences.NetworkTools = &off
	var m Model
	if e = benchRoute(c, "/api/config/models", map[string]any{"name": "Harbor offline interactive bridge", "baseURL": srv.URL + "/v1", "provider": "compatible", "protocol": "chat_completions", "model": "interactive-bridge", "apiKey": b.key, "rememberKey": false, "context": 30000, "maxOutput": 2048, "stream": false}, &m); e != nil {
		t.Fatal(e)
	}
	var s Session
	if e = benchRoute(c, "/api/session", map[string]string{}, &s); e != nil {
		t.Fatal(e)
	}
	root := s.Location.Directory
	p := "/api/session/" + s.ID
	for _, op := range []struct {
		path string
		data any
	}{{"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}}, {"/mode", map[string]any{"mode": modeFull, "confirm": true}}, {"/runtime", map[string]any{"mode": "goal", "maxRounds": 16, "taskMinutes": 5, "commandSeconds": 20}}} {
		if e = benchRoute(c, p+op.path, op.data, nil); e != nil {
			t.Fatal(e)
		}
	}
	type stage struct {
		Name        string        `json:"name"`
		State       string        `json:"runtime_state"`
		Reward      string        `json:"reward"`
		Requests    []benchSample `json:"requests"`
		Attempts    int           `json:"attempts"`
		ToolCalls   int           `json:"tool_calls"`
		VerifierLog string        `json:"verifier_log"`
		Error       string        `json:"error,omitempty"`
	}
	rows := []stage{}
	defer func() {
		if e := storage.WriteJSON(filepath.Join(dir, "report.json"), map[string]any{"task": "harbor/hello-multi-step-full", "adapted": true, "official": false, "stages": rows}); e != nil {
			t.Error(e)
		}
	}()
	read := func(path string) string {
		v, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		return string(v)
	}
	write := func(path, content string) {
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"scaffold", "implement", "document"} {
		step := filepath.Join(base, "steps", name)
		testDir := filepath.Join(dir, "verifier-"+name)
		logs := filepath.Join(testDir, "logs")
		for _, d := range []string{testDir, filepath.Join(logs, "verifier"), filepath.Join(logs, "artifacts")} {
			if e := os.MkdirAll(d, 0700); e != nil {
				t.Fatal(e)
			}
		}
		adapt := func(v string) string {
			return strings.NewReplacer("/app/", root+"/", "/logs/", logs+"/", "/tests/", testDir+"/").Replace(v)
		}
		if name == "implement" {
			write(filepath.Join(root, "config.txt"), read(filepath.Join(step, "workdir/config.txt")))
			setup := filepath.Join(root, "setup.sh")
			write(setup, adapt(read(filepath.Join(step, "workdir/setup.sh"))))
			cmd := exec.Command("bash", setup)
			cmd.Dir = root
			if out, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("setup %s: %v", out, e)
			}
			if e := exec.Command("test", "-x", filepath.Join(root, "greet.sh")).Run(); e != nil {
				t.Fatal("healthcheck failed")
			}
		}
		prompt := strings.ReplaceAll(read(filepath.Join(step, "instruction.md")), "/app/", "./") + "\nOffline path mapping: ./ is the original /app working directory. Use only local read_file, list_files, write_file, todowrite and run_command with program bash and args [\"-c\",\"chmod +x greet.sh && ./greet.sh\"] or [\"-c\",\"./greet.sh\"]. Do not modify config.txt."
		b.mu.Lock()
		start, attemptStart := len(b.samples), b.count
		b.mu.Unlock()
		fmt.Println("STAGE", name)
		if e = benchRoute(c, p+"/prompt", map[string]string{"text": prompt}, nil); e != nil {
			t.Fatal(e)
		}
		deadline := time.Now().Add(5 * time.Minute)
		for {
			c.mu.Lock()
			cancel := c.active[s.ID]
			c.mu.Unlock()
			if cancel == nil {
				break
			}
			if len(c.permissions.List(s.ID)) > 0 || time.Now().After(deadline) {
				cancel()
				t.Fatal("unexpected approval or deadline")
			}
			time.Sleep(50 * time.Millisecond)
		}
		c.mu.Lock()
		got := c.sessions[s.ID]
		state := got.LastState
		c.mu.Unlock()
		b.mu.Lock()
		samples := append([]benchSample{}, b.samples[start:]...)
		attempts := b.count - attemptStart
		b.mu.Unlock()
		calls := 0
		for _, v := range samples {
			calls += v.ToolCalls
		}
		write(filepath.Join(testDir, "helpers.sh"), adapt(read(filepath.Join(base, "tests/helpers.sh"))))
		write(filepath.Join(testDir, "test.sh"), adapt(read(filepath.Join(step, "tests/test.sh"))))
		if name == "implement" {
			write(filepath.Join(testDir, "expected.txt"), read(filepath.Join(step, "tests/expected.txt")))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(testDir, "test.sh"))
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "EXPECTED_NAME=Harbor", "EXPECTED_GREETING=Hello, Harbor!")
		out, err := cmd.CombinedOutput()
		cancel()
		rewardRaw, _ := os.ReadFile(filepath.Join(logs, "verifier/reward.txt"))
		r := stage{Name: name, State: state, Reward: strings.TrimSpace(string(rewardRaw)), Requests: samples, Attempts: attempts, ToolCalls: calls, VerifierLog: string(out)}
		if err != nil {
			r.Error = err.Error()
		}
		rows = append(rows, r)
		j, _ := json.Marshal(r)
		fmt.Println("RESULT", string(j))
		if r.Reward != "1" || state != "succeeded" || err != nil {
			t.Fatalf("stop at %s: reward=%q state=%q err=%v", name, r.Reward, state, err)
		}
	}
}
