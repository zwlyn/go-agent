package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func editArgs(path string, edits ...[2]string) string {
	items := []map[string]string{}
	for _, x := range edits {
		items = append(items, map[string]string{"old_text": x[0], "new_text": x[1]})
	}
	b, _ := json.Marshal(map[string]any{"path": path, "edits": items})
	return string(b)
}

func TestRangeEditLargeCRLFAndConflict(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	root := s.Location.Directory
	path := filepath.Join(root, "large.txt")
	old := "first OLD\r\n" + strings.Repeat("middle\r\n", 24000) + "last OLD\r\n"
	if e = os.WriteFile(path, []byte(old), 0600); e != nil {
		t.Fatal(e)
	}
	c.sessions[s.ID].PermissionMode = modeEdit
	call := testCall("range1", "edit_ranges", editArgs("large.txt", [2]string{"first OLD\n", "first NEW\n"}, [2]string{"last OLD\n", "last NEW\n"}))
	result, d, ev := c.executeRecorded(context.Background(), s.ID, root, call, runtimeTools(modeEdit, false, 65536), uid())
	if d == nil || ev.Status != "finished" || strings.Count(d.Patch, "@@ 原文件第") != 2 {
		t.Fatal(result, d, ev)
	}
	got, _ := os.ReadFile(path)
	want := strings.ReplaceAll(old, "OLD", "NEW")
	if string(got) != want {
		t.Fatal("unexpected modification")
	}
	for _, bad := range []string{editArgs("large.txt", [2]string{"middle", "changed"}), editArgs("large.txt", [2]string{"first NEW", "x"}, [2]string{"NEW\n", "x"}), editArgs("large.txt", [2]string{"first NEW", "x"}, [2]string{"not found", "y"})} {
		out, d, ev := c.executeRecorded(context.Background(), s.ID, root, testCall("bad", "edit_ranges", bad), runtimeTools(modeEdit, false, 65536), uid())
		if ev.Status != "failed" || d != nil {
			t.Fatal(out)
		}
		got, _ = os.ReadFile(path)
		if string(got) != want {
			t.Fatal("partial edit")
		}
	}
	c.sessions[s.ID].PermissionMode = modeAsk
	done := make(chan string, 1)
	go func() {
		r, _, _ := c.executeRecorded(context.Background(), s.ID, root, testCall("race", "edit_ranges", editArgs("large.txt", [2]string{"first NEW", "first approved"})), runtimeTools(modeAsk, false, 65536), uid())
		done <- r
	}()
	var approval string
	waitFor(t, func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		for id, p := range c.pendingPermissions() {
			if p.Action == "edit_ranges" {
				approval = id
				return true
			}
		}
		return false
	})
	external := want + "external\r\n"
	if e = os.WriteFile(path, []byte(external), 0600); e != nil {
		t.Fatal(e)
	}
	c.mu.Lock()
	_ = c.permissions.Resolve(c.pendingPermissions()[approval].SessionID, approval, "once", nil)
	c.mu.Unlock()
	if r := <-done; !strings.Contains(r, "审批后文件变化") {
		t.Fatal(r)
	}
	got, _ = os.ReadFile(path)
	if string(got) != external {
		t.Fatal("stale overwrite")
	}
}

func TestAdvertisedToolValidation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	c.sessions[s.ID].PermissionMode = modeEdit
	for _, args := range []string{`{"path":"bad.txt","content":"bad","unexpected":true}`, `{"path":"bad.txt"}`, `{"path":"bad.txt","content":5}`} {
		r, _, v := c.executeRecorded(context.Background(), s.ID, s.Location.Directory, testCall("bad", "write_file", args), runtimeTools(modeEdit, false, 65536), uid())
		if v.Status != "failed" || !strings.HasPrefix(r, "ERROR:") {
			t.Fatal(r, v)
		}
	}
	if _, e = os.Stat(filepath.Join(s.Location.Directory, "bad.txt")); !os.IsNotExist(e) {
		t.Fatal("invalid tool executed")
	}
	if e = validateAdvertisedCall(testCall("x", "edit_ranges", editArgs("bad.txt", [2]string{"a", "b"})), runtimeTools(modePlan, false, 65536)); e == nil {
		t.Fatal("read-only edit tool exposed")
	}
	if e = validateAdvertisedCall(testCall("x", "edit_ranges", editArgs("bad.txt", [2]string{"a", "b"})), runtimeTools(modeAsk, false, 4096)); e == nil {
		t.Fatal("small-window extension not filtered")
	}
}

func TestToolLogSpillAndIsolation(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	a, b := workflowSession(t, c), workflowSession(t, c)
	x := c.newCommandCapture(a.ID)
	raw := strings.Repeat("A", 9000) + "MIDDLE_EVIDENCE" + strings.Repeat("B", 9000)
	for i := 0; i < len(raw); i += 377 {
		_, _ = x.Write([]byte(raw[i:min(i+377, len(raw))]))
	}
	preview := x.finish()
	if !strings.Contains(preview, "中间输出已省略") || strings.Contains(preview, "MIDDLE_EVIDENCE") || x.stored != int64(len(raw)) {
		t.Fatal(preview, x.stored)
	}
	args := fmt.Sprintf(`{"log_id":%q,"offset":9000,"limit":15}`, x.id)
	got, e := c.readToolLog(context.Background(), a.ID, args)
	if e != nil || !strings.Contains(got, "MIDDLE_EVIDENCE") {
		t.Fatal(got, e)
	}
	if listed, e := c.readToolLog(context.Background(), a.ID, `{}`); e != nil || !strings.Contains(listed, x.id) {
		t.Fatal(listed, e)
	}
	w := httptest.NewRecorder()
	c.route(w, httptest.NewRequest("GET", "/api/session/"+a.ID+"/tool-log/"+x.id, nil))
	if w.Code != 200 || w.Body.String() != raw {
		t.Fatal("download bytes differ")
	}
	request(t, c, "GET", "/api/session/"+b.ID+"/tool-log/"+x.id, nil, 404)
	if _, e = c.readToolLog(context.Background(), b.ID, args); e == nil {
		t.Fatal("cross chat log read")
	}
	if _, e = c.readToolLog(context.Background(), a.ID, `{"log_id":"../models.json"}`); e == nil {
		t.Fatal("path accepted")
	}
	restored, e := NewCore(c.root)
	if e != nil {
		t.Fatal(e)
	}
	defer restored.Close()
	if got, e = restored.readToolLog(context.Background(), a.ID, args); e != nil || !strings.Contains(got, "MIDDLE_EVIDENCE") {
		t.Fatal(got, e)
	}
	y := c.newCommandCapture(a.ID)
	y.limit = 5
	_, _ = y.Write([]byte("123456789"))
	if out := y.finish(); !strings.Contains(out, "日志不完整") || y.stored != 5 {
		t.Fatal(out)
	}
	// A short output spanning multiple writes must not duplicate or omit bytes.
	z := &commandCapture{}
	_, _ = z.Write([]byte(strings.Repeat("q", 5000)))
	_, _ = z.Write([]byte("xyz"))
	if !strings.HasPrefix(z.finish(), strings.Repeat("q", 5000)+"xyz") {
		t.Fatal("short output reconstruction")
	}
}

func TestVerificationRealCommandAndReview(t *testing.T) {
	for _, scenario := range []string{"pass", "forged", "no_command", "repair"} {
		t.Run(scenario, func(t *testing.T) {
			var builds, reviews atomic.Int32
			exe, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			args, _ := json.Marshal(map[string]any{"program": exe, "args": []string{"-test.run=^TestCommandHelper$"}})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Messages []ChatMessage    `json:"messages"`
					Tools    []map[string]any `json:"tools"`
				}
				if e := json.NewDecoder(r.Body).Decode(&req); e != nil {
					t.Error(e)
					w.WriteHeader(400)
					return
				}
				if strings.Contains(req.Messages[0].Content, "skeptical independent reviewer") {
					n := reviews.Add(1)
					if len(req.Tools) != 0 || len(req.Messages) != 2 || strings.Contains(req.Messages[1].Content, "BUILDER_SELF_CLAIM") {
						t.Error("review not fresh or tool-free")
					}
					var packet struct {
						Task     string         `json:"task"`
						Evidence []ToolEvidence `json:"evidence"`
						Required string         `json:"required_command_evidence_id"`
					}
					if e := json.Unmarshal([]byte(req.Messages[1].Content), &packet); e != nil {
						t.Error(e)
					}
					if packet.Task != "verify this task" || packet.Required == "" {
						t.Error("missing task or command ID")
					}
					found := false
					for _, ev := range packet.Evidence {
						if ev.ID == packet.Required && ev.ExitCode != nil && *ev.ExitCode == 0 && strings.Contains(ev.Output, "studio-command-output") && ev.LogID != "" {
							found = true
						}
					}
					if !found {
						t.Error("missing actual command evidence")
					}
					verdict := "PASS"
					id := packet.Required
					if scenario == "forged" {
						id = "fake"
					}
					if scenario == "repair" && n == 1 {
						verdict = "NEEDS_WORK"
					}
					b, _ := json.Marshal(reviewVerdict{Verdict: verdict, Evidence: []string{id}, Reason: "check actual evidence"})
					answer(w, string(b))
					return
				}
				n := builds.Add(1)
				if n == 1 || scenario == "repair" && n == 3 {
					calls := []ToolCall{testCall(fmt.Sprint(n, "todo"), "todowrite", `{"todos":[{"content":"verify","status":"completed"}]}`)}
					if scenario != "no_command" {
						calls = append(calls, testCall(fmt.Sprint(n, "command"), "run_command", string(args)))
					}
					answer(w, "", calls...)
					return
				}
				answer(w, "BUILDER_SELF_CLAIM")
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
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "verify", "maxRounds": 12}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": "verify this task"}, 200)
			runFinished(t, c, s.ID)
			got := c.sessions[s.ID]
			want := "succeeded"
			if scenario == "forged" || scenario == "no_command" {
				want = "failed"
			}
			if got.LastState != want {
				t.Fatalf("state %s want %s; messages=%+v", got.LastState, want, got.Messages)
			}
			if scenario == "no_command" && reviews.Load() != 0 || scenario == "pass" && reviews.Load() != 1 || scenario == "forged" && reviews.Load() != 3 || scenario == "repair" && reviews.Load() != 2 {
				t.Fatal("review count", reviews.Load())
			}
			if scenario == "pass" {
				found := false
				for _, m := range got.Messages {
					for _, p := range m.Content {
						if p.Name == "run_command" {
							st := p.State.(map[string]string)
							found = st["exitCode"] == "0" && st["toolCallID"] != "" && st["evidenceID"] != "" && st["logID"] != ""
						}
					}
				}
				if !found {
					t.Fatal("missing persisted tool metadata")
				}
			}
		})
	}
}

func TestVerificationGateInvalidation(t *testing.T) {
	z := 0
	one := 1
	good := ToolEvidence{ID: "good", Tool: "run_command", Status: "finished", ExitCode: &z}
	for _, bad := range []ToolEvidence{{Tool: "edit_ranges", Status: "finished"}, {Tool: "run_command", Status: "failed", ExitCode: &one}, {Tool: "run_command", Status: "finished", Output: "退出码 0"}} {
		if verificationCommand([]ToolEvidence{good, bad}) != "" {
			t.Fatal("stale or fake evidence accepted", bad)
		}
	}
}
