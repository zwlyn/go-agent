package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceTreeAndSnapshot(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "src"), 0755)
	os.Mkdir(filepath.Join(root, ".git"), 0755)
	os.WriteFile(filepath.Join(root, "src", "中文文件.go"), []byte("first\n第二行\nlast"), 0644)
	os.WriteFile(filepath.Join(root, ".git", "private"), []byte("no"), 0644)
	out, e := listWorkspace(context.Background(), root, ".", "")
	if e != nil || len(out.Entries) != 1 || !out.Entries[0].Directory {
		t.Fatalf("%+v %v", out, e)
	}
	out, e = listWorkspace(context.Background(), root, ".", "中文")
	if e != nil || len(out.Entries) != 1 || out.Entries[0].Path != "src/中文文件.go" {
		t.Fatalf("%+v %v", out, e)
	}
	out, e = listWorkspace(context.Background(), root, ".", "*")
	if e != nil || len(out.Entries) != 1 {
		t.Fatalf("%+v %v", out, e)
	}
	snap, e := fileSnapshot(root, "src/中文文件.go", 2, 2)
	if e != nil || snap.Text != "第二行" {
		t.Fatalf("%+v %v", snap, e)
	}
	for _, p := range []string{"../outside", "src/../.git/private", ".git/private", "NUL", "a:ads"} {
		if _, e := fileSnapshot(root, p, 0, 0); e == nil {
			t.Fatal("accepted", p)
		}
	}
	if _, e = fileSnapshot(root, "src/中文文件.go", 0, 1); e == nil {
		t.Fatal("invalid range")
	}
	os.WriteFile(filepath.Join(root, "bin"), []byte{0, 255}, 0644)
	if _, e = fileSnapshot(root, "bin", 0, 0); e == nil {
		t.Fatal("binary accepted")
	}
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0644)
	if os.Symlink(outside, filepath.Join(root, "link")) == nil {
		if _, e = fileSnapshot(root, "link/secret", 0, 0); e == nil {
			t.Fatal("escaped root")
		}
	}
}
func TestAttachmentValidationAndBudget(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "x.txt")
	os.WriteFile(p, []byte("old\nsecond"), 0644)
	s, _ := fileSnapshot(root, "x.txt", 1, 1)
	a := AttachmentRequest{Path: s.Path, Hash: s.Hash, Start: 1, End: 1}
	req := PromptRequest{Text: "check", Attachments: []AttachmentRequest{a, a, {Name: "note.txt", Text: "external content"}}}
	v, e := preparePromptContent(root, req)
	if e != nil || len(v.Attachments) != 2 || !strings.Contains(v.ModelText, "external content") || strings.Contains(v.ModelText, "second") {
		t.Fatalf("%+v %v", v, e)
	}
	os.WriteFile(p, []byte("new"), 0644)
	if _, e = preparePromptContent(root, req); e == nil {
		t.Fatal("stale attachment accepted")
	}
	if _, e = preparePromptContent(root, PromptRequest{Attachments: []AttachmentRequest{{Name: "large.txt", Text: strings.Repeat("x", maxAttachmentBytes+1)}}}); e == nil {
		t.Fatal("size limit")
	}
	if _, e = preparePromptContent(root, PromptRequest{Attachments: []AttachmentRequest{{Name: "../bad", Text: "a"}}}); e == nil {
		t.Fatal("bad name")
	}
}
func TestWorkspaceCreateEditConflict(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID + "/files/"
	root := s.Location.Directory
	request(t, c, "POST", base+"create", map[string]any{"path": "folder", "directory": true}, 200)
	request(t, c, "POST", base+"create", map[string]any{"path": "folder/test.txt"}, 200)
	request(t, c, "POST", base+"create", map[string]any{"path": "folder/test.txt"}, 400)
	p := filepath.Join(root, "folder", "test.txt")
	os.WriteFile(p, []byte("a\r\nb\r\n"), 0644)
	var snap FileSnapshot
	json.Unmarshal(request(t, c, "POST", base+"preview", map[string]any{"path": "folder/test.txt"}, 200), &snap)
	request(t, c, "POST", base+"save", map[string]any{"path": snap.Path, "hash": snap.Hash, "text": "changed\nline\n"}, 200)
	b, _ := os.ReadFile(p)
	if string(b) != "changed\r\nline\r\n" {
		t.Fatal(string(b))
	}
	request(t, c, "POST", base+"save", map[string]any{"path": snap.Path, "hash": snap.Hash, "text": "overwrite"}, 409)
	b, _ = os.ReadFile(p)
	if string(b) != "changed\r\nline\r\n" {
		t.Fatal("conflict overwrote file")
	}
	c.mu.Lock()
	c.active[s.ID] = func() {}
	c.mu.Unlock()
	request(t, c, "POST", base+"create", map[string]any{"path": "busy.txt"}, 409)
	c.mu.Lock()
	delete(c.active, s.ID)
	c.mu.Unlock()
	request(t, c, "POST", base+"create", map[string]any{"path": "../outside"}, 400)
}
func TestAttachmentBothProviderProtocols(t *testing.T) {
	for _, protocol := range []string{protocolResponses, "chat_completions"} {
		t.Run(protocol, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(b), "chosen-content-123") || !strings.Contains(string(b), "external-content-321") || strings.Contains(string(b), "unselected-secret") {
					t.Errorf("incorrect selected context: %s", b)
				}
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if protocol == protocolResponses {
					fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
				} else {
					fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
				}
			}))
			defer srv.Close()
			dir := t.TempDir()
			c, e := NewCore(dir)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			s := workflowSession(t, c)
			base := "/api/session/" + s.ID
			os.WriteFile(filepath.Join(s.Location.Directory, "code.txt"), []byte("chosen-content-123\nunselected-secret"), 0644)
			snap, _ := fileSnapshot(s.Location.Directory, "code.txt", 1, 1)
			var m Model
			json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test", "protocol": protocol, "context": 8192}, 200), &m)
			request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
			request(t, c, "POST", base+"/prompt", PromptRequest{Text: "analyze", Attachments: []AttachmentRequest{{Path: snap.Path, Hash: snap.Hash, Start: 1, End: 1}, {Name: "note.txt", Text: "external-content-321"}}}, 200)
			waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
			if calls.Load() != 1 {
				t.Fatal(calls.Load())
			}
			c.mu.Lock()
			stored := c.sessions[s.ID]
			if len(stored.Messages[0].Attachments) != 2 || stored.Messages[0].Text != "analyze" || stored.LastState != "succeeded" {
				t.Error("missing stored attachment metadata", stored.LastState)
			}
			c.mu.Unlock()
			re, _ := searchPattern("chosen-content-123", false, false, false)
			hits := chatSearch(context.Background(), c, re, "")
			if len(hits.Hits) == 0 || hits.Hits[0].MessageID == "" {
				t.Fatal("missing located search hit")
			}
		})
	}
}
func TestQueuedAttachmentSnapshot(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Second):
				t.Error("wait timeout")
			}
		case 2:
			if !strings.Contains(string(b), "snapshot-old") || strings.Contains(string(b), "snapshot-new") {
				t.Error("queued attachment changed")
			}
		default:
			t.Error("extra call")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer srv.Close()
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	base := "/api/session/" + s.ID
	var m Model
	json.Unmarshal(request(t, c, "POST", "/api/config/models", map[string]any{"baseURL": srv.URL, "model": "test"}, 200), &m)
	request(t, c, "POST", base+"/model", map[string]any{"model": ModelRef{ID: m.ID, ProviderID: "go"}}, 200)
	p := filepath.Join(s.Location.Directory, "q.txt")
	os.WriteFile(p, []byte("snapshot-old"), 0644)
	snap, _ := fileSnapshot(s.Location.Directory, "q.txt", 0, 0)
	request(t, c, "POST", base+"/prompt", map[string]any{"text": "first"}, 200)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model not started")
	}
	request(t, c, "POST", base+"/inbox", PromptRequest{Text: "second", Attachments: []AttachmentRequest{{Path: snap.Path, Hash: snap.Hash}}}, 200)
	os.WriteFile(p, []byte("snapshot-new"), 0644)
	close(release)
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.active[s.ID] == nil })
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sessions[s.ID].Messages[2].Attachments) != 1 || c.sessions[s.ID].Messages[2].Attachments[0].Text != "snapshot-old" {
		t.Fatal("queued snapshot not retained")
	}
}
