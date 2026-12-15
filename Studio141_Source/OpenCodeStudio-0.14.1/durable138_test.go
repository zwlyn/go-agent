package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// This suite intentionally uses only public runtime behavior and the old API,
// so it can run against the unchanged 0.13.7 baseline as well.
func Test138RecoveryAudit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contract bool
		drift    string
		allow    bool
	}{
		{"contract_clean", true, "", true},
		{"contract_source_drift", true, "source", false},
		{"contract_protected_drift", true, "protected", false},
		{"contract_forbidden_path", true, "absent", false},
		{"contract_completed_drift", true, "completed", false},
		{"plain_clean", false, "", true},
		{"plain_same_mtime_drift", false, "completed", false},
		{"plain_deleted_result", false, "deleted", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			waiting := make(chan struct{})
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch calls.Add(1) {
				case 1:
					answer(w, "", testCall("todo", "todowrite", `{"todos":[{"content":"write two outputs","status":"in_progress"}]}`), testCall("first", "write_file", `{"path":"first.txt","content":"first"}`))
				case 2:
					close(waiting)
					select {
					case <-r.Context().Done():
					case <-release:
					}
				case 3:
					answer(w, "", testCall("second", "write_file", `{"path":"second.txt","content":"00Ab\n"}`), testCall("done", "todowrite", `{"todos":[{"content":"write two outputs","status":"completed"}]}`))
				default:
					answer(w, "Both outputs complete.")
				}
			}))
			defer srv.Close()
			defer close(release)
			root := t.TempDir()
			c, e := NewCore(root)
			if e != nil {
				t.Fatal(e)
			}
			defer func() {
				if c != nil {
					c.Close()
				}
			}()
			s := runtimeSession(t, c, srv.URL)
			dir := s.Location.Directory
			base := "/api/session/" + s.ID
			put := func(name, text string) {
				t.Helper()
				if e := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); e != nil {
					t.Fatal(e)
				}
			}
			put("source.txt", "ID=00Ab\n")
			put("protected.txt", "original")
			prompt := "Write first.txt and second.txt, then complete."
			if tc.contract {
				prompt = contract127Prompt(t, taskContractSpec{Checks: []taskCheckSpec{{Kind: "file_equals", Path: "first.txt", Content: str127("first")}, {Kind: "extract_field", Path: "second.txt", Source: "source.txt", Key: "ID", Suffix: "\n"}, {Kind: "unchanged", Path: "protected.txt"}, {Kind: "absent", Path: "forbidden.txt"}}})
			}
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
			request(t, c, "POST", base+"/runtime", map[string]any{"mode": "goal", "maxRounds": 8}, 200)
			request(t, c, "POST", base+"/prompt", map[string]string{"text": prompt}, 200)
			select {
			case <-waiting:
			case <-time.After(5 * time.Second):
				t.Fatal("missing interrupted request")
			}
			request(t, c, "POST", base+"/interrupt", map[string]any{}, 200)
			runFinished(t, c, s.ID)
			id := c.sessions[s.ID].Task.ID
			before, e := os.Stat(filepath.Join(dir, "first.txt"))
			if e != nil {
				t.Fatal(e)
			}
			c.Close()
			c = nil
			switch tc.drift {
			case "source":
				put("source.txt", "ID=99XX\n")
			case "protected":
				put("protected.txt", "changed!")
			case "absent":
				put("forbidden.txt", "unexpected")
			case "completed":
				put("first.txt", "other")
				if e = os.Chtimes(filepath.Join(dir, "first.txt"), before.ModTime(), before.ModTime()); e != nil {
					t.Fatal(e)
				}
			case "deleted":
				if e = os.Remove(filepath.Join(dir, "first.txt")); e != nil {
					t.Fatal(e)
				}
			}
			c, e = NewCore(root)
			if e != nil {
				t.Fatal(e)
			}
			v := c.sessions[s.ID]
			allowed := c.taskState(v).ResumeAvailable
			t.Logf("AUDIT expected_allow=%v actual_allow=%v model_requests=%d", tc.allow, allowed, calls.Load())
			if allowed != tc.allow {
				t.Errorf("resume availability mismatch: %s", c.taskState(v).ResumeReason)
				return
			}
			if !tc.allow {
				request(t, c, "POST", base+"/resume-task", map[string]any{}, 409)
				if calls.Load() != 2 {
					t.Fatal("rejected recovery called model")
				}
				if _, e = os.Stat(filepath.Join(dir, "second.txt")); !os.IsNotExist(e) {
					t.Fatal("rejected recovery produced output")
				}
				return
			}
			request(t, c, "POST", base+"/mode", map[string]any{"mode": modeEdit}, 200)
			request(t, c, "POST", base+"/resume-task", map[string]any{}, 200)
			runFinished(t, c, s.ID)
			v = c.sessions[s.ID]
			a, e := os.ReadFile(filepath.Join(dir, "first.txt"))
			if e != nil {
				t.Fatal(e)
			}
			b, e := os.ReadFile(filepath.Join(dir, "second.txt"))
			if e != nil {
				t.Fatal(e)
			}
			after, e := os.Stat(filepath.Join(dir, "first.txt"))
			if e != nil {
				t.Fatal(e)
			}
			if string(a) != "first" || string(b) != "00Ab\n" || v.LastState != "succeeded" || v.Task.ID != id || !after.ModTime().Equal(before.ModTime()) || calls.Load() != 4 {
				t.Fatal(fmt.Sprintf("independent output/state invalid: %q %q %s requests=%d", a, b, v.LastState, calls.Load()))
			}
			t.Logf("AUDIT independent=true model_requests=%d", calls.Load())
		})
	}
}
