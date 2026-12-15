package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"opencode-studio/internal/toolengine"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

var boolSchema = map[string]any{"type": "boolean"}
var searchLimitSchema = map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}

func basicEntries() []studioEntry {
	qoption := map[string]any{"type": "object", "properties": map[string]any{"label": str, "description": str}, "required": []string{"label", "description"}, "additionalProperties": false}
	question := map[string]any{"type": "object", "properties": map[string]any{"header": str, "question": str, "options": map[string]any{"type": "array", "items": qoption}, "multiple": boolSchema}, "required": []string{"header", "question", "options"}, "additionalProperties": false}
	return []studioEntry{
		bindTool(toolDef("question", "Ask the user one or more structured questions for genuinely missing information or decisions; do not use for routine tool approval. Pauses until answered or dismissed. Free-form answers are supported.", map[string]any{"questions": map[string]any{"type": "array", "items": question}}, "questions"), toolengine.Policy{ReadOnly: true, MinWindow: 8192}, handleBasic),
		bindTool(toolDef("opencode_session_rename", "Rename the current session to a short descriptive title.", map[string]any{"title": str}, "title"), toolengine.Policy{ReadOnly: true, MinWindow: 8192}, handleBasic),
		bindTool(toolDef("patch", "Apply a strict multi-file patch: *** Begin Patch, *** Add File: path (+lines), *** Update File: path (@@ then space context, -old, +new lines; optional *** Move to: path), *** Delete File: path, *** End Patch. All changes are validated before approval. No fuzzy matching.", map[string]any{"patchText": str}, "patchText"), toolengine.Policy{WorkspaceWrite: true, MinWindow: 8192}, handleBasic),
		bindTool(toolDef("shell", "Execute a foreground host shell command with explicit approval (unless full access). workdir is relative to workspace; timeout in milliseconds capped by task command budget. Set background=true to launch a job and return immediately; timeout remains a hard limit. Use job_status to get result.", map[string]any{"command": str, "workdir": str, "background": map[string]any{"type": "boolean"}, "timeout": map[string]any{"type": "integer", "minimum": 1, "maximum": 1800000}}, "command"), toolengine.Policy{MinWindow: 8192}, handleShell),
	}
}

type searchOptions struct {
	Pattern, Query, Path, Include string
	Hidden, Literal               bool
	CaseSensitive                 *bool
	Limit                         int
}

// Match ** as zero or more directory components; other segments use Go path.Match.
func globMatch(pattern, name string) bool {
	if i := strings.IndexByte(pattern, '{'); i >= 0 {
		j := strings.IndexByte(pattern[i+1:], '}')
		if j >= 0 {
			j += i + 1
			choices := strings.Split(pattern[i+1:j], ",")
			if len(choices) > 16 {
				return false
			}
			for _, v := range choices {
				if globMatch(pattern[:i]+v+pattern[j+1:], name) {
					return true
				}
			}
			return false
		}
	}
	if !strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, path.Base(name))
		return ok
	}
	p, n := strings.Split(pattern, "/"), strings.Split(name, "/")
	memo := map[[2]int]bool{}
	seen := map[[2]int]bool{}
	var match func(int, int) bool
	match = func(i, j int) bool {
		k := [2]int{i, j}
		if seen[k] {
			return memo[k]
		}
		seen[k] = true
		v := false
		if i == len(p) {
			v = j == len(n)
		} else if p[i] == "**" {
			v = match(i+1, j) || (j < len(n) && match(i, j+1))
		} else if j < len(n) {
			ok, _ := path.Match(p[i], n[j])
			v = ok && match(i+1, j+1)
		}
		memo[k] = v
		return v
	}
	return match(0, 0)
}
func searchBasic(ctx context.Context, root string, a searchOptions, grep bool) (string, error) {
	if a.Path == "" {
		a.Path = "."
	}
	base, e := safeProjectPath(root, a.Path, false)
	if e != nil {
		return "", e
	}
	if a.Limit == 0 {
		a.Limit = 100
	}
	if a.Limit < 1 || a.Limit > 1000 {
		return "", errors.New("invalid limit")
	}
	if a.Pattern == "" {
		a.Pattern = "*"
	}
	filter := a.Pattern
	var re *regexp.Regexp
	if grep {
		filter = a.Include
		if filter == "" {
			filter = "*"
		}
		q := a.Query
		if q == "" {
			return "", errors.New("empty query")
		}
		if len(q) > 1024 {
			return "", errors.New("query too long")
		}
		if a.Literal {
			q = regexp.QuoteMeta(q)
		}
		if a.CaseSensitive != nil && !*a.CaseSensitive {
			q = "(?i)" + q
		}
		re, e = regexp.Compile(q)
		if e != nil {
			return "", e
		}
	}
	if len(filter) > 512 || strings.Count(filter, "**") > 8 || strings.Count(filter, "{") > 1 || strings.Count(filter, "}") > 1 {
		return "", errors.New("invalid glob")
	}
	for _, s := range strings.Split(filter, "/") {
		if _, e = path.Match(s, ""); e != nil {
			return "", e
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out strings.Builder
	count, visited, skipped := 0, 0, 0
	var total int64
	stop := errors.New("search limit")
	e = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			skipped++
			return nil
		}
		visited++
		if visited > 20000 || count >= a.Limit || out.Len() > 48<<10 {
			return stop
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if p != base && d.IsDir() {
			if d.Name() == ".git" || (!a.Hidden && strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			switch d.Name() {
			case "node_modules", "vendor", ".venv", "dist", "target":
				return filepath.SkipDir
			}
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if !a.Hidden && strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		if p == base {
			rel = d.Name()
		}
		if !globMatch(filter, filepath.ToSlash(rel)) {
			return nil
		}
		projectRel, _ := filepath.Rel(root, p)
		checked, err := safeProjectPath(root, projectRel, false)
		if err != nil {
			skipped++
			return nil
		}
		if !grep {
			fmt.Fprintln(&out, filepath.ToSlash(projectRel))
			count++
			return nil
		}
		st, err := os.Stat(checked)
		if err != nil || st.Size() > 8<<20 {
			skipped++
			return nil
		}
		total += st.Size()
		if total > 64<<20 {
			return stop
		}
		f, err := os.Open(checked)
		if err != nil {
			skipped++
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 4096), 1<<20)
		line := 0
		for sc.Scan() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			line++
			s := sc.Text()
			if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
				skipped++
				break
			}
			if at := re.FindStringIndex(s); at != nil {
				start := max(0, at[0]-100)
				end := min(len(s), max(at[1], at[0]+300))
				fmt.Fprintf(&out, "%s:%d: %s\n", filepath.ToSlash(projectRel), line, strings.ToValidUTF8(s[start:end], "�"))
				count++
				if count >= a.Limit || out.Len() > 48<<10 {
					return stop
				}
			}
		}
		if sc.Err() != nil {
			skipped++
		}
		return nil
	})
	if e != nil && e != stop {
		return "", e
	}
	fmt.Fprintf(&out, "\n[匹配 %d；扫描 %d；跳过 %d；%s]", count, visited, skipped, map[bool]string{true: "达到上限，结果不完整", false: "扫描结束"}[e == stop])
	return out.String(), nil
}

func (c *Core) executeBasic(ctx context.Context, id, root string, t ToolCall, ev *ToolEvidence) (string, *Diff) {
	fail := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	switch t.Function.Name {
	case "question":
		return c.askQuestions(ctx, id, t.Function.Arguments)
	case "patch":
		return c.applyBasicPatch(ctx, id, root, t.Function.Arguments)
	case "opencode_session_rename":
		var a struct{ Title string }
		if e := json.Unmarshal([]byte(t.Function.Arguments), &a); e != nil {
			return fail(e)
		}
		a.Title = strings.TrimSpace(a.Title)
		if a.Title == "" || len([]rune(a.Title)) > 120 {
			return fail(errors.New("invalid title"))
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		s := c.sessions[id]
		if s == nil {
			return fail(errors.New("session missing"))
		}
		old := s.Title
		s.Title = a.Title
		if e := c.save(s); e != nil {
			s.Title = old
			return fail(e)
		}
		c.emit("session.updated", map[string]string{"sessionID": id})
		return "Session renamed: " + a.Title, nil
	case "shell":
		var a struct {
			Command, Workdir string
			Timeout          int
		}
		if e := json.Unmarshal([]byte(t.Function.Arguments), &a); e != nil {
			return fail(e)
		}
		if strings.TrimSpace(a.Command) == "" || len(a.Command) > 32<<10 {
			return fail(errors.New("invalid command"))
		}
		program, args := "/bin/sh", []string{"-c", a.Command}
		if runtime.GOOS == "windows" {
			program = "powershell.exe"
			args = []string{"-NoProfile", "-NonInteractive", "-Command", a.Command}
		}
		raw, _ := json.Marshal(map[string]any{"program": program, "args": args, "workdir": a.Workdir, "timeout": a.Timeout})
		t.Function.Name = "run_command"
		t.Function.Arguments = string(raw)
		return c.executeWithEvidence(ctx, id, root, t, ev)
	}
	return fail(errors.New("unknown tool"))
}
