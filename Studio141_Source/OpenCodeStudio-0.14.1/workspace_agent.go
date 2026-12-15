package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func contained(root, p string) bool {
	rel, e := filepath.Rel(root, p)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}
func safeProjectPath(root, raw string, create bool) (string, error) {
	// No traversal via lexical aliases, symlinks or Windows device/ADS paths.
	if strings.ContainsAny(raw, "\x00:") || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") {
		return "", errors.New("只允许工作区相对路径")
	}
	for _, x := range strings.Split(strings.ReplaceAll(raw, "\\", "/"), "/") {
		base := strings.ToUpper(strings.SplitN(x, ".", 2)[0])
		reserved := base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || ((strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && len(base) == 4 && base[3] >= '1' && base[3] <= '9')
		if x != "." && (strings.HasSuffix(x, ".") || strings.HasSuffix(x, " ") || reserved || strings.ContainsAny(x, "<>|?*\"")) {
			return "", errors.New("文件名包含不安全的 Windows 路径字符")
		}
		if x == ".." || strings.EqualFold(x, ".git") {
			return "", errors.New("禁止访问上级目录或 .git")
		}
	}

	if raw == "" || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.ContainsAny(raw, ":\x00") {
		return "", errors.New("只允许项目内相对路径")
	}
	clean := filepath.Join(root, filepath.Clean(raw))
	if !contained(root, clean) {
		return "", errors.New("路径超出工作区")
	}
	resolved, e := filepath.EvalSymlinks(clean)
	if e != nil && create && os.IsNotExist(e) {
		parent, pe := filepath.EvalSymlinks(filepath.Dir(clean))
		if pe != nil {
			return "", pe
		}
		if !contained(root, parent) {
			return "", errors.New("父目录超出工作区")
		}
		resolved = filepath.Join(parent, filepath.Base(clean))
		if _, se := os.Lstat(clean); se == nil {
			return "", errors.New("拒绝悬空链接或特殊路径")
		}
		e = nil
	}
	if e != nil {
		return "", e
	}
	if !contained(root, resolved) {
		return "", errors.New("链接超出工作区")
	}
	rel, _ := filepath.Rel(root, resolved)
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("禁止直接访问 .git 内部文件")
		}
	}
	return resolved, nil
}
func readSmall(path string) (string, error) {
	st, e := os.Stat(path)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() {
		return "", errors.New("不是普通文件")
	}
	if st.Size() > 128<<10 {
		return "", errors.New("文件超过 128 KiB")
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, (128<<10)+1))
	if e != nil {
		return "", e
	}
	if len(b) > 128<<10 || !utf8.Valid(b) || bytes.Contains(b, []byte{0}) {
		return "", errors.New("文件过大或非 UTF-8 文本")
	}
	return string(b), nil
}

func (c *Core) writeApproved(ctx context.Context, id, root, raw string, content *string, expected *string) (string, *Diff) {
	return c.writeApprovedBounded(ctx, id, root, raw, content, expected, 128<<10, nil)
}

func (c *Core) writeApprovedBounded(ctx context.Context, id, root, raw string, content, expected *string, limit int, preview *Diff) (string, *Diff) {
	errResult := func(e error) (string, *Diff) { return "ERROR: " + e.Error(), nil }
	if content == nil || len(*content) > limit || !utf8.ValidString(*content) || strings.ContainsRune(*content, 0) {
		return errResult(errors.New("无效文本内容"))
	}
	var p string
	var dirs []string
	var e error
	if expected == nil {
		p, dirs, e = plannedWritePath(root, raw)
	} else {
		p, e = safeProjectPath(root, raw, false)
	}
	if e != nil {
		return errResult(e)
	}
	old, e := readEditText(p, limit)
	exists := e == nil
	if e != nil && !os.IsNotExist(e) {
		return errResult(e)
	}
	if expected != nil && (!exists || old != *expected) {
		return errResult(errors.New("编辑前文件变化，请重新读取"))
	}
	var d Diff
	if preview != nil {
		d = *preview
	} else {
		d = changePreview(raw, old, *content)
	}
	action, detail := "write_file", ""
	if expected == nil {
		detail = "变更区间（- 删除 / + 新增）：\n" + d.Patch + "\n完整新内容：\n" + *content
	}
	if expected != nil {
		action = "edit_file"
		if preview != nil {
			action = "edit_ranges"
		}
		detail = "精确编辑差异（- 删除 / + 新增）：\n" + d.Patch
	}
	if !c.approve(ctx, id, action, append([]string{p}, dirs...), detail) {
		return "用户拒绝或任务取消", nil
	}
	if ctx.Err() != nil {
		return errResult(ctx.Err())
	}
	c.fileMu.Lock()
	defer c.fileMu.Unlock()
	if ctx.Err() != nil {
		return errResult(ctx.Err())
	}
	checked, nowDirs, e := plannedWritePath(root, raw)
	if e != nil || checked != p || strings.Join(nowDirs, "\x00") != strings.Join(dirs, "\x00") {
		return errResult(errors.New("审批后路径变化"))
	}
	made, e := createPlannedDirs(root, dirs)
	success := false
	defer func() {
		if !success {
			removeEmptyDirs(made)
		}
	}()
	if e != nil {
		return errResult(e)
	}
	checked, e = safeProjectPath(root, raw, expected == nil)
	if e != nil || checked != p {
		return errResult(errors.New("审批后路径变化"))
	}
	now, e := readEditText(p, limit)
	if (e == nil) != exists || (exists && now != old) || (!exists && !os.IsNotExist(e)) {
		return errResult(errors.New("审批后文件变化，拒绝覆盖"))
	}
	mode := os.FileMode(0644)
	if st, e := os.Stat(p); e == nil {
		mode = st.Mode().Perm()
	}
	f, e := os.CreateTemp(filepath.Dir(p), ".studio-write-*")
	if e != nil {
		return errResult(e)
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(mode); e == nil {
		_, e = f.WriteString(*content)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e == nil {
		if e = ctx.Err(); e == nil {
			checked, e2 := safeProjectPath(root, raw, expected == nil)
			now, e3 := readEditText(p, limit)
			if e2 != nil || checked != p || (e3 == nil) != exists || (exists && now != old) || (!exists && !os.IsNotExist(e3)) {
				e = errors.New("写入前文件或路径再次变化，拒绝覆盖")
			}
		}
		if e == nil {
			e = os.Rename(f.Name(), p)
		}
	}
	if e != nil {
		return errResult(e)
	}
	success = true
	d.AfterSHA256 = textDigest(*content)
	return "文件已写入: " + raw, &d
}
