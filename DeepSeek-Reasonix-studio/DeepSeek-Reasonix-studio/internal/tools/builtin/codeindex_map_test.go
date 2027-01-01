package builtin

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeIndexRepoMapRanksReferencedFilesWithinBudget(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("core/cache.go", "package core\n\nfunc CacheGet(key string) string { return key }\nfunc CacheSet(key string) {}\n")
	write("api/handler.go", "package api\n\nfunc Handle() string { return core.CacheGet(\"x\") }\n")
	write("orphan/unused.go", "package orphan\n\nfunc Lonely() {}\n")
	out, err := codeIndex{workDir: root}.Execute(context.Background(), []byte(`{"action":"map"}`))
	if err != nil {
		t.Fatalf("repo map: %v", err)
	}
	for _, want := range []string{"<repo_map", "core/cache.go", "refs=", "func CacheGet"} {
		if !strings.Contains(out, want) {
			t.Fatalf("repo map missing %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "core/cache.go") > strings.Index(out, "orphan/unused.go") {
		t.Fatalf("referenced core file should rank before orphan:\n%s", out)
	}
	small, err := codeIndex{workDir: root}.Execute(context.Background(), []byte(`{"action":"map","budget":200}`))
	if err != nil {
		t.Fatalf("repo map small budget: %v", err)
	}
	if len(small) > 200*4+200 {
		t.Fatalf("repo map ignored budget: %d chars\n%s", len(small), small)
	}
}

func TestRepoMapPageRankAmplifiesReferencesFromImportantFiles(t *testing.T) {
	files := map[string]*repoMapFile{}
	for _, name := range []string{"A", "B", "X", "Y1", "Y2", "Y3", "Y4", "Y5", "L1", "L2"} {
		files[name] = &repoMapFile{path: name}
	}
	edges := map[string]map[string]float64{
		"A": {"X": 1},
		"X": {"Y1": 1, "Y2": 1, "Y3": 1, "Y4": 1, "Y5": 1},
		"B": {"L1": 1, "L2": 1},
	}
	ranks := repoMapPageRank(files, edges)
	// Raw inbound counts favor B (2 direct referrers) over A (1 direct), but
	// A's single referrer X is itself referenced by five files, so one
	// PageRank iteration pass should rank A above B.
	if ranks["X"] <= ranks["B"] {
		t.Fatalf("X rank %.4f should exceed B %.4f", ranks["X"], ranks["B"])
	}
	if ranks["A"] <= ranks["B"] {
		t.Fatalf("A rank %.4f should exceed B %.4f after transitive propagation", ranks["A"], ranks["B"])
	}
	sum := 0.0
	for _, r := range ranks {
		sum += r
	}
	if sum < 0.999 || sum > 1.001 {
		t.Fatalf("rank mass = %.6f, want ~1", sum)
	}
}
