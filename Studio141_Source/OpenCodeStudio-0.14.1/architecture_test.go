package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The first-stage leaf modules must not acquire dependencies on Core, a
// transport, or one another. Relax only after an explicit architecture review.
func TestArchitectureLeafPackages(t *testing.T) {
	for _, name := range []string{"eventbus", "storage", "toolengine", "runcontrol", "spreadsheet", "planexecute", "repomap", "taskrouter"} {
		err := filepath.WalkDir(filepath.Join("internal", name), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, e := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if e != nil {
				return e
			}
			for _, imp := range f.Imports {
				v, e := strconv.Unquote(imp.Path.Value)
				if e != nil {
					return e
				}
				if strings.HasPrefix(v, "opencode-studio") || strings.Contains(strings.Split(v, "/")[0], ".") || v == "net/http" {
					t.Errorf("leaf module %s has forbidden dependency %s", path, v)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Tool adapters must consume narrow service ports, not a Core pointer or a
// receiver that can directly reach unrelated session/provider/application maps.
func TestArchitectureToolAdapterPorts(t *testing.T) {
	for _, name := range []string{"tool_files_adapter.go", "tool_command_adapter.go", "tool_feature_adapters.go"} {
		f, e := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if e != nil {
			t.Fatal(e)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "Core" {
				t.Errorf("%s depends on Core; use a narrow tool port", name)
			}
			return true
		})
	}
	f, e := parser.ParseFile(token.NewFileSet(), "tool_dispatch.go", nil, 0)
	if e != nil {
		t.Fatal(e)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if ts, ok := n.(*ast.TypeSpec); ok && ts.Name.Name == "toolScope" {
			ast.Inspect(ts.Type, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "Core" {
					t.Error("toolScope must not expose Core")
				}
				return true
			})
		}
		return true
	})
}

func TestArchitectureDomainBoundaries(t *testing.T) {
	allowed := map[string]map[string]bool{"message": {}, "permission": {}, "session": {"opencode-studio/internal/message": true, "opencode-studio/internal/storage": true, "opencode-studio/internal/taskstate": true}, "taskstate": {"opencode-studio/internal/message": true, "opencode-studio/internal/runcontrol": true, "opencode-studio/internal/planexecute": true}, "jobs": {"opencode-studio/internal/storage": true}}
	for name, deps := range allowed {
		files, e := filepath.Glob(filepath.Join("internal", name, "*.go"))
		if e != nil || len(files) == 0 {
			t.Fatal(name, e)
		}
		for _, p := range files {
			if strings.HasSuffix(p, "_test.go") {
				continue
			}
			f, e := parser.ParseFile(token.NewFileSet(), p, nil, parser.ImportsOnly)
			if e != nil {
				t.Fatal(e)
			}
			for _, imp := range f.Imports {
				v, e := strconv.Unquote(imp.Path.Value)
				if e != nil {
					t.Fatal(e)
				}
				if (strings.HasPrefix(v, "opencode-studio") || strings.Contains(strings.Split(v, "/")[0], ".") || v == "net/http") && !deps[v] {
					t.Errorf("%s forbidden dependency %s", p, v)
				}
			}
		}
	}
}
