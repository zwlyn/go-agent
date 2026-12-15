package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func searchProject(ctx context.Context, root, pattern, query string, grep bool) (string, error) {
	if pattern == "" {
		pattern = "*"
	}
	if _, e := path.Match(pattern, ""); e != nil {
		return "", e
	}
	if grep && (query == "" || len(query) > 1024 || strings.ContainsAny(query, "\r\n")) {
		return "", errors.New("请输入单行搜索文本，最多 1024 字节")
	}
	var out strings.Builder
	visited, matches, skipped := 0, 0, 0
	var scannedBytes int64
	stop := errors.New("limit")
	e := filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			skipped++
			return nil
		}
		if p == root {
			return nil
		}
		visited++
		if visited > 20000 || matches >= 200 || out.Len() > 48<<10 {
			return stop
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case ".git", "node_modules", "vendor", ".venv", "dist", "target", ".idea":
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		match, _ := path.Match(pattern, rel)
		if !strings.Contains(pattern, "/") {
			match, _ = path.Match(pattern, d.Name())
		}
		if !match {
			return nil
		}
		checked, e := safeProjectPath(root, filepath.FromSlash(rel), false)
		if e != nil {
			skipped++
			return nil
		}
		if !grep {
			fmt.Fprintln(&out, rel)
			matches++
			return nil
		}
		st, e := os.Stat(checked)
		if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
			skipped++
			return nil
		}
		if scannedBytes+st.Size() > 64<<20 {
			return stop
		}
		scannedBytes += st.Size()
		f, e := os.Open(checked)
		if e != nil {
			skipped++
			return nil
		}
		defer f.Close()
		// Limit bytes even if a file grows during scanning. Reject binary/non UTF-8.
		scanner := bufio.NewScanner(io.LimitReader(f, 1<<20))
		scanner.Buffer(make([]byte, 4096), 128<<10)
		line := 0
		for scanner.Scan() {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			line++
			s := scanner.Text()
			if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
				skipped++
				break
			}
			if strings.Contains(s, query) {
				if len(s) > 500 {
					s = clipTool(s, 400)
				}
				fmt.Fprintf(&out, "%s:%d: %s\n", rel, line, s)
				matches++
				if matches >= 200 || out.Len() > 48<<10 {
					return stop
				}
			}
		}
		if scanner.Err() != nil {
			skipped++
		}
		return nil
	})
	if e != nil && e != stop {
		return "", e
	}
	fmt.Fprintf(&out, "\n[匹配 %d；扫描 %d 项；跳过/无法读取 %d；%s]", matches, visited, skipped, map[bool]string{true: "达到上限，结果不完整", false: "扫描结束"}[e == stop])
	return out.String(), nil
}

// Exact unique replacement; no fuzzy match or silent replacement of multiple occurrences.
func replaceExact(old string, before, after *string) (string, error) {
	if before == nil || after == nil || *before == "" {
		return "", errors.New("old_text 必须非空，new_text 必须提供")
	}
	if *before == *after {
		return "", errors.New("新旧文本相同")
	}
	if strings.Count(old, *before) != 1 {
		return "", errors.New("old_text 必须精确且唯一匹配；请重新读取文件")
	}
	// Count overlapping matches as ambiguous too.
	first := strings.Index(old, *before)
	if strings.Contains(old[first+1:], *before) {
		return "", errors.New("old_text 存在重叠匹配")
	}
	return strings.Replace(old, *before, *after, 1), nil
}

// Contiguous change preview, not a Git patch; preserve unchanged prefix/suffix.
func changePreview(file, old, next string) Diff {
	d := Diff{File: file}
	lines := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.SplitAfter(s, "\n")
	}
	a, b := lines(old), lines(next)
	if len(a) > 0 && a[len(a)-1] == "" {
		a = a[:len(a)-1]
	}
	if len(b) > 0 && b[len(b)-1] == "" {
		b = b[:len(b)-1]
	}
	i, j := 0, 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	for j < len(a)-i && j < len(b)-i && a[len(a)-1-j] == b[len(b)-1-j] {
		j++
	}
	var sb strings.Builder
	for _, l := range a[i : len(a)-j] {
		sb.WriteString("-" + strings.TrimSuffix(l, "\n") + "\n")
		d.Deletions++
	}
	for _, l := range b[i : len(b)-j] {
		sb.WriteString("+" + strings.TrimSuffix(l, "\n") + "\n")
		d.Additions++
	}
	d.Patch = sb.String()
	return d
}
