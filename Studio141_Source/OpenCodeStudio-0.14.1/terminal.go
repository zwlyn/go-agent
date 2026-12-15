package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A terminal is an explicitly user-started local process, not a model tool.
// Output offsets are absolute bytes so reconnects can detect a truncated buffer.
const terminalBuffer = 1 << 20
const terminalChunk = 64 << 10

type terminalProcess interface {
	io.Reader
	io.Writer
	Resize(int, int) error
	Stop()
	Wait() (int, error)
}
type terminalSession struct {
	mu                          sync.Mutex
	resizeMu                    sync.Mutex
	Agent                       bool
	inputClosed                 bool
	ID, Owner, Directory, Shell string
	proc                        terminalProcess
	output                      []byte
	base                        int64
	running                     bool
	exit                        int
	err                         string
	cols, rows                  int
	input                       chan []byte
	done                        chan struct{}
	finished                    chan struct{}
}
type terminalInfo struct {
	ID        string `json:"id"`
	Directory string `json:"directory"`
	Shell     string `json:"shell"`
	Running   bool   `json:"running"`
	Exit      int    `json:"exit"`
	Error     string `json:"error,omitempty"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Agent     bool   `json:"agent"`
}

func (t *terminalSession) infoLocked() terminalInfo {
	return terminalInfo{t.ID, t.Directory, t.Shell, t.running, t.exit, t.err, t.cols, t.rows, t.Agent}
}
func (t *terminalSession) info() terminalInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.infoLocked()
}
func (t *terminalSession) appendOutput(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.output = append(t.output, p...)
	if n := len(t.output) - terminalBuffer; n > 0 {
		if n < terminalChunk {
			n = terminalChunk
		}
		copy(t.output, t.output[n:])
		t.output = t.output[:len(t.output)-n]
		t.base += int64(n)
	}
}
func (t *terminalSession) readAt(offset int64) map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	lost := offset < t.base || offset > t.base+int64(len(t.output))
	if lost {
		offset = t.base
	}
	start := int(offset - t.base)
	end := start + terminalChunk
	if end > len(t.output) {
		end = len(t.output)
	}
	return map[string]any{"info": t.infoLocked(), "data": append([]byte{}, t.output[start:end]...), "next": t.base + int64(end), "reset": lost, "more": end < len(t.output)}
}
func (t *terminalSession) send(data string) error {
	if len(data) > 16384 {
		return errors.New("单次输入最多16KiB")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.running || t.inputClosed {
		return errors.New("终端已退出或 stdin 已关闭")
	}
	select {
	case t.input <- []byte(data):
		return nil
	default:
		return errors.New("终端输入队列已满")
	}
}
func (t *terminalSession) resize(cols, rows int) error {
	t.resizeMu.Lock()
	defer t.resizeMu.Unlock()
	if cols < 20 || cols > 300 || rows < 5 || rows > 150 {
		return errors.New("无效终端尺寸")
	}
	t.mu.Lock()
	if !t.running {
		t.mu.Unlock()
		return errors.New("终端已退出")
	}
	if cols == t.cols && rows == t.rows {
		t.mu.Unlock()
		return nil
	}
	t.mu.Unlock()
	if e := t.proc.Resize(cols, rows); e != nil {
		return e
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cols, t.rows = cols, rows
	return nil
}
func (t *terminalSession) stop() { t.proc.Stop() }
func (c *Core) terminalBusy(id string) bool {
	for _, t := range c.terminals {
		if t.Owner == id && t.info().Running {
			return true
		}
	}
	return false
}
func (c *Core) startTerminal(s *Session, shell string, cols, rows int) (*terminalSession, error) {
	return c.startTerminalAt(s, s.Location.Directory, shell, cols, rows, "")
}
func (c *Core) startTerminalAt(s *Session, dir, shell string, cols, rows int, command string) (*terminalSession, error) {
	if c.closed || s.Time.Archived != 0 || s.PendingDirectory != "" {
		return nil, errors.New("任务不可启动终端")
	}
	if cols < 20 || cols > 300 || rows < 5 || rows > 150 {
		return nil, errors.New("无效终端尺寸")
	}
	if len(c.terminals) >= 32 {
		return nil, errors.New("终端记录已达32个，请关闭旧标签")
	}
	n := 0
	for _, t := range c.terminals {
		if t.info().Running {
			n++
		}
	}
	if n >= 8 {
		return nil, errors.New("最多8个运行终端")
	}
	dir, e := checkedDirectory(dir)
	if e != nil {
		return nil, e
	}
	p, e := startTerminalProcess(dir, shell, cols, rows, command)
	if e != nil {
		return nil, e
	}
	t := &terminalSession{ID: uid(), Owner: s.ID, Directory: dir, Shell: shell, proc: p, Agent: command != "", running: true, exit: -1, cols: cols, rows: rows, input: make(chan []byte, 32), done: make(chan struct{}), finished: make(chan struct{})}
	if c.terminals == nil {
		c.terminals = map[string]*terminalSession{}
	}
	c.terminals[t.ID] = t
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		rd := make(chan struct{})
		go func() {
			defer close(rd)
			buf := make([]byte, 8192)
			for {
				n, e := p.Read(buf)
				if n > 0 {
					t.appendOutput(buf[:n])
				}
				if e != nil {
					return
				}
			}
		}()
		wr := make(chan struct{})
		go func() {
			defer close(wr)
			for {
				select {
				case <-t.done:
					return
				case b := <-t.input:
					if _, e := p.Write(b); e != nil {
						t.mu.Lock()
						t.err = "stdin: " + e.Error()
						t.inputClosed = true
						t.mu.Unlock()
						return
					}
				}
			}
		}()
		code, e := p.Wait()
		t.mu.Lock()
		t.inputClosed = true
		t.mu.Unlock()
		close(t.done)
		select {
		case <-rd:
		case <-time.After(2 * time.Second):
		}
		p.Stop()
		select {
		case <-wr:
		case <-time.After(time.Second):
		}
		t.mu.Lock()
		t.running = false
		t.exit = code
		if e != nil {
			t.err = e.Error()
		}
		t.mu.Unlock()
		close(t.finished)
	}()
	return t, nil
}
func (c *Core) terminalRoute(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/terminal/") {
		return false
	}
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/terminal/"), "/")
	if len(seg) < 2 || len(seg) > 3 {
		fail(w, 404, "terminal route")
		return true
	}
	owner, action := seg[0], seg[1]
	c.mu.Lock()
	s := c.sessions[owner]
	if s == nil {
		c.mu.Unlock()
		fail(w, 404, "任务不存在")
		return true
	}
	if action == "list" && r.Method == "GET" {
		out := []terminalInfo{}
		for _, t := range c.terminals {
			if t.Owner == owner {
				out = append(out, t.info())
			}
		}
		c.mu.Unlock()
		ok(w, out)
		return true
	}
	if action == "start" && r.Method == "POST" {
		var q struct {
			Shell      string
			Cols, Rows int
			Confirm    bool
		}
		if e := decode(w, r, &q); e != nil || !q.Confirm {
			c.mu.Unlock()
			fail(w, 400, "请确认以当前系统用户权限启动终端")
			return true
		}
		t, e := c.startTerminal(s, q.Shell, q.Cols, q.Rows)
		c.mu.Unlock()
		if e != nil {
			fail(w, 400, e.Error())
		} else {
			ok(w, t.info())
		}
		return true
	}
	t := c.terminals[action]
	if t == nil || t.Owner != owner || len(seg) != 3 {
		c.mu.Unlock()
		fail(w, 404, "终端不存在")
		return true
	}
	c.mu.Unlock()
	var e error
	switch seg[2] {
	case "read":
		if r.Method != "POST" {
			break
		}
		var q struct{ Offset int64 }
		if e = decode(w, r, &q); e == nil {
			ok(w, t.readAt(q.Offset))
			return true
		}
	case "input":
		if t.Agent {
			fail(w, 403, "Agent 终端仅允许模型通过审批工具输入；可查看或停止")
			return true
		}
		if r.Method != "POST" {
			break
		}
		var q struct{ Data string }
		if e = decode(w, r, &q); e == nil {
			e = t.send(q.Data)
		}
		if e == nil {
			ok(w, true)
			return true
		}
	case "resize":
		if r.Method != "POST" {
			break
		}
		var q struct{ Cols, Rows int }
		if e = decode(w, r, &q); e == nil {
			e = t.resize(q.Cols, q.Rows)
		}
		if e == nil {
			ok(w, true)
			return true
		}
	case "close":
		if r.Method != "POST" {
			break
		}
		t.stop()
		ok(w, true)
		return true
	case "forget":
		if r.Method != "POST" {
			break
		}
		c.mu.Lock()
		if t.info().Running {
			e = errors.New("先停止终端")
		} else {
			delete(c.terminals, t.ID)
		}
		c.mu.Unlock()
		if e == nil {
			ok(w, true)
			return true
		}
	}
	if e == nil {
		e = errors.New("无效操作")
	}
	fail(w, 400, e.Error())
	return true
}
