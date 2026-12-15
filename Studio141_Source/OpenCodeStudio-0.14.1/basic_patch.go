package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

type patchEntry struct {
	kind, path, move string
	lines            []string
}

func parseBasicPatch(s string) ([]patchEntry, error) {
	if len(s) > 128<<10 || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return nil, errors.New("invalid patch or exceeds 128 KiB")
	}
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n"), "\n")
	if len(lines) < 3 || lines[0] != "*** Begin Patch" || lines[len(lines)-1] != "*** End Patch" {
		return nil, errors.New("missing patch delimiters")
	}
	var out []patchEntry
	for _, line := range lines[1 : len(lines)-1] {
		kind, p := "", ""
		for _, k := range []string{"Add", "Update", "Delete"} {
			prefix := "*** " + k + " File: "
			if strings.HasPrefix(line, prefix) {
				kind = k
				p = strings.TrimPrefix(line, prefix)
				break
			}
		}
		if kind != "" {
			if p == "" || len(out) >= 20 {
				return nil, errors.New("invalid file path or too many files")
			}
			out = append(out, patchEntry{kind: kind, path: p})
			continue
		}
		if len(out) == 0 {
			return nil, errors.New("missing file section")
		}
		x := &out[len(out)-1]
		if strings.HasPrefix(line, "*** Move to: ") && x.kind == "Update" && len(x.lines) == 0 && x.move == "" {
			x.move = strings.TrimPrefix(line, "*** Move to: ")
			if x.move == "" {
				return nil, errors.New("empty move target")
			}
			continue
		}
		if x.kind == "Delete" || len(line) == 0 {
			return nil, errors.New("invalid patch line")
		}
		x.lines = append(x.lines, line)
	}
	if len(out) == 0 {
		return nil, errors.New("empty patch")
	}
	return out, nil
}
func applyPatchHunks(old string, lines []string) (string, error) {
	// Match complete lines, exactly once per hunk, in original order. @@ anchors are not fuzzy hints.
	crlf := strings.Contains(old, "\r\n")
	if crlf && strings.Contains(strings.ReplaceAll(old, "\r\n", ""), "\n") {
		return "", errors.New("mixed line endings; use explicit edit instead")
	}
	text := strings.ReplaceAll(old, "\r\n", "\n")
	trail := strings.HasSuffix(text, "\n")
	base := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if text == "" {
		base = nil
	}
	var result []string
	pos := 0
	for i := 0; i < len(lines); {
		if lines[i] != "@@" {
			return "", errors.New("only exact @@ hunks supported; no named anchors")
		}
		i++
		var before, after []string
		endOnly := false
		for i < len(lines) && lines[i] != "@@" {
			l := lines[i]
			i++
			if l == "*** End of File" {
				endOnly = true
				if i < len(lines) {
					return "", errors.New("end marker must be final")
				}
				break
			}
			if len(l) == 0 {
				return "", errors.New("empty unprefixed line")
			}
			switch l[0] {
			case ' ':
				before = append(before, l[1:])
				after = append(after, l[1:])
			case '-':
				before = append(before, l[1:])
			case '+':
				after = append(after, l[1:])
			default:
				return "", errors.New("invalid hunk prefix")
			}
		}
		if len(before) == 0 {
			return "", errors.New("hunk must include original context or deletion")
		}
		found := -1
		for j := 0; j+len(before) <= len(base); j++ {
			if endOnly && j+len(before) != len(base) {
				continue
			}
			yes := true
			for k, v := range before {
				if base[j+k] != v {
					yes = false
					break
				}
			}
			if yes {
				if found >= 0 {
					return "", errors.New("ambiguous hunk")
				}
				found = j
			}
		}
		if found < pos {
			return "", errors.New("unmatched or overlapping hunk")
		}
		result = append(result, base[pos:found]...)
		result = append(result, after...)
		pos = found + len(before)
	}
	result = append(result, base[pos:]...)
	next := strings.Join(result, "\n")
	if trail && len(result) > 0 {
		next += "\n"
	}
	if crlf {
		next = strings.ReplaceAll(next, "\n", "\r\n")
	}
	if len(next) > rangeEditLimit {
		return "", errors.New("file exceeds limit")
	}
	return next, nil
}

type patchState struct {
	raw, absolute, old, next string
	exists, keep             bool
	mode                     os.FileMode
	dirs                     []string
}

func (c *Core) applyBasicPatch(ctx context.Context, id, root, args string) (string, *Diff) {
	fail := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	var a struct{ PatchText string }
	if e := json.Unmarshal([]byte(args), &a); e != nil {
		return fail(e)
	}
	entries, e := parseBasicPatch(a.PatchText)
	if e != nil {
		return fail(e)
	}
	var states []patchState
	seen := map[string]bool{}
	var total int
	inspect := func(raw string, exists bool) (patchState, error) {
		var s patchState
		s.raw = raw
		var p string
		var e error
		if exists {
			p, e = safeProjectPath(root, raw, false)
		} else {
			p, s.dirs, e = plannedWritePath(root, raw)
		}
		if e != nil {
			return s, e
		}
		s.absolute = p
		k := strings.ToLower(p)
		if seen[k] {
			return s, errors.New("duplicate patch path")
		}
		seen[k] = true
		st, e := os.Lstat(filepath.Join(root, filepath.Clean(raw)))
		if exists {
			if e != nil || !st.Mode().IsRegular() {
				return s, errors.New("source must be regular file")
			}
			s.old, e = readEditText(p, rangeEditLimit)
			if e != nil {
				return s, e
			}
			s.mode = st.Mode().Perm()
			s.exists = true
			total += len(s.old)
		} else {
			if !os.IsNotExist(e) {
				return s, errors.New("target already exists or inaccessible")
			}
			s.mode = 0644
		}
		return s, nil
	}
	for _, x := range entries {
		s, e := inspect(x.path, x.kind != "Add")
		if e != nil {
			return fail(e)
		}
		switch x.kind {
		case "Add":
			var b strings.Builder
			for _, l := range x.lines {
				if !strings.HasPrefix(l, "+") {
					return fail(errors.New("add lines must begin +"))
				}
				b.WriteString(l[1:] + "\n")
			}
			s.keep = true
			s.next = b.String()
		case "Update":
			s.keep = true
			s.next, e = applyPatchHunks(s.old, x.lines)
			if e != nil {
				return fail(e)
			}
			if x.move != "" {
				dst, e := inspect(x.move, false)
				if e != nil {
					return fail(e)
				}
				dst.next = s.next
				dst.keep = true
				dst.mode = s.mode
				s.keep = false
				states = append(states, dst)
			}
		case "Delete":
			s.keep = false
		}
		states = append(states, s)
		total += len(s.next)
		if total > 16<<20 {
			return fail(errors.New("patch exceeds 16 MiB total"))
		}
	}
	dirSet := map[string]bool{}
	var dirs []string
	for _, x := range states {
		for _, d := range x.dirs {
			if seen[strings.ToLower(d)] {
				return fail(errors.New("patch file overlaps a new parent directory"))
			}
			if !dirSet[d] {
				dirSet[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) < len(dirs[j]) })
	resources := append([]string{}, dirs...)
	d := Diff{File: "Multi-file patch"}
	for _, s := range states {
		resources = append(resources, s.absolute)
		n := s.next
		if !s.keep {
			n = ""
		}
		x := changePreview(s.raw, s.old, n)
		d.Patch += "\n*** " + s.raw + "\n" + x.Patch
		d.Additions += x.Additions
		d.Deletions += x.Deletions
	}
	if len(d.Patch) > 512<<10 {
		return fail(errors.New("approval preview too large"))
	}
	if !c.approve(ctx, id, "patch", resources, d.Patch) {
		return "用户拒绝或任务取消", nil
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	check := func(s patchState) error {
		p, e := safeProjectPath(root, s.raw, !s.exists)
		if e != nil || p != s.absolute {
			return errors.New("path changed")
		}
		v, e := readEditText(p, rangeEditLimit)
		if s.exists {
			if e != nil || v != s.old {
				return errors.New("file changed since approval")
			}
		} else if !os.IsNotExist(e) {
			return errors.New("target changed since approval")
		}
		return nil
	}
	for _, s := range states {
		p, d, e := plannedWritePath(root, s.raw)
		if e != nil || p != s.absolute || strings.Join(d, "\x00") != strings.Join(s.dirs, "\x00") {
			return fail(errors.New("path changed since approval"))
		}
		if s.exists {
			v, e := readEditText(p, rangeEditLimit)
			if e != nil || v != s.old {
				return fail(errors.New("file changed since approval"))
			}
		} else if _, e := os.Lstat(p); !os.IsNotExist(e) {
			return fail(errors.New("new path already exists"))
		}
	}
	made, e := createPlannedDirs(root, dirs)
	success := false
	defer func() {
		if !success {
			removeEmptyDirs(made)
		}
	}()
	if e != nil {
		return fail(e)
	}
	for _, s := range states {
		if e := check(s); e != nil {
			return fail(e)
		}
	}
	// Stage all writes before mutations. Roll back completed operations if a later write fails.
	staged := map[string]string{}
	defer func() {
		for _, p := range staged {
			_ = os.Remove(p)
		}
	}()
	stage := func(s patchState, content string) (string, error) {
		f, e := os.CreateTemp(filepath.Dir(s.absolute), ".studio-patch-*")
		if e != nil {
			return "", e
		}
		p := f.Name()
		if e = f.Chmod(s.mode); e == nil {
			_, e = f.WriteString(content)
		}
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e == nil {
			e = ce
		}
		if e != nil {
			os.Remove(p)
		}
		return p, e
	}
	for _, s := range states {
		if s.keep {
			p, e := stage(s, s.next)
			if e != nil {
				return fail(e)
			}
			staged[s.absolute] = p
		}
	}
	var done []patchState
	for _, s := range states {
		e = ctx.Err()
		if e == nil {
			e = check(s)
		}
		if e == nil {
			if s.keep {
				e = os.Rename(staged[s.absolute], s.absolute)
			} else {
				e = os.Remove(s.absolute)
			}
		}
		if e != nil {
			var rollback []string
			for j := len(done) - 1; j >= 0; j-- {
				x := done[j]
				var re error
				p, pe := safeProjectPath(root, x.raw, !x.keep)
				if pe != nil || p != x.absolute {
					rollback = append(rollback, x.raw)
					continue
				}
				current, ce := readEditText(p, rangeEditLimit)
				if (x.keep && (ce != nil || current != x.next)) || (!x.keep && !os.IsNotExist(ce)) {
					rollback = append(rollback, x.raw)
					continue
				}
				if x.exists {
					var p string
					p, re = stage(x, x.old)
					if re == nil {
						re = os.Rename(p, x.absolute)
						os.Remove(p)
					}
				} else {
					re = os.Remove(x.absolute)
				}
				if re != nil {
					rollback = append(rollback, x.raw)
				}
			}
			return fail(fmt.Errorf("patch failed: %v; rollback failures: %v; inspect workspace", e, rollback))
		}
		done = append(done, s)
	}
	success = true
	return fmt.Sprintf("Patch applied to %d paths", len(states)), &d
}
