package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The picker is a user-facing operation, not an Agent tool. Never hold Core.mu
// while waiting for a user to dismiss a native dialog.
var directoryPickerMu sync.Mutex

type directorySelection struct {
	Directory string `json:"directory"`
	Cancelled bool   `json:"cancelled"`
}

func checkedDirectory(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	// Explorer's Copy as path puts quotes around the complete path.
	if len(dir) >= 2 && dir[0] == '"' && dir[len(dir)-1] == '"' {
		dir = dir[1 : len(dir)-1]
	}
	if dir == "" {
		return "", errors.New("请选择项目文件夹")
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("请输入绝对目录，或点击浏览选择文件夹")
	}
	dir = filepath.Clean(dir)
	info, e := os.Stat(dir)
	if os.IsNotExist(e) {
		return "", errors.New("文件夹不存在，请点击浏览选择已有文件夹，或在选择窗口中新建文件夹")
	}
	if e != nil {
		return "", fmt.Errorf("无法访问文件夹：%w", e)
	}
	if !info.IsDir() {
		return "", errors.New("所选路径是文件，请选择它所在的文件夹")
	}
	resolved, e := filepath.EvalSymlinks(dir)
	if e != nil {
		return "", fmt.Errorf("无法解析文件夹：%w", e)
	}
	return filepath.Clean(resolved), nil
}

func pickerStart(dir string) string {
	// Only walk ancestors of an absolute input. An invalid path must not be
	// interpreted relative to the Studio process's own directory.
	dir = strings.Trim(strings.TrimSpace(dir), `"`)
	if filepath.IsAbs(dir) {
		for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
			if info, e := os.Stat(d); e == nil && info.IsDir() {
				return d
			}
			if filepath.Dir(d) == d {
				break
			}
		}
	}
	if home, e := os.UserHomeDir(); e == nil {
		if d, e := checkedDirectory(home); e == nil {
			return d
		}
	}
	return ""
}

func (c *Core) directoryRoute(w http.ResponseWriter, r *http.Request, pick func(string) (directorySelection, error)) bool {
	path := r.URL.Path
	if path != "/api/directories/pick" && path != "/api/directories/check" && path != "/api/directories/default" {
		return false
	}
	if path == "/api/directories/default" && r.Method == "GET" {
		ok(w, directorySelection{Directory: filepath.Join(c.root, "workspace")})
		return true
	}
	if r.Method != "POST" {
		fail(w, 405, "不支持该操作")
		return true
	}
	var req struct{ Directory string }
	if e := decode(w, r, &req); e != nil {
		fail(w, 400, "目录参数无效")
		return true
	}
	if path == "/api/directories/check" {
		d, e := checkedDirectory(req.Directory)
		if e != nil {
			fail(w, 400, e.Error())
		} else {
			ok(w, directorySelection{Directory: d})
		}
		return true
	}
	if !directoryPickerMu.TryLock() {
		fail(w, 409, "文件夹选择窗口已打开")
		return true
	}
	defer directoryPickerMu.Unlock()
	v, e := pick(pickerStart(req.Directory))
	if e != nil {
		fail(w, 500, "无法打开系统文件夹选择器："+e.Error()+"。也可手动粘贴路径。")
		return true
	}
	if v.Cancelled {
		ok(w, directorySelection{Cancelled: true})
		return true
	}
	v.Directory, e = checkedDirectory(v.Directory)
	if e != nil {
		fail(w, 400, e.Error())
		return true
	}
	ok(w, v)
	return true
}
