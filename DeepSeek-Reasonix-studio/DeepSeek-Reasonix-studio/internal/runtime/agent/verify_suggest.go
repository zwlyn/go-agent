package agent

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"reasonix/internal/runtime/completion"
	"reasonix/internal/state/instruction"
)

// targetedChecks lists the project-declared checks first, then small checks
// inferred from the changed files and the workspace's build markers. It never
// runs them: the list only tells the model what the smallest relevant
// verification likely is, so it does not have to guess or skip checking.
func (a *Agent) targetedChecks(changes []completion.Change) []string {
	root := strings.TrimSpace(a.writeWorkspaceRoot)
	if root == "" && len(a.extraRoots) > 0 {
		root = strings.TrimSpace(a.extraRoots[0])
	}
	return inferTargetedChecks(changes, root, a.projectChecks)
}

func inferTargetedChecks(changes []completion.Change, root string, declared []instruction.VerifyCheck) []string {
	var out []string
	seen := map[string]bool{}
	add := func(cmd string) {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" || seen[cmd] || len(out) >= 3 || len([]rune(cmd)) > 160 {
			return
		}
		seen[cmd] = true
		out = append(out, cmd)
	}
	// Declared checks are already named in the nudge; only use them to avoid
	// repeating the same command as an inferred suggestion.
	for _, ck := range declared {
		if cmd := strings.TrimSpace(ck.Command); cmd != "" {
			seen[cmd] = true
		}
	}
	goDirs := map[string]bool{}
	pyFiles := []string{}
	pyChecked := map[string]bool{}
	var rust, node bool
	for _, ch := range changes {
		path := strings.TrimSpace(ch.Path)
		if path == "" {
			continue
		}
		rel, dir := relToRoot(path, root)
		switch strings.ToLower(filepath.Ext(path)) {
		case ".go":
			if goDirs[dir] || len(goDirs) >= 2 {
				continue
			}
			if hasMarkerUp(root, filepath.Join(root, filepath.FromSlash(dir)), "go.mod") {
				goDirs[dir] = true
				arg := "./" + dir
				if dir == "." {
					arg = "."
				}
				add("go test " + arg + " -count=1")
			}
		case ".py":
			if pyChecked[dir] {
				continue
			}
			pyChecked[dir] = true
			if hasMarkerUp(root, filepath.Join(root, filepath.FromSlash(dir)), "pytest.ini", "pyproject.toml", "setup.cfg", "tox.ini") {
				add("python -m pytest " + dir)
			} else if len(pyFiles) < 2 {
				pyFiles = append(pyFiles, rel)
			}
		case ".rs":
			if !rust && hasMarkerUp(root, root, "Cargo.toml") {
				rust = true
				add("cargo check")
			}
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
			if !node {
				if pkg := nearestFileUp(root, root, "package.json"); pkg != "" {
					if data, err := os.ReadFile(pkg); err == nil && strings.Contains(string(data), `"test"`) {
						node = true
						add("npm test")
					}
				}
			}
		}
	}
	sort.Strings(pyFiles)
	for _, f := range pyFiles {
		if len(out) >= 3 {
			break
		}
		add("python -m py_compile " + f)
	}
	return out
}

// relToRoot returns the workspace-relative slash path and its directory ("."
// for the root). Absolute paths outside root keep their cleaned directory.
func relToRoot(path, root string) (rel, dir string) {
	clean := filepath.Clean(path)
	if root != "" && filepath.IsAbs(clean) {
		if r, err := filepath.Rel(root, clean); err == nil && !strings.HasPrefix(r, "..") {
			clean = r
		}
	}
	clean = filepath.ToSlash(clean)
	dir = filepath.ToSlash(filepath.Dir(clean))
	if dir == "" {
		dir = "."
	}
	return clean, dir
}

func hasMarkerUp(root, start string, markers ...string) bool {
	return nearestMarkerUp(root, start, markers...) != ""
}

func nearestMarkerUp(root, start string, markers ...string) string {
	dir := filepath.Clean(start)
	for {
		for _, m := range markers {
			if st, err := os.Stat(filepath.Join(dir, m)); err == nil && !st.IsDir() {
				return filepath.Join(dir, m)
			}
		}
		if dir == filepath.Dir(dir) || (root != "" && dir == filepath.Clean(root)) {
			return ""
		}
		dir = filepath.Dir(dir)
	}
}

func nearestFileUp(root, start, name string) string {
	return nearestMarkerUp(root, start, name)
}
