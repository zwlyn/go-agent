package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"opencode-studio/internal/runcontrol"
)

func contract127Prompt(t *testing.T, spec any) string {
	t.Helper()
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	return contractStart + string(raw) + contractEnd + "\nComplete the declared task."
}

func Test127ContractBoundaries(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source.ini"), []byte("序号=保留\r\nCLIENT_CODE=000Ab-C9\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	spec := taskContractSpec{Checks: []taskCheckSpec{{Kind: "extract_field", Path: "deliver/code.txt", Source: "source.ini", Key: "CLIENT_CODE", Suffix: "\n"}, {Kind: "unchanged", Path: "source.ini"}, {Kind: "absent", Path: "scratch.txt"}}}
	ct, err := newTaskContract(root, contract127Prompt(t, spec))
	if err != nil {
		t.Fatal(err)
	}
	if allContractChecksPass(ct.check(root)) {
		t.Fatal("missing deliverable passed")
	}
	if err = os.Mkdir(filepath.Join(root, "deliver"), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "deliver", "code.txt")
	if err = os.WriteFile(target, []byte("000ab-C9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if allContractChecksPass(ct.check(root)) {
		t.Fatal("wrong case passed")
	}
	if err = os.WriteFile(target, []byte("000Ab-C9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !allContractChecksPass(ct.check(root)) {
		t.Fatal("correct contract rejected")
	}
	if err = os.WriteFile(filepath.Join(root, "scratch.txt"), []byte("unwanted"), 0600); err != nil {
		t.Fatal(err)
	}
	if allContractChecksPass(ct.check(root)) {
		t.Fatal("forbidden file passed")
	}
	if err = os.Remove(filepath.Join(root, "scratch.txt")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "source.ini"), []byte("CLIENT_CODE=000Ab-C9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if allContractChecksPass(ct.check(root)) {
		t.Fatal("modified source passed")
	}
	if allContractChecksPass(ct.check(t.TempDir())) {
		t.Fatal("workspace change passed")
	}
	if got, e := newTaskContract(root, "Please summarize this example: "+contract127Prompt(t, spec)); e != nil || got != nil {
		t.Fatal("embedded instruction activated contract")
	}
	for _, p := range []string{"../outside.txt", "/tmp/outside", ".git/HEAD", "x/../code.txt"} {
		bad := taskContractSpec{Checks: []taskCheckSpec{{Kind: "file_equals", Path: p, Content: str127("x")}}}
		if _, e := newTaskContract(root, contract127Prompt(t, bad)); e == nil {
			t.Errorf("invalid path accepted: %s", p)
		}
	}
	if _, e := newTaskContract(root, contract127Prompt(t, map[string]any{"checks": []any{map[string]any{"kind": "file_equals", "path": "ok.txt", "content": "x", "execute": "never"}}})); e == nil {
		t.Fatal("unknown field accepted")
	}
	if _, e := extractContractField("X=a\nX=b\n", "X"); e == nil {
		t.Fatal("ambiguous source accepted")
	}
	if err = os.Remove(target); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "code.txt")
	if err = os.WriteFile(outside, []byte("000Ab-C9\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, target); err == nil && allContractChecksPass(ct.check(root)) {
		t.Fatal("external symlink passed")
	}
}
func str127(v string) *string { return &v }

func Test127ExplicitContractRuntime(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required")
	}
	exactCode := "from pathlib import Path; assert Path('deliver.txt').read_text() == '00aZ-872\\n'"
	for _, scenario := range []struct {
		name  string
		good  bool
		steps []string
	}{
		{"exact_command", true, []string{"write", "test", "done"}},
		{"unrelated_success_with_correct_artifact", false, []string{"write", "dummy", "done"}},
		{"post_validation_mutation", false, []string{"write", "test", "edit", "done"}},
		{"revalidate_after_edit", true, []string{"write", "test", "edit", "test", "done"}},
		{"wrong_content", false, []string{"wrong", "dummy", "done"}},
		{"failed_write_other_target", false, []string{"write", "fail_other", "test", "done"}},
		{"retry_same_write_target", true, []string{"write", "fail_other", "fix_other", "test", "done"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var n atomic.Int32
			call := func(id, name string, args any) ToolCall {
				b, _ := json.Marshal(args)
				return testCall(id, name, string(b))
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				k := int(n.Add(1))
				step := "done"
				if k <= len(scenario.steps) {
					step = scenario.steps[k-1]
				}
				id := fmt.Sprint(k)
				cmd := func(code string) ToolCall {
					return call(id, "run_command", map[string]any{"program": py, "args": []string{"-c", code}})
				}
				switch step {
				case "write", "wrong":
					value := "00aZ-872\n"
					if step == "wrong" {
						value = "00AZ-872\n"
					}
					answer(w, "", call(id+"w", "write_file", map[string]string{"path": "deliver.txt", "content": value}), call(id+"t", "todowrite", map[string]any{"todos": []map[string]string{{"content": "deliver verified result", "status": "completed"}}}))
				case "test":
					answer(w, "", cmd(exactCode))
				case "dummy":
					answer(w, "", cmd("print('unrelated success')"))
				case "edit":
					answer(w, "", call(id, "write_file", map[string]string{"path": "unrelated.txt", "content": "post-test edit"}))
				case "fail_other":
					answer(w, "", call(id, "edit_file", map[string]string{"path": "notes.txt", "old_text": "missing", "new_text": "new"}))
				case "fix_other":
					answer(w, "", call(id, "edit_file", map[string]string{"path": "notes.txt", "old_text": "original", "new_text": "new"}))
				default:
					answer(w, "Task complete.")
				}
			}))
			defer srv.Close()
			c, e := NewCore(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := runtimeSession(t, c, srv.URL)
			root := s.Location.Directory
			if e = os.WriteFile(filepath.Join(root, "notes.txt"), []byte("original"), 0600); e != nil {
				t.Fatal(e)
			}
			base := "/api/session/" + s.ID
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 16, "taskMinutes": 1, "commandSeconds": 10}, 200)
			prompt := contract127Prompt(t, taskContractSpec{Checks: []taskCheckSpec{{Kind: "file_equals", Path: "deliver.txt", Content: str127("00aZ-872\n")}}, RequiredCommand: &taskCommandSpec{Program: py, Args: []string{"-c", exactCode}}})
			request(t, c, "POST", base+"/prompt", map[string]string{"text": prompt}, 200)
			runFinished(t, c, s.ID)
			c.mu.Lock()
			state := c.sessions[s.ID].LastState
			progress := c.sessions[s.ID].Task.Progress
			c.mu.Unlock()
			if (state == "succeeded") != scenario.good {
				t.Fatalf("expected completion=%t got %s; progress=%+v", scenario.good, state, progress)
			}
			got, e := os.ReadFile(filepath.Join(root, "deliver.txt"))
			if e != nil {
				t.Fatal(e)
			}
			if scenario.name != "wrong_content" && string(got) != "00aZ-872\n" {
				t.Fatal("oracle failed", string(got))
			}
			if scenario.good {
				if len(progress.Acceptance) != 2 || !allContractChecksPass(progress.Acceptance) || progress.Acceptance[1].EvidenceID == "" {
					t.Fatal("missing executor evidence", progress)
				}
			}
			if strings.Contains(scenario.name, "failed_write_other") && len(progress.Failures) == 0 {
				t.Fatal("unrelated command incorrectly cleared file failure")
			}
			t.Logf("CONTRACT127 case=%s state=%s requests=%d", scenario.name, state, n.Load())
		})
	}
}

func Test127ScopedRecoveryIdentity(t *testing.T) {
	root := t.TempDir()
	mk := func(path string) ToolCall {
		return testCall("id", "edit_file", fmt.Sprintf(`{"path":%q,"old_text":"x","new_text":"y"}`, path))
	}
	x := runcontrol.NewExecution(false)
	a, al, _ := runtimeRecoveryScope(mk("a.txt"), root, ToolEvidence{Status: "failed"})
	b, bl, ok := runtimeRecoveryScope(mk("b.txt"), root, ToolEvidence{Status: "finished"})
	x.ObserveScoped("edit_file", "failed", "A", true, a, al, false)
	x.ObserveScoped("edit_file", "finished", "B", true, b, bl, ok)
	if x.Assess("done", nil, "").Ready {
		t.Fatal("different target resolved failure")
	}
	a2, a2l, ok := runtimeRecoveryScope(mk("a.txt"), root, ToolEvidence{Status: "finished"})
	x.ObserveScoped("edit_file", "finished", "C", true, a2, a2l, ok)
	if !x.Assess("done", nil, "").Ready {
		t.Fatal("same target repair rejected")
	}
}
