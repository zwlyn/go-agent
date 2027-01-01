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
	"reasonix/internal/tools/builtin"
)

func writeRepoMapFixture(t *testing.T) string {
	t.Helper()
	root := testenv.TempDir(t)
	files := map[string]string{
		"core/util.go":  "package core\nfunc SharedHelper(x int) int { return x + 1 }\n",
		"core/other.go": "package core\nfunc Other(y int) int { return SharedHelper(y) }\n",
	}
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestRepoMapInjectedOnlyOnceOnFirstUserTurn(t *testing.T) {
	root := writeRepoMapFixture(t)
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{{Type: provider.ChunkText, Text: "first"}, {Type: provider.ChunkDone}},
		{{Type: provider.ChunkText, Text: "second"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	a := New(prov, tool.NewRegistry(), sess, Options{RepoMap: true, WriteWorkspaceRoot: root}, event.Discard)
	if err := a.Run(context.Background(), "orient me"); err != nil {
		t.Fatal(err)
	}
	if err := a.Run(context.Background(), "follow up"); err != nil {
		t.Fatal(err)
	}
	injected := 0
	for _, m := range sess.Snapshot() {
		if m.Role == provider.RoleUser && strings.Contains(m.Content, "<repo_map>") {
			injected++
			if !strings.Contains(m.Content, "core/util.go") || !strings.Contains(m.Content, "SharedHelper") {
				t.Fatalf("repo map missing expected file/symbol:\n%s", m.Content)
			}
		}
	}
	if injected != 1 {
		t.Fatalf("repo map injected into %d messages, want 1", injected)
	}
}

func TestRepoMapDisabledByDefaultAndCacheReusesRoot(t *testing.T) {
	root := writeRepoMapFixture(t)
	prov := &scriptedProvider{name: "p", turns: [][]provider.Chunk{
		{{Type: provider.ChunkText, Text: "ok"}, {Type: provider.ChunkDone}},
	}}
	sess := sessionstore.NewSession("sys")
	a := New(prov, tool.NewRegistry(), sess, Options{WriteWorkspaceRoot: root}, event.Discard)
	if err := a.Run(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sess.Snapshot()[1].Content, "<repo_map>") {
		t.Fatal("repo map injected when Options.RepoMap is false")
	}
	// Cache path: two calls within TTL return the same block and only one entry.
	first := cachedWorkspaceRepoMap(context.Background(), root)
	second := cachedWorkspaceRepoMap(context.Background(), root)
	if first == "" || first != second {
		t.Fatalf("cached repo map mismatch: first=%q second=%q", first, second)
	}
	// Direct helper stays silent for an empty workspace.
	empty := testenv.TempDir(t)
	if got, err := builtin.WorkspaceRepoMap(context.Background(), empty, 600); err != nil || got != "" {
		t.Fatalf("empty workspace map = %q err=%v, want empty", got, err)
	}
}
