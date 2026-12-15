package session

import (
	"encoding/json"
	"opencode-studio/internal/message"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyRepositoryRoundtrip(t *testing.T) {
	dir := t.TempDir()
	store := New[Session](dir, func(s *Session) string { return s.ID })
	v := Session{ID: "legacy", Title: "费用核对", PermissionMode: "full_access", LastState: "running", PendingDirectory: "unsafe", Messages: []message.DisplayMessage{{Content: []message.Part{{State: map[string]any{"status": "running"}}}}}, History: []message.ChatMessage{{Role: "user", Content: "中文", Images: []message.ImageSnapshot{{Data: "raw"}}}}, Checkpoint: &ConversationCheckpoint{Through: 1, Summary: "summary"}, Queue: []QueuedPrompt{{ID: "q", Text: "next"}}}
	disk := v.DiskCopy()
	if disk.PermissionMode != "ask" || v.PermissionMode != "full_access" {
		t.Fatal("privilege persisted")
	}
	if e := store.Save(&v); e != nil {
		t.Fatal(e)
	}
	a, e := store.Load()
	if e != nil || len(a) != 1 {
		t.Fatal(e)
	}
	want, _ := json.Marshal(v)
	got, _ := json.Marshal(a[0])
	if string(want) != string(got) {
		t.Fatal("round trip changed JSON")
	}
	a[0].Recover()
	if a[0].PermissionMode != "ask" || a[0].LastState != "interrupted" || a[0].PendingDirectory != "" || a[0].Messages[0].Content[0].State.(map[string]any)["status"] != "interrupted" || a[0].History[0].Images[0].Data != "raw" {
		t.Fatal(a[0])
	}
	if e = store.Delete("legacy"); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(filepath.Join(dir, "legacy.json")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if e = store.Save(&Session{ID: "../bad"}); e == nil {
		t.Fatal("path escape")
	}
}
func TestRejectMismatchedIdentity(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "a.json"), []byte(`{"id":"b"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := New[Session](dir, func(s *Session) string { return s.ID }).Load(); e == nil {
		t.Fatal("accepted mismatched session")
	}
}
