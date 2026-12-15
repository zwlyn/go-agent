package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const commandLogMax = 8 << 20
const sessionLogMax = 64 << 20
const commandPreview = 8 << 10

func validLogID(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 16 && len(s) == 32 && strings.ToLower(s) == s
}
func (c *Core) logDir(id string) string { return filepath.Join(c.root, "tool-logs", id) }

type commandCapture struct {
	file                 *os.File
	id                   string
	head, tail           []byte
	total, stored, limit int64
	failed               bool
	release              func()
}

func (c *Core) newCommandCapture(id string) *commandCapture {
	x := &commandCapture{}
	c.logMu.Lock()
	defer c.logMu.Unlock()
	if c.logReservations == nil {
		c.logReservations = map[string]map[string]int64{}
	}
	if c.logReservations[id] == nil {
		c.logReservations[id] = map[string]int64{}
	}
	if !validLogID(id) {
		return x
	}
	dir, e := c.checkedLogDir(id, true)
	if e != nil {
		return x
	}
	entries, e := os.ReadDir(dir)
	if e != nil || len(entries) >= 1024 {
		return x
	}
	var used int64
	for _, f := range entries {
		if reserved, ok := c.logReservations[id][strings.TrimSuffix(f.Name(), ".log")]; ok {
			used += reserved
			continue
		}
		if st, e := f.Info(); e == nil && st.Mode().IsRegular() {
			used += st.Size()
		}
	}
	x.limit = min(int64(commandLogMax), int64(sessionLogMax)-used)
	if x.limit <= 0 {
		return x
	}
	x.id = uid()
	x.file, e = os.OpenFile(filepath.Join(dir, x.id+".log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		x.id = ""
		x.file = nil
	} else {
		c.logReservations[id][x.id] = x.limit
		x.release = func() { c.logMu.Lock(); defer c.logMu.Unlock(); delete(c.logReservations[id], x.id) }
	}
	return x
}
func (x *commandCapture) Write(p []byte) (int, error) {
	n := len(p)
	x.total += int64(n)
	if left := commandPreview/2 - len(x.head); left > 0 {
		x.head = append(x.head, p[:min(left, n)]...)
	}
	if n >= commandPreview/2 {
		x.tail = append(x.tail[:0], p[n-commandPreview/2:]...)
	} else {
		if extra := len(x.tail) + n - commandPreview/2; extra > 0 {
			x.tail = append(x.tail[:0], x.tail[extra:]...)
		}
		x.tail = append(x.tail, p...)
	}
	if x.file != nil && !x.failed && x.stored < x.limit {
		k := int(min(int64(n), x.limit-x.stored))
		w, e := x.file.Write(p[:k])
		x.stored += int64(w)
		if e != nil || w != k {
			x.failed = true
		}
	}
	return n, nil
}
func (x *commandCapture) finish() string {
	if x.release != nil {
		defer x.release()
	}
	if x.file != nil {
		if e := x.file.Sync(); e != nil {
			x.failed = true
		}
		if e := x.file.Close(); e != nil {
			x.failed = true
		}
	}
	var b bytes.Buffer
	if x.total <= int64(len(x.head)) {
		b.Write(x.head)
	} else if x.total <= int64(len(x.head)+len(x.tail)) {
		b.Write(x.head)
		b.Write(x.tail[int64(len(x.head)+len(x.tail))-x.total:])
	} else {
		b.Write(x.head)
		b.WriteString("\n[中间输出已省略]\n")
		b.Write(x.tail)
	}
	if x.id != "" {
		fmt.Fprintf(&b, "\n[command_log_id=%s; captured_bytes=%d; total_bytes=%d; read_tool_output for saved bytes]", x.id, x.stored, x.total)
	}
	if x.id == "" || x.failed || x.stored < x.total {
		fmt.Fprintf(&b, "\n[日志不完整或未保存：已存 %d / %d 字节；可能达到磁盘配额或写入失败]", x.stored, x.total)
	}
	return strings.ToValidUTF8(b.String(), "�")
}
func toolLogDefinition() map[string]any {
	return toolDef("read_tool_output", "Read saved command output for THIS chat by log_id; omit log_id to list saved logs (offset pages by entry). Read byte offset starts at 0, max 16384 bytes; follow next_offset. Invalid UTF-8 is replaced; quota-truncated bytes cannot be recovered.", map[string]any{"log_id": str, "offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 16384}})
}
func (c *Core) readToolLog(ctx context.Context, id, args string) (string, error) {
	var a struct {
		ID     string `json:"log_id"`
		Offset int64  `json:"offset"`
		Limit  int    `json:"limit"`
	}
	d := json.NewDecoder(strings.NewReader(args))
	d.DisallowUnknownFields()
	if e := d.Decode(&a); e != nil {
		return "", e
	}
	if d.Decode(new(any)) != io.EOF {
		return "", errors.New("无效日志参数")
	}
	if a.Limit == 0 {
		a.Limit = 8192
	}
	if !validLogID(id) || (a.ID != "" && !validLogID(a.ID)) || a.Offset < 0 || a.Limit < 1 || a.Limit > 16384 {
		return "", errors.New("无效日志 ID 或读取范围")
	}
	if e := ctx.Err(); e != nil {
		return "", e
	}
	if a.ID == "" {
		return c.listToolLogs(id, a.Offset)
	}
	f, st, e := c.openToolLog(id, a.ID)
	if e != nil {
		return "", e
	}
	defer f.Close()
	if a.Offset > st.Size() {
		return "", errors.New("offset 超出日志长度")
	}
	if _, e = f.Seek(a.Offset, io.SeekStart); e != nil {
		return "", e
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(a.Limit)))
	if e != nil {
		return "", e
	}
	next := a.Offset + int64(len(b))
	return fmt.Sprintf("%s\n[log_id=%s; next_offset=%d; saved_bytes=%d; eof=%t]", strings.ToValidUTF8(string(b), "�"), a.ID, next, st.Size(), next >= st.Size()), nil
}

// Logs are local session data, not workspace paths or arbitrary paths supplied by a model.
func (c *Core) checkedLogDir(id string, create bool) (string, error) {
	if !validLogID(id) {
		return "", errors.New("无效会话 ID")
	}
	root, e := filepath.EvalSymlinks(c.root)
	if e != nil {
		return "", e
	}
	base := filepath.Join(root, "tool-logs")
	dir := filepath.Join(base, id)
	// Refuse symlinks/junctions at either directory level before creating anything.
	for _, p := range []string{base, dir} {
		st, e := os.Lstat(p)
		if os.IsNotExist(e) && create {
			if e = os.Mkdir(p, 0700); e != nil && !os.IsExist(e) {
				return "", e
			}
			st, e = os.Lstat(p)
		}
		if e != nil {
			return "", e
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", errors.New("日志目录不是普通目录")
		}
		real, e := filepath.EvalSymlinks(p)
		if e != nil {
			return "", e
		}
		rel, e := filepath.Rel(p, real)
		if e != nil || rel != "." {
			return "", errors.New("日志目录发生重定向")
		}
	}
	return dir, nil
}
func (c *Core) openToolLog(id, log string) (*os.File, os.FileInfo, error) {
	if !validLogID(log) {
		return nil, nil, errors.New("无效日志 ID")
	}
	dir, e := c.checkedLogDir(id, false)
	if e != nil {
		return nil, nil, errors.New("当前聊天无此日志")
	}
	p := filepath.Join(dir, log+".log")
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() > commandLogMax {
		return nil, nil, errors.New("当前聊天无此普通日志")
	}
	f, e := os.Open(p)
	if e != nil {
		return nil, nil, e
	}
	actual, e := f.Stat()
	if e != nil || !os.SameFile(st, actual) {
		f.Close()
		return nil, nil, errors.New("日志文件变化")
	}
	return f, actual, nil
}
func (c *Core) listToolLogs(id string, offset int64) (string, error) {
	dir, e := c.checkedLogDir(id, false)
	if os.IsNotExist(e) {
		return "[No saved logs]", nil
	}
	if e != nil {
		return "", e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return "", e
	}
	type item struct {
		ID       string `json:"log_id"`
		Bytes    int64  `json:"saved_bytes"`
		Modified int64  `json:"modified_ms"`
	}
	items := []item{}
	for _, x := range entries {
		n := strings.TrimSuffix(x.Name(), ".log")
		if !strings.HasSuffix(x.Name(), ".log") || !validLogID(n) {
			continue
		}
		if st, e := x.Info(); e == nil && st.Mode().IsRegular() && st.Size() <= commandLogMax {
			items = append(items, item{n, st.Size(), st.ModTime().UnixMilli()})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Modified == items[j].Modified {
			return items[i].ID < items[j].ID
		}
		return items[i].Modified > items[j].Modified
	})
	if offset > int64(len(items)) {
		return "", errors.New("日志列表 offset 超出范围")
	}
	end := min(int(offset)+50, len(items))
	b, _ := json.Marshal(map[string]any{"logs": items[int(offset):end], "next_offset": end, "eof": end == len(items), "note": "Saved bytes only; may be partial. Consult tool records for execution status."})
	return string(b), nil
}
func (c *Core) toolLogRoute(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/session/") {
		return false
	}
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/")
	if len(seg) != 3 || seg[1] != "tool-log" {
		return false
	}
	if r.Method != "GET" {
		fail(w, 405, "method")
		return true
	}
	c.mu.Lock()
	_, exists := c.sessions[seg[0]]
	c.mu.Unlock()
	if !exists {
		fail(w, 404, "任务不存在")
		return true
	}
	f, st, e := c.openToolLog(seg[0], seg[2])
	if e != nil {
		fail(w, 404, e.Error())
		return true
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=command-"+seg[2]+".log")
	http.ServeContent(w, r, seg[2]+".log", st.ModTime(), f)
	return true
}
