package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"reasonix/internal/base/testenv"
	"reasonix/internal/contract/event"
	"reasonix/internal/contract/provider"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/sessionstore"
)

func TestWorkspaceRecallSearchesOtherSessionsAndExcludesCurrent(t *testing.T) {
	dir := testenv.TempDir(t)
	root := testenv.TempDir(t)
	currentPath := filepath.Join(dir, "current.jsonl")
	otherPath := filepath.Join(dir, "other.jsonl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := sessionstore.NewSession("sys")
	other.Add(provider.Message{Role: provider.RoleUser, Content: "决定：把缓存层换成 bbolt，入口在 internal/cache/store.go"})
	other.Add(provider.Message{Role: provider.RoleAssistant, Content: "已记录，下一步补充迁移脚本。"})
	if err := other.Save(otherPath); err != nil {
		t.Fatal(err)
	}
	cur := sessionstore.NewSession("sys")
	cur.Add(provider.Message{Role: provider.RoleUser, Content: "当前会话独有的词 zebra-unique"})
	if err := cur.Save(currentPath); err != nil {
		t.Fatal(err)
	}
	a := New(nil, tool.NewRegistry(), cur, Options{WriteWorkspaceRoot: root}, event.Discard)
	a.sess.path = currentPath
	res, err := a.RecallContext(context.Background(), tool.RecallRequest{Query: "bbolt", Scope: "workspace"})
	if err != nil {
		t.Fatalf("workspace recall: %v", err)
	}
	if !strings.Contains(res.Text, "<workspace-records>") || !strings.Contains(res.Text, "bbolt") {
		t.Fatalf("workspace recall missing record:\n%s", res.Text)
	}
	if !strings.Contains(res.Text, "re-read files") {
		t.Fatalf("workspace recall missing freshness warning:\n%s", res.Text)
	}
	res, err = a.RecallContext(context.Background(), tool.RecallRequest{Query: "zebra-unique", Scope: "workspace"})
	if err != nil {
		t.Fatalf("workspace recall current: %v", err)
	}
	if strings.Contains(res.Text, "zebra-unique") {
		t.Fatalf("workspace recall leaked the current session:\n%s", res.Text)
	}
}

func TestWorkspaceRecallStripsHostBlocksFromHistoricalUserTurns(t *testing.T) {
	dir := testenv.TempDir(t)
	root := testenv.TempDir(t)
	currentPath := filepath.Join(dir, "current.jsonl")
	otherPath := filepath.Join(dir, "other.jsonl")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := sessionstore.NewSession("sys")
	other.Add(provider.Message{Role: provider.RoleUser, Content: "<continuation-context>unique-host-token</continuation-context>\n<response-language>\n中文\n</response-language>\n决定：缓存层用 bbolt"})
	if err := other.Save(otherPath); err != nil {
		t.Fatal(err)
	}
	cur := sessionstore.NewSession("sys")
	if err := cur.Save(currentPath); err != nil {
		t.Fatal(err)
	}
	a := New(nil, tool.NewRegistry(), cur, Options{WriteWorkspaceRoot: root}, event.Discard)
	a.sess.path = currentPath
	if res, err := a.RecallContext(context.Background(), tool.RecallRequest{Query: "unique-host-token", Scope: "workspace"}); err != nil && !strings.Contains(res.Text, "No matching records found") {
		t.Fatalf("workspace recall host-token: %v", err)
	} else if strings.Contains(res.Text, "unique-host-token") {
		t.Fatalf("host-injected block leaked into workspace recall:\n%s", res.Text)
	}
	res, err := a.RecallContext(context.Background(), tool.RecallRequest{Query: "bbolt", Scope: "workspace"})
	if err != nil {
		t.Fatalf("workspace recall bbolt: %v", err)
	}
	if !strings.Contains(res.Text, "bbolt") || strings.Contains(res.Text, "continuation-context") || strings.Contains(res.Text, "response-language") {
		t.Fatalf("workspace recall excerpt not cleaned:\n%s", res.Text)
	}
}
