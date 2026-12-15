package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"opencode-studio/internal/storage"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

type boundedGitOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedGitOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buf.Len()
	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	_, _ = b.buf.Write(p)
	return n, nil
}
func (b *boundedGitOutput) String() string { return b.buf.String() }
func reviewGit(ctx context.Context, root string, limit int, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	argv := append([]string{"-C", root, "--literal-pathspecs", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	hideProcess(cmd)
	cmd.WaitDelay = 2 * time.Second
	for _, v := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(v, "=", 2)[0])
		if strings.HasPrefix(k, "GIT_") {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, errout := &boundedGitOutput{limit: limit}, &boundedGitOutput{limit: 4096}
	cmd.Stdout = out
	cmd.Stderr = errout
	if e := cmd.Run(); e != nil {
		return "", fmt.Errorf("Git: %w %s", e, strings.TrimSpace(errout.String()))
	}
	if out.truncated {
		return "", errors.New("Git 输出超出安全上限，请缩小工作范围")
	}
	return out.String(), nil
}
func verifyReviewRoot(ctx context.Context, root string) error {
	top, e := reviewGit(ctx, root, 8192, "rev-parse", "--show-toplevel")
	if e != nil {
		return e
	}
	top = strings.TrimRight(top, "\r\n")
	a, e := filepath.EvalSymlinks(top)
	if e != nil {
		return e
	}
	b, e := filepath.EvalSymlinks(root)
	if e != nil {
		return e
	}
	if projectKey(a) != projectKey(b) {
		return errors.New("Git 审查需要打开仓库根目录或工作树根目录")
	}
	return nil
}

type gitChange struct {
	Path     string `json:"path"`
	Original string `json:"original,omitempty"`
	Status   string `json:"status"`
}

func gitChanges(ctx context.Context, root string) ([]gitChange, error) {
	if e := verifyReviewRoot(ctx, root); e != nil {
		return nil, e
	}
	s, e := reviewGit(ctx, root, 2<<20, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if e != nil {
		return nil, e
	}
	p := strings.Split(s, "\x00")
	out := []gitChange{}
	for i := 0; i < len(p); i++ {
		v := p[i]
		if v == "" {
			continue
		}
		if len(v) < 4 || v[2] != ' ' || !utf8.ValidString(v) {
			return nil, errors.New("无法解析 Git 状态")
		}
		f := gitChange{Path: v[3:], Status: v[:2]}
		if strings.ContainsAny(f.Status, "RC") {
			i++
			if i >= len(p) || p[i] == "" || !utf8.ValidString(p[i]) {
				return nil, errors.New("Git 重命名记录不完整")
			}
			f.Original = p[i]
		}
		out = append(out, f)
		if len(out) > 2000 {
			return nil, errors.New("变更文件超过 2000 个，请缩小工作区")
		}
	}
	return out, nil
}

type gitDetail struct {
	gitChange
	Staged      string `json:"staged"`
	Unstaged    string `json:"unstaged"`
	RevertToken string `json:"revertToken,omitempty"`
	Note        string `json:"note,omitempty"`
}

func reviewDetail(ctx context.Context, root, path string) (gitDetail, error) {
	var d gitDetail
	changes, e := gitChanges(ctx, root)
	if e != nil {
		return d, e
	}
	for _, f := range changes {
		if f.Path == path {
			d.gitChange = f
			break
		}
	}
	if d.Path == "" {
		return d, errors.New("该文件已无变更，请刷新")
	}
	if d.Status == "??" {
		p, e := workspacePath(root, path, false)
		if e != nil {
			d.Note = e.Error()
			return d, nil
		}
		s, e := readEditText(p, 256<<10)
		if e != nil {
			d.Note = "未跟踪文件为二进制或过大，不能预览"
			return d, nil
		}
		var b strings.Builder
		b.WriteString("@@ 新文件 @@\n")
		if s != "" {
			for _, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
				b.WriteString("+" + strings.TrimSuffix(l, "\r") + "\n")
			}
		}
		d.Unstaged = b.String()
		return d, nil
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", "--ignore-submodules=all", "--unified=3"}
	paths := []string{"--", path}
	if d.Original != "" {
		paths = append(paths, d.Original)
	}
	if d.Status[0] != ' ' {
		d.Staged, e = reviewGit(ctx, root, 512<<10, append(append(append([]string{}, args...), "--cached"), paths...)...)
		if e != nil {
			d.Note = "暂存差异：" + e.Error()
		}
	}
	if d.Status[1] != ' ' {
		d.Unstaged, e = reviewGit(ctx, root, 512<<10, append(append([]string{}, args...), paths...)...)
		if e != nil {
			d.Note += " 未暂存差异：" + e.Error()
		}
	}
	if d.Status[1] == 'M' && (d.Status[0] == ' ' || d.Status[0] == 'M' || d.Status[0] == 'A') && d.Original == "" && d.Note == "" && strings.Contains(d.Unstaged, "\n@@ ") {
		p, e := workspacePath(root, path, false)
		if e == nil {
			if projectKey(p) == projectKey(filepath.Join(root, filepath.FromSlash(path))) {
				old, e := readEditText(p, rangeEditLimit)
				if e == nil {
					idx, e := reviewGit(ctx, root, rangeEditLimit, "show", ":"+path)
					attrs, ae := reviewGit(ctx, root, 8192, "check-attr", "-z", "filter", "working-tree-encoding", "ident", "--", path)
					parts := strings.Split(attrs, "\x00")
					plain := ae == nil && len(parts) == 10
					for i := 2; i < len(parts)-1; i += 3 {
						if parts[i] != "unspecified" && parts[i] != "unset" {
							plain = false
						}
					}
					if plain && e == nil && utf8.ValidString(idx) && !strings.ContainsRune(idx, 0) && uniformEditorText(old) && uniformEditorText(idx) {
						d.RevertToken = snapshotHash(root + "\x00" + path + "\x00" + d.Status + "\x00" + snapshotHash(old) + snapshotHash(idx) + snapshotHash(d.Unstaged))
					}
				}
			}
		}
	}
	return d, nil
}
func uniformEditorText(s string) bool {
	t := strings.ReplaceAll(s, "\r\n", "")
	return !strings.Contains(t, "\r") && !(strings.Contains(s, "\r\n") && strings.Contains(t, "\n"))
}
func (c *Core) manualWriteAllowed(root string, s *Session) error {
	if s.Time.Archived != 0 {
		return errors.New("归档任务不可修改文件")
	}
	for id, x := range c.sessions {
		if (c.active[id] != nil || c.jobBusy(id)) && (contained(root, x.Location.Directory) || contained(x.Location.Directory, root)) {
			return errors.New("工作区有前台或后台任务，请先停止")
		}
	}
	return nil
}
func (c *Core) studioReviewRoute(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/preferences/model-picker" {
		c.mu.Lock()
		defer c.mu.Unlock()
		type pref struct {
			Favorites []string `json:"favorites"`
			Recent    []string `json:"recent"`
		}
		f := filepath.Join(c.root, "model-picker.json")
		v := pref{[]string{}, []string{}}
		if r.Method == "GET" {
			if b, e := os.ReadFile(f); e == nil {
				if e = json.Unmarshal(b, &v); e != nil {
					fail(w, 500, e.Error())
					return true
				}
			} else if !os.IsNotExist(e) {
				fail(w, 500, e.Error())
				return true
			}
			ok(w, v)
			return true
		}
		if r.Method != "POST" {
			fail(w, 405, "method")
			return true
		}
		if e := decode(w, r, &v); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		clean := func(a []string, n int) []string {
			out := []string{}
			seen := map[string]bool{}
			for _, id := range a {
				if _, ok := c.models[id]; ok && !seen[id] && len(out) < n {
					seen[id] = true
					out = append(out, id)
				}
			}
			return out
		}
		v.Favorites = clean(v.Favorites, 100)
		v.Recent = clean(v.Recent, 12)
		if e := storage.WriteJSON(f, v); e != nil {
			fail(w, 500, e.Error())
			return true
		}
		ok(w, v)
		return true
	}
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/api/session/") || len(seg) != 3 || seg[1] != "git" {
		return false
	}
	if r.Method != "POST" {
		fail(w, 405, "method")
		return true
	}
	var q struct{ Path, Token string }
	if e := decode(w, r, &q); e != nil {
		fail(w, 400, e.Error())
		return true
	}
	c.mu.Lock()
	s := c.sessions[seg[0]]
	if s == nil {
		c.mu.Unlock()
		fail(w, 404, "任务不存在")
		return true
	}
	root := s.Location.Directory
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if seg[2] == "revert" {
		defer c.mu.Unlock()
		if e := c.manualWriteAllowed(root, s); e != nil {
			fail(w, 409, e.Error())
			return true
		}
		d, e := reviewDetail(ctx, root, q.Path)
		if e != nil || q.Token == "" || d.RevertToken != q.Token {
			fail(w, 409, "差异已变化或不支持回滚，请刷新")
			return true
		}
		p, e := workspacePath(root, q.Path, false)
		if e != nil {
			fail(w, 409, e.Error())
			return true
		}
		old, e := readEditText(p, rangeEditLimit)
		if e != nil {
			fail(w, 409, e.Error())
			return true
		}
		idx, e := reviewGit(ctx, root, rangeEditLimit, "show", ":"+q.Path)
		if e != nil || snapshotHash(root+"\x00"+q.Path+"\x00"+d.Status+"\x00"+snapshotHash(old)+snapshotHash(idx)+snapshotHash(d.Unstaged)) != q.Token {
			fail(w, 409, "文件或暂存内容已变化")
			return true
		}
		if e = saveWorkspaceText(root, q.Path, snapshotHash(old), idx); e != nil {
			fail(w, 409, e.Error())
			return true
		}
		ok(w, true)
		return true
	}
	c.mu.Unlock()
	switch seg[2] {
	case "status":
		v, e := gitChanges(ctx, root)
		if e != nil {
			fail(w, 400, e.Error())
		} else {
			ok(w, v)
		}
	case "detail":
		v, e := reviewDetail(ctx, root, q.Path)
		if e != nil {
			fail(w, 400, e.Error())
		} else {
			ok(w, v)
		}
	default:
		fail(w, 404, "未知 Git 操作")
	}
	return true
}
