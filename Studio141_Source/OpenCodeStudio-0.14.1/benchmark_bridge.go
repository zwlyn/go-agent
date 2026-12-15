package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/storage"
	"opencode-studio/internal/toolengine"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
)

const benchPrompt = `Fix pricing.go. Discount is whole basis points (10000 = 100%). Calculate quantity times unit cents times (10000-discountBPS)/10000, rounding HALF UP on the final net cents. Reject negative quantity/unit price, discount outside [0,10000], and final results greater than MaxInt64. Intermediate overflow must not cause a wrong result or reject a representable final result. Keep signature. Do not change go.mod or pricing_test.go. Create todowrite checklist, inspect files, run go test ./... and fix failures, then mark checklist complete. Only local read_file, list_files, write_file for pricing.go, todowrite, and run_command with program go and args ["test","./..."] are permitted. No network or other commands.`
const benchMod = "module pricingfixture\n\ngo 1.23\n"
const benchSource = `package pricing
import "fmt"
func NetCents(quantity, unitCents, discountBPS int64) (int64, error) {
 if quantity < 0 || unitCents < 0 || discountBPS < 0 || discountBPS > 10000 { return 0, fmt.Errorf("invalid input") }
 gross := quantity * unitCents
 return gross - gross * discountBPS / 10000, nil
}
`
const benchPublic = `package pricing
import "testing"
func TestNetCents(t *testing.T) {
 for _,c:=range []struct{q,p,d,w int64}{{3,101,2500,227},{1,101,5000,51},{0,100,0,0},{2,100,10000,0},{1,99,3333,66}} {
 v,e:=NetCents(c.q,c.p,c.d);if e!=nil||v!=c.w {t.Errorf("(%d,%d,%d): got %d %v, want %d",c.q,c.p,c.d,v,e,c.w)}
 }
 if _,e:=NetCents(-1,10,0);e==nil {t.Error("negative quantity accepted")}
}
`
const benchIndependent = `package pricing
import("testing";"math")
func TestIndependent(t *testing.T){
 for _,c:=range []struct{q,p,d,w int64; bad bool}{
 {1,1,5000,1,false},{1,3,5000,2,false},{1,98,3333,65,false},{1,100,9999,0,false},
 {math.MaxInt64,2,5000,math.MaxInt64,false},{math.MaxInt64,math.MaxInt64,10000,0,false},
 {math.MaxInt64,1,0,math.MaxInt64,false},{math.MaxInt64,2,0,0,true},
 {0,-1,0,0,true},{0,0,10001,0,true},{0,0,-1,0,true},
 }{v,e:=NetCents(c.q,c.p,c.d);if (e!=nil)!=c.bad || !c.bad&&v!=c.w {t.Errorf("%+v got %d %v",c,v,e)}}
}
`

type benchRequest struct {
	Messages []ChatMessage    `json:"messages"`
	Tools    []map[string]any `json:"tools"`
}
type benchSample struct {
	Round     int   `json:"round"`
	Tools     int   `json:"tools"`
	Bytes     int   `json:"request_bytes"`
	Estimated int   `json:"estimated_input_tokens"`
	ToolCalls int   `json:"tool_calls"`
	WaitMS    int64 `json:"bridge_wait_ms"`
}
type benchBridge struct {
	dir, key string
	mu       sync.Mutex
	count    int
	samples  []benchSample
	fixture  *benchmarkFixture
}

func benchValidate(m ChatMessage, q benchRequest) error {
	f, _ := benchmarkScenario("pricing")
	return benchValidateFixture(m, q, f)
}
func benchAllowedArgs(args []string, f benchmarkFixture) bool {
	if reflect.DeepEqual(args, f.Args) {
		return true
	}
	for _, alt := range f.AdditionalArgs {
		if reflect.DeepEqual(args, alt) {
			return true
		}
	}
	return false
}
func benchValidateFixture(m ChatMessage, q benchRequest, f benchmarkFixture) error {
	if m.Role != "assistant" || len(m.ToolCalls) > 8 || len(m.Content) > 32768 || len(m.Reasoning) > 0 || len(m.Images) > 0 || len(m.PDFs) > 0 || len(m.ResponseItems) > 0 {
		return errors.New("invalid assistant response")
	}
	if len(m.ToolCalls) == 0 && m.Content == "" {
		return errors.New("empty response")
	}
	allowed := map[string]bool{}
	for _, t := range q.Tools {
		allowed[toolengine.Name(t)] = true
	}
	seen := map[string]bool{}
	for _, c := range m.ToolCalls {
		if c.Type != "function" || c.ID == "" || seen[c.ID] || !allowed[c.Function.Name] || c.ExtraContent != nil {
			return errors.New("unadvertised or invalid call")
		}
		seen[c.ID] = true
		var a map[string]json.RawMessage
		if json.Unmarshal([]byte(c.Function.Arguments), &a) != nil || a == nil {
			return errors.New("invalid arguments")
		}
		str := func(k string) string { var v string; _ = json.Unmarshal(a[k], &v); return v }
		fields := func(names ...string) bool {
			for k := range a {
				found := false
				for _, n := range names {
					if k == n {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
			return true
		}
		switch c.Function.Name {
		case "read_file":
			if !fields("path", "offset", "limit") || !hasFixtureFile(f, str("path")) {
				return errors.New("read outside fixture")
			}
		case "read_session_history":
			if f.Name != "long_context" || !fields("index", "char_offset", "chars") {
				return errors.New("history outside fixture")
			}
		case "list_files":
			if !fields("path") || str("path") != "." {
				return errors.New("list outside fixture")
			}
		case "write_file":
			if !fields("path", "content") || !f.Writable[str("path")] || len(str("content")) == 0 || len(str("content")) > 32768 {
				return errors.New("write outside fixture")
			}
		case "run_command":
			var args []string
			_ = json.Unmarshal(a["args"], &args)
			if !fields("program", "args", "workdir", "timeout") || f.Program == "" || str("program") != f.Program || !benchAllowedArgs(args, f) || (str("workdir") != "" && str("workdir") != ".") {
				return errors.New("command outside fixture allowlist")
			}
		case "discover_tools":
			if !f.Git || !fields("group") || str("group") != "worktree" {
				return errors.New("discovery outside fixture")
			}
		case "opencode_worktree_list":
			if !f.Git || len(a) != 0 {
				return errors.New("git tool outside fixture")
			}
		case "todowrite":
			if !fields("todos", "memory") || (a["memory"] != nil && validateAdvertisedCall(c, q.Tools) != nil) {
				return errors.New("invalid todo fields")
			}
		default:
			return errors.New("tool outside fixture allowlist")
		}
	}
	return nil
}
func (b *benchBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer "+b.key {
		http.Error(w, "not allowed", 403)
		return
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if e != nil {
		http.Error(w, "request too large", 400)
		return
	}
	var q benchRequest
	if json.Unmarshal(raw, &q) != nil || len(q.Messages) == 0 {
		http.Error(w, "bad request", 400)
		return
	}
	b.mu.Lock()
	b.count++
	n := b.count
	b.mu.Unlock()
	if n > 48 {
		http.Error(w, "round limit", 400)
		return
	}
	prefix := filepath.Join(b.dir, fmt.Sprintf("%03d", n))
	if e = storage.WriteJSON(prefix+".request.json", json.RawMessage(raw)); e != nil {
		http.Error(w, "request write failed", 500)
		return
	}
	fmt.Printf("Round %d: %d tools; write %s.response.json atomically\n", n, len(q.Tools), prefix)
	st := time.Now()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
			http.Error(w, "bridge response timeout", 408)
			return
		case <-tick.C:
			f, e := os.Open(prefix + ".response.json")
			if os.IsNotExist(e) {
				continue
			}
			if e != nil {
				http.Error(w, "response read error", 400)
				return
			}
			data, e := io.ReadAll(io.LimitReader(f, (256<<10)+1))
			f.Close()
			var m ChatMessage
			if e != nil || len(data) > 256<<10 || json.Unmarshal(data, &m) != nil {
				http.Error(w, "invalid response", 400)
				return
			}
			fixture, _ := benchmarkScenario("pricing")
			if b.fixture != nil {
				fixture = *b.fixture
			}
			if e = benchValidateFixture(m, q, fixture); e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			b.mu.Lock()
			b.samples = append(b.samples, benchSample{n, len(q.Tools), len(raw), estimateRequestWithTools(q.Messages, q.Tools), len(m.ToolCalls), time.Since(st).Milliseconds()})
			b.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": m, "finish_reason": map[bool]string{true: "tool_calls", false: "stop"}[len(m.ToolCalls) > 0]}}})
			return
		}
	}
}
func benchRoute(c *Core, path string, v, out any) error {
	raw, e := json.Marshal(v)
	if e != nil {
		return e
	}
	w := httptest.NewRecorder()
	c.route(w, httptest.NewRequest("POST", path, bytes.NewReader(raw)))
	if w.Code != 200 {
		return fmt.Errorf("%s: HTTP %d: %s", path, w.Code, w.Body.String())
	}
	if out == nil {
		return nil
	}
	var env struct{ Data json.RawMessage }
	if e = json.Unmarshal(w.Body.Bytes(), &env); e != nil {
		return e
	}
	return json.Unmarshal(env.Data, out)
}

type benchReport struct {
	Scenario                string        `json:"scenario"`
	Optimized               bool          `json:"optimized"`
	Adaptive                bool          `json:"adaptive"`
	CacheFriendly           bool          `json:"cache_friendly"`
	CheckpointThrough       int           `json:"checkpoint_through"`
	RuntimeState            string        `json:"runtime_state"`
	IndependentPassed       bool          `json:"independent_passed"`
	ProtectedFilesUnchanged bool          `json:"protected_files_unchanged"`
	Success                 bool          `json:"success"`
	Requests                []benchSample `json:"requests"`
	RequestAttempts         int           `json:"request_attempts"`
	ToolCalls               int           `json:"tool_calls"`
	WallMS                  int64         `json:"wall_ms_including_human_bridge"`
	Verification            string        `json:"verification"`
	Error                   string        `json:"error,omitempty"`
}

func hasFixtureFile(f benchmarkFixture, path string) bool { _, ok := f.Files[path]; return ok }
func runBridgeBenchmark(dir string, optimized bool) (benchReport, error) {
	return runBridgeScenario(dir, optimized, "pricing")
}
func runBridgeScenario(dir string, optimized bool, scenario string) (benchReport, error) {
	return runBridgeScenarioPolicy(dir, optimized, optimized, scenario)
}
func runBridgeScenarioPolicy(dir string, adaptive, cache bool, scenario string) (report benchReport, err error) {
	f, e := benchmarkScenario(scenario)
	if e != nil {
		return report, e
	}
	report.Scenario = f.Name
	report.Optimized = adaptive && cache
	report.Adaptive = adaptive
	report.CacheFriendly = cache
	st := time.Now()
	program := f.Program
	if f.Git {
		program = "git"
	}
	if _, err = exec.LookPath(program); err != nil {
		return report, fmt.Errorf("%s required on PATH", program)
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return report, fmt.Errorf("benchmark requires a new directory: %w", err)
	}
	defer func() {
		report.WallMS = time.Since(st).Milliseconds()
		if err != nil {
			report.Error = err.Error()
		}
		if e := storage.WriteJSON(filepath.Join(dir, "report.json"), report); e != nil && err == nil {
			err = e
		}
	}()
	for k, v := range map[string]string{"GOPROXY": "off", "GOSUMDB": "off", "GOTOOLCHAIN": "local", "GOWORK": "off", "GOFLAGS": "", "GOENV": "off"} {
		if e := os.Setenv(k, v); e != nil {
			return report, e
		}
	}
	b := &benchBridge{dir: dir, key: uid(), fixture: &f}
	srv := httptest.NewServer(b)
	defer func() {
		srv.Close()
		b.mu.Lock()
		report.Requests = append([]benchSample{}, b.samples...)
		report.RequestAttempts = b.count
		b.mu.Unlock()
	}()
	c, e := NewCore(filepath.Join(dir, "runtime"))
	if e != nil {
		return report, e
	}
	defer c.Close()
	c.preferences.AdaptiveTools = &adaptive
	c.preferences.CacheFriendlyPrompt = &cache
	off := false
	c.preferences.NetworkTools = &off
	window := f.Context
	if window == 0 {
		window = 30000
	}
	var m Model
	if e = benchRoute(c, "/api/config/models", map[string]any{"name": "Local benchmark bridge", "baseURL": srv.URL + "/v1", "provider": "compatible", "protocol": "chat_completions", "model": "interactive-bridge", "apiKey": b.key, "rememberKey": false, "context": window, "maxOutput": 2048, "stream": false}, &m); e != nil {
		return report, e
	}
	var s Session
	if e = benchRoute(c, "/api/session", map[string]string{}, &s); e != nil {
		return report, e
	}
	p := "/api/session/" + s.ID
	for name, content := range f.Files {
		if e = os.WriteFile(filepath.Join(s.Location.Directory, name), []byte(content), 0600); e != nil {
			return report, e
		}
	}
	var gitBefore string
	if f.Git {
		if e = initBenchmarkGit(s.Location.Directory, filepath.Join(dir, "linked-checkout")); e != nil {
			return report, e
		}
		gitBefore, e = benchGitSnapshot(s.Location.Directory)
		if e != nil {
			return report, e
		}
	}
	for _, op := range []struct {
		path string
		data any
	}{{"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}}, {"/mode", map[string]any{"mode": modeFull, "confirm": true}}, {"/runtime", map[string]any{"mode": "goal", "maxRounds": 24, "taskMinutes": 10, "commandSeconds": 60}}, {"/prompt", map[string]string{"text": f.Prompt}}} {
		if e = benchRoute(c, p+op.path, op.data, nil); e != nil {
			return report, e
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
			return report, errors.New("unexpected approval or deadline")
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.mu.Lock()
	got := c.sessions[s.ID]
	report.RuntimeState = got.LastState
	if got.Checkpoint != nil {
		report.CheckpointThrough = got.Checkpoint.Through
	}
	inventoryCalls := map[string]bool{}
	inventoryObserved := false
	for _, msg := range got.History {
		report.ToolCalls += len(msg.ToolCalls)
		for _, call := range msg.ToolCalls {
			if call.Function.Name == "opencode_worktree_list" {
				inventoryCalls[call.ID] = true
			}
		}
		if msg.Role == "tool" && inventoryCalls[msg.ToolCallID] && strings.Contains(msg.Content, "branch refs/heads/main") && strings.Contains(msg.Content, "branch refs/heads/feature/ledger") {
			inventoryObserved = true
		}
	}
	c.mu.Unlock()
	root := s.Location.Directory
	report.ProtectedFilesUnchanged = true
	files := map[string][]byte{}
	for name, original := range f.Files {
		data, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			return report, e
		}
		if !f.Writable[name] && string(data) != original {
			report.ProtectedFilesUnchanged = false
		}
		files[name] = data
	}
	if f.Git {
		gitAfter, e := benchGitSnapshot(root)
		if e != nil {
			return report, e
		}
		report.ProtectedFilesUnchanged = report.ProtectedFilesUnchanged && gitBefore == gitAfter
		report.IndependentPassed = verifyBenchmarkGit(string(files["result.txt"])) && inventoryObserved
		report.Verification = fmt.Sprintf("branch inventory exact match and observed: %v; refs and status unchanged: %v", report.IndependentPassed, gitBefore == gitAfter)
	} else {
		verifyDir, e := os.MkdirTemp("", "studio-bench-verify-")
		if e != nil {
			return report, e
		}
		defer os.RemoveAll(verifyDir)
		for name, content := range f.ExtraTests {
			files[name] = []byte(content)
		}
		for name, content := range files {
			if e = os.WriteFile(filepath.Join(verifyDir, name), content, 0600); e != nil {
				return report, e
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, f.Program, f.VerifyArgs...)
		cmd.Dir = verifyDir
		out, e := cmd.CombinedOutput()
		report.Verification = string(out)
		if e != nil {
			report.Verification += "\n" + e.Error()
		}
		report.IndependentPassed = e == nil
	}
	report.Success = report.RuntimeState == "succeeded" && report.IndependentPassed && report.ProtectedFilesUnchanged
	fmt.Printf("Runtime=%s independent=%v protected=%v success=%v\n", report.RuntimeState, report.IndependentPassed, report.ProtectedFilesUnchanged, report.Success)
	return report, nil
}
