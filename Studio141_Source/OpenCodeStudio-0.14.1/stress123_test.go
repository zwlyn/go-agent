package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"opencode-studio/internal/runcontrol"
	"opencode-studio/internal/toolengine"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func Test123EquivalentGoRecoveryIdentity(t *testing.T) {
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Skip("Go unavailable")
	}
	if !filepath.IsAbs(goPath) {
		t.Skip("Go path not absolute")
	}
	dir := t.TempDir()
	original := []string{"test", "./..."}
	fresh := []string{"test", "-count=1", "./..."}
	oldScope := "run_command:" + commandRecoveryIdentity("run_command", goPath, original, dir)
	freshScope := "run_command:" + commandRecoveryIdentity("run_command", goPath, fresh, dir)
	aliases := freshGoTestAliases(goPath, fresh, dir)
	if len(aliases) != 1 || aliases[0] != oldScope {
		t.Fatal(aliases)
	}
	for _, tc := range []struct {
		program string
		args    []string
		dir     string
	}{{goPath, original, dir}, {goPath, []string{"test", "-count=1", "./other"}, dir}, {goPath, []string{"test", "-count=1", "-run=NoTests", "./..."}, dir}, {goPath, []string{"test", "-count=1", "-race", "./..."}, dir}, {filepath.Join(dir, "go"), fresh, dir}} {
		if a := freshGoTestAliases(tc.program, tc.args, tc.dir); len(a) != 0 {
			t.Fatalf("unsafe alias %v", a)
		}
	}
	different := freshGoTestAliases(goPath, fresh, filepath.Join(dir, "other"))
	if len(different) != 1 || different[0] == oldScope {
		t.Fatal("cwd alias collision")
	}
	x := runcontrol.NewExecution(false)
	x.ObserveScoped("run_command", "failed", "bad1", true, oldScope, "original", false)
	x.ObserveScoped("run_command", "failed", "bad2", true, freshScope, "fresh", false)
	x.ObserveScoped("run_command", "finished", "ok", true, oldScope, "original", true)
	if x.FailureHint() == "" || !strings.Contains(x.FailureHint(), "fresh") {
		t.Fatal("cached command cleared stricter failure")
	}
	x.ObserveScoped("run_command", "finished", "ok2", true, freshScope, "fresh", true)
	x.ResolveEquivalent(aliases[0])
	if x.FailureHint() != "" {
		t.Fatal(x.FailureHint())
	}
}

func Test123FreshGoCommandRealRuntime(t *testing.T) {
	if _, e := exec.LookPath("go"); e != nil {
		t.Skip("Go unavailable")
	}
	var rounds atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch rounds.Add(1) {
		case 1:
			answer(w, "", testCall("first", "run_command", `{"program":"go","args":["test","./..."]}`))
		case 2:
			answer(w, "", testCall("repair", "write_file", `{"path":"value.go","content":"package f\nfunc Value() int { return 2 }\n"}`), testCall("fresh", "run_command", `{"program":"go","args":["test","-count=1","./..."]}`))
		default:
			answer(w, "The fresh test passed.")
		}
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	for n, v := range map[string]string{"go.mod": "module fixture\n\ngo 1.23\n", "value.go": "package f\nfunc Value() int {return 1}\n", "value_test.go": "package f\nimport \"testing\"\nfunc TestValue(t *testing.T){if Value()!=2 {t.Fatal(Value())}}\n"} {
		if e = os.WriteFile(filepath.Join(s.Location.Directory, n), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	base := "/api/session/" + s.ID
	request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	request(t, c, "POST", base+"/prompt", map[string]string{"text": "repair and verify"}, 200)
	runFinished(t, c, s.ID)
	if v := c.sessions[s.ID]; v.LastState != "succeeded" || rounds.Load() != 3 {
		t.Fatalf("state=%s rounds=%d", v.LastState, rounds.Load())
	}
	var codes []string
	for _, m := range c.sessions[s.ID].Messages {
		for _, p := range m.Content {
			if p.Name == "run_command" {
				if st, ok := p.State.(map[string]string); ok {
					codes = append(codes, st["exitCode"])
				}
			}
		}
	}
	if strings.Join(codes, ",") != "1,0" {
		t.Fatal(codes)
	}
}

func Test123SmallWindowHistory(t *testing.T) {
	t.Run("normal_budget", func(t *testing.T) { test123SmallWindowHistory(t, false) })
	t.Run("forced_pressure", func(t *testing.T) { test123SmallWindowHistory(t, true) })
}

func test123SmallWindowHistory(t *testing.T, forcedPressure bool) {
	var main, summaries atomic.Int32
	var found atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q benchRequest
		if e := json.NewDecoder(r.Body).Decode(&q); e != nil {
			t.Error(e)
			w.WriteHeader(400)
			return
		}
		if len(q.Tools) == 0 {
			summaries.Add(1)
			answer(w, "Inspect documents; original source retained; recover exact history where needed.")
			return
		}
		if estimateRequestWithTools(q.Messages, q.Tools) > 10500 {
			t.Error("small-window input exceeded reserve")
		}
		if !has120(q.Tools, "read_session_history") {
			t.Error("history reader missing at 14k window")
		}
		if !safeCheckpointBoundary(q.Messages, len(q.Messages)) {
			t.Error("invalid tool pairs")
		}
		k := main.Add(1)
		if k <= 3 {
			answer(w, "", testCall(fmt.Sprint(k), "read_file", fmt.Sprintf(`{"path":"f%d.txt"}`, k)))
			return
		}
		if k == 4 {
			answer(w, "", testCall("recover", "read_session_history", `{"index":3,"char_offset":5000,"chars":1500}`))
			return
		}
		if strings.Contains(q.Messages[len(q.Messages)-1].Content, "EXACT-MIDDLE-00017") {
			found.Store(true)
		}
		answer(w, "Recovered the original identifier.")
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := runtimeSession(t, c, srv.URL)
	c.mu.Lock()
	m := c.models[c.sessions[s.ID].Model.ID]
	m.Context = 14000
	m.MaxOutput = 2048
	if forcedPressure {
		c.preferences.CompactionBuffer = 40
	}
	c.models[m.ID] = m
	c.mu.Unlock()
	for i := 1; i <= 3; i++ {
		var b strings.Builder
		for j := 0; j < 100; j++ {
			fmt.Fprintln(&b, strings.Repeat("x", 125))
			if i == 1 && j == 43 {
				fmt.Fprintln(&b, "EXACT-MIDDLE-00017")
			}
		}
		if e = os.WriteFile(filepath.Join(s.Location.Directory, fmt.Sprintf("f%d.txt", i)), []byte(b.String()), 0600); e != nil {
			t.Fatal(e)
		}
	}
	request(t, c, "POST", "/api/session/"+s.ID+"/prompt", map[string]string{"text": "Inspect three files then recover the exact first-file middle identifier from history."}, 200)
	runFinished(t, c, s.ID)
	v := c.sessions[s.ID]
	if v.LastState != "succeeded" || main.Load() != 5 || !found.Load() || !strings.Contains(v.History[2].Content, "EXACT-MIDDLE-00017") {
		t.Fatalf("state=%s main=%d summaries=%d cp=%v recovered=%v", v.LastState, main.Load(), summaries.Load(), v.Checkpoint != nil, found.Load())
	}
	through := 0
	if v.Checkpoint != nil {
		through = v.Checkpoint.Through
		if !validCheckpoint(v.Checkpoint, v.History, m) {
			t.Fatal("invalid checkpoint")
		}
	}
	if forcedPressure && (summaries.Load() == 0 || through == 0) {
		t.Fatal("forced pressure did not exercise compaction")
	}
	if !forcedPressure && summaries.Load() != 0 {
		t.Fatal("avoidable summary request")
	}
	t.Logf("main=%d summaries=%d checkpoint=%d exact=%v", main.Load(), summaries.Load(), through, found.Load())
}

func Test123SpecificCheckoutPreload(t *testing.T) {
	for _, tc := range []struct {
		task string
		want bool
	}{{"Inspect linked checkouts with dedicated checkout-inventory", true}, {"查看关联检出", true}, {"修复 Java 代码", false}, {"inspect project", false}} {
		a := newAdaptiveCatalog()
		a.seed(tc.task)
		defs, _, _ := a.project(runtimeTools(modeFull, false, 30000, false), nil)
		if has120(defs, "opencode_worktree_list") != tc.want {
			t.Fatal(tc.task)
		}
		// Read-only permission mode continues to control the actual catalog.
		defs, _, _ = a.project(runtimeTools(modeRead, false, 30000, false), nil)
		for _, d := range defs {
			if toolengine.Name(d) == "opencode_worktree_remove" {
				t.Fatal("write tool exposed to read-only")
			}
		}
	}
}
