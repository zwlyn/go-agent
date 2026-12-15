package main

import (
	"context"
	"encoding/json"
	"errors"
	"opencode-studio/internal/toolengine"
	"os"
	"strings"
)

func handleSkill(ctx context.Context, s toolScope, t toolengine.Call) studioResult {
	var a struct{ ID string }
	if e := json.Unmarshal([]byte(t.Arguments), &a); e != nil {
		return legacyError(e)
	}
	text, e := loadProjectSkill(s.root, a.ID)
	if e != nil {
		return legacyError(e)
	}
	return successResult(text)
}
func handleSearch(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	root := scope.root
	t := makeCall(call)

	var opt searchOptions
	if e := json.Unmarshal([]byte(t.Function.Arguments), &opt); e != nil {
		return legacyError(e)
	}
	if t.Function.Name == "grep_text" {
		var flags struct{ Literal *bool }
		_ = json.Unmarshal([]byte(t.Function.Arguments), &flags)
		opt.Literal = flags.Literal == nil || *flags.Literal
		if opt.Include == "" {
			opt.Include = opt.Pattern
		}
	}
	result, e := searchBasic(ctx, root, opt, t.Function.Name == "grep_text")
	if e != nil {
		return legacyError(e)
	}
	return successResult(result)
}
func handleList(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	root := scope.root

	var a struct{ Path string }
	if e := json.Unmarshal([]byte(call.Arguments), &a); e != nil {
		return legacyError(e)
	}

	p, e := workspacePath(root, a.Path, false)
	if e != nil {
		return legacyError(e)
	}
	files, e := os.ReadDir(p)
	if e != nil {
		return legacyError(e)
	}
	list := []string{}
	for _, f := range files {
		if len(list) >= 500 {
			list = append(list, "[truncated after 500 entries]")
			break
		}
		if f.Name() == ".git" {
			continue
		}
		suffix := ""
		if f.IsDir() {
			suffix = "/"
		}
		list = append(list, f.Name()+suffix)
	}
	if len(list) == 0 {
		return successResult("[No visible entries; .git is excluded]")
	}
	return successResult(strings.Join(list, "\n"))
}
func handleRead(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	c, id, root, ev := scope.ports.files, scope.id, scope.root, scope.evidence

	var a struct {
		Path          string
		Offset, Limit int
	}
	if e := json.Unmarshal([]byte(call.Arguments), &a); e != nil {
		return legacyError(e)
	}

	p, e := safeProjectPath(root, a.Path, false)
	if e != nil {
		return legacyError(e)
	}
	if st, e := os.Stat(p); e == nil && st.IsDir() {
		v, e := readDirectoryPage(p, a.Offset, a.Limit)
		if e != nil {
			return legacyError(e)
		}
		return successResult(v)
	}
	if !scope.child {
		// A path can change between scheduling and execution. Never race native
		// attachment accounting; a newly resolved media path must retry serially.
		if scope.parallelTextOnly && nativeReadPath(p) {
			return legacyError(errors.New("file resolved to native media during parallel read; retry this read alone"))
		}
		if v, handled, e := c.readNativeToolFile(id, root, a.Path, p, ev); handled {
			if e != nil {
				return legacyError(e)
			}
			return successResult(v)
		}
	}
	var s string
	if scope.child && scope.investigation != nil {
		s, e = scope.investigation.read(ctx, scope.branch, root, p, a.Offset, a.Limit)
	} else {
		s, e = readPage(ctx, p, a.Offset, a.Limit)
	}
	if e != nil {
		return legacyError(e)
	}
	return successResult(s)
}
func handleWrite(ctx context.Context, scope toolScope, call toolengine.Call) studioResult {
	c, id, root, t := scope.ports.files, scope.id, scope.root, makeCall(call)

	var a struct {
		Path       string
		Content    *string
		OldText    *string `json:"old_text"`
		NewText    *string `json:"new_text"`
		ReplaceAll bool
	}
	if e := json.Unmarshal([]byte(call.Arguments), &a); e != nil {
		return legacyError(e)
	}

	editing := t.Function.Name == "edit_file"
	if editing {
		p, e := safeProjectPath(root, a.Path, false)
		if e != nil {
			return legacyError(e)
		}
		original, e := readSmall(p)
		if e != nil {
			return legacyError(e)
		}
		replacement, e := replaceWithOptions(original, a.OldText, a.NewText, a.ReplaceAll)
		if e != nil {
			return legacyError(e)
		}
		a.Content = &replacement
		// The second read below must match the content used to compute the replacement.
		return legacyResult(c.writeApproved(ctx, id, root, a.Path, a.Content, &original))
	}
	return legacyResult(c.writeApproved(ctx, id, root, a.Path, a.Content, nil))
}
