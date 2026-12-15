package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"
)

const rangeEditLimit = 4 << 20

type rangeEdit struct {
	Old *string `json:"old_text"`
	New *string `json:"new_text"`
}
type locatedEdit struct {
	start, end    int
	before, after string
}

func rangeEditDefinition() map[string]any {
	return toolDef("edit_ranges", "Apply multiple non-overlapping exact unique replacements to ONE existing UTF-8 file (up to 4 MiB). All old_text values refer to the original file, not previous edits. Read relevant lines first. Ambiguous or overlapping edits fail without writing. One approval and atomic replacement; preserves CRLF in uniformly CRLF files.", map[string]any{"path": str, "edits": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"old_text": str, "new_text": str}, "required": []string{"old_text", "new_text"}, "additionalProperties": false}}}, "path", "edits")
}

func readEditText(path string, limit int) (string, error) {
	st, e := os.Stat(path)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return "", errors.New("不是普通文件或超过编辑大小限制")
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e = f.Stat()
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() || st.Size() > int64(limit) {
		return "", errors.New("不是普通文件或超过编辑大小限制")
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if e != nil {
		return "", e
	}
	if len(b) > limit || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", errors.New("文件过大或非 UTF-8 文本")
	}
	return string(b), nil
}

func locateRangeEdits(original string, edits []rangeEdit) (string, Diff, error) {
	var d Diff
	if len(edits) < 1 || len(edits) > 32 {
		return "", d, errors.New("需要 1–32 个编辑区间")
	}
	crlf := strings.Contains(original, "\r\n") && !strings.Contains(strings.ReplaceAll(original, "\r\n", ""), "\n")
	normalize := func(s string) string {
		if crlf {
			return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
		}
		return s
	}
	var located []locatedEdit
	total := 0
	for i, edit := range edits {
		if edit.Old == nil || edit.New == nil {
			return "", d, fmt.Errorf("区间 %d 缺少新旧内容", i+1)
		}
		old, next := normalize(*edit.Old), normalize(*edit.New)
		total += len(old) + len(next)
		if total > 96<<10 || old == "" || old == next || !utf8.ValidString(next) || strings.ContainsRune(next, 0) {
			return "", d, fmt.Errorf("区间 %d 无效或总编辑文本超过 96 KiB", i+1)
		}
		start := strings.Index(original, old)
		if start < 0 || strings.Contains(original[start+1:], old) {
			return "", d, fmt.Errorf("区间 %d 必须唯一精确匹配；请重新读取文件", i+1)
		}
		located = append(located, locatedEdit{start, start + len(old), old, next})
	}
	sort.Slice(located, func(i, j int) bool { return located[i].start < located[j].start })
	var out, preview strings.Builder
	pos := 0
	for _, x := range located {
		if x.start < pos {
			return "", d, errors.New("编辑区间重叠；未修改文件")
		}
		out.WriteString(original[pos:x.start])
		out.WriteString(x.after)
		pos = x.end
		fmt.Fprintf(&preview, "@@ 原文件第 %d 行，精确片段 @@\n", 1+strings.Count(original[:x.start], "\n"))
		for _, l := range strings.Split(strings.TrimSuffix(x.before, "\n"), "\n") {
			fmt.Fprintf(&preview, "-%s\n", strings.TrimSuffix(l, "\r"))
			d.Deletions++
		}
		if x.after != "" {
			for _, l := range strings.Split(strings.TrimSuffix(x.after, "\n"), "\n") {
				fmt.Fprintf(&preview, "+%s\n", strings.TrimSuffix(l, "\r"))
				d.Additions++
			}
		}
	}
	out.WriteString(original[pos:])
	if out.Len() > rangeEditLimit {
		return "", d, errors.New("编辑后文件超过 4 MiB")
	}
	d.Patch = preview.String()
	return out.String(), d, nil
}

func (c *Core) editRanges(ctx context.Context, id, root, args string) (string, *Diff) {
	fail := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	var a struct {
		Path  string      `json:"path"`
		Edits []rangeEdit `json:"edits"`
	}
	dec := json.NewDecoder(strings.NewReader(args))
	dec.DisallowUnknownFields()
	if e := dec.Decode(&a); e != nil {
		return fail(e)
	}
	if dec.Decode(new(any)) != io.EOF {
		return fail(errors.New("无效编辑参数"))
	}
	path, e := safeProjectPath(root, a.Path, false)
	if e != nil {
		return fail(e)
	}
	old, e := readEditText(path, rangeEditLimit)
	if e != nil {
		return fail(e)
	}
	next, d, e := locateRangeEdits(old, a.Edits)
	if e != nil {
		return fail(e)
	}
	d.File = a.Path
	return c.writeApprovedBounded(ctx, id, root, a.Path, &next, &old, rangeEditLimit, &d)
}
