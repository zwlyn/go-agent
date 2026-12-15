package main

import (
	"context"
	"opencode-studio/internal/toolengine"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func Test139ListExplicitEmpty(t *testing.T) {
	root := t.TempDir()
	scope := toolScope{root: root, child: true}
	snap, e := toolengine.NewSnapshot(studioRegistry().Definitions(toolengine.Selection{Child: true}))
	if e != nil {
		t.Fatal(e)
	}
	list := func(path string) studioResult {
		return handleList(context.Background(), scope, toolengine.Call{Name: "list_files", Arguments: basicJSON(map[string]string{"path": path})})
	}
	// Exercise actual registry path for the empty workspace, just as the Harbor task did.
	r := studioRegistry().Execute(context.Background(), scope, toolengine.Call{Name: "list_files", Arguments: `{"path":"."}`}, modeRead, &snap, nil)
	if r.Status != toolengine.Finished || r.Text != "[No visible entries; .git is excluded]" {
		t.Fatalf("ambiguous empty result: status=%v text=%q", r.Status, r.Text)
	}
	if e = os.Mkdir(filepath.Join(root, ".git"), 0700); e != nil {
		t.Fatal(e)
	}
	if v := list("."); v.Status != toolengine.Finished || v.Text != r.Text {
		t.Fatalf("metadata-only directory: %+v", v)
	}
	if e = os.Mkdir(filepath.Join(root, "src"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "README.md"), []byte("test"), 0600); e != nil {
		t.Fatal(e)
	}
	if v := list("."); v.Status != toolengine.Finished || v.Text != "README.md\nsrc/" {
		t.Fatalf("nonempty listing changed: %+v", v)
	}
	if v := list("src"); v.Status != toolengine.Finished || v.Text != r.Text {
		t.Fatalf("empty nested directory: %+v", v)
	}
	if v := list("missing"); v.Status == toolengine.Finished || !strings.Contains(v.Text, "ERROR:") {
		t.Fatalf("missing path became empty: %+v", v)
	}
	if v := list("README.md"); v.Status == toolengine.Finished {
		t.Fatalf("file became directory: %+v", v)
	}
}
