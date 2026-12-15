package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Browser content is never loaded into the privileged Studio WebView. The
// child receives no Studio token, and has a separate WebView profile.
type browserRequest struct {
	URL    string `json:"url"`
	Bridge string `json:"bridge"`
	Agent  bool   `json:"agent,omitempty"`
	ID     string `json:"id,omitempty"`
}
type browserWindow struct {
	ID       string `json:"id"`
	URL      string `json:"url"`
	Owner    string `json:"owner"`
	Agent    bool   `json:"agent"`
	Title    string `json:"title,omitempty"`
	Status   string `json:"status,omitempty"`
	cmd      *exec.Cmd
	pipe     *browserPipe
	snapshot string
}
type browserWindows struct {
	mu      sync.Mutex
	windows map[string]*browserWindow
	closed  bool
}

func browserAddress(raw, bridge string) (string, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 8192 || strings.ContainsAny(raw, "\x00\r\n\t\\") {
		return "", errors.New("请输入有效 HTTP/HTTPS 地址")
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" {
		return "", errors.New("仅支持 HTTP/HTTPS，不允许带账号密码的 URL")
	}
	port := u.Port()
	if port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return "", errors.New("无效端口")
		}
		port = strconv.Itoa(n)
	}
	if port == "" {
		if u.Scheme == "http" {
			port = "80"
		} else {
			port = "443"
		}
	}
	if b, e := url.Parse("http://" + bridge); e == nil && b.Port() != "" && port == b.Port() {
		return "", errors.New("不能在浏览器工作区打开 Studio 管理服务端口")
	}
	return u.String(), nil
}
func (b *browserWindows) list(owner string) []browserWindow {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []browserWindow{}
	for _, v := range b.windows {
		if v.Owner == owner {
			out = append(out, *v)
		}
	}
	return out
}
func (b *browserWindows) closeOwner(owner string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, v := range b.windows {
		if v.Owner == owner && v.cmd != nil && v.cmd.Process != nil {
			_ = v.cmd.Process.Kill()
		}
	}
}
func (b *browserWindows) closeAll() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for _, v := range b.windows {
		if v.cmd != nil && v.cmd.Process != nil {
			_ = v.cmd.Process.Kill()
		}
	}
}
func (b *bridge) browserRoute(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/studio/browser/") {
		return false
	}
	seg := strings.Split(strings.TrimPrefix(r.URL.Path, "/studio/browser/"), "/")
	if len(seg) != 2 {
		fail(w, 404, "browser route")
		return true
	}
	owner, action := seg[0], seg[1]
	b.core.mu.Lock()
	s := b.core.sessions[owner]
	b.core.mu.Unlock()
	if s == nil {
		fail(w, 404, "任务不存在")
		return true
	}
	mgr := &b.browser
	switch {
	case action == "list" && r.Method == "GET":
		ok(w, mgr.list(owner))
		return true
	case action == "open" && r.Method == "POST":
		if !browserSupported {
			fail(w, 501, "浏览器工作区仅支持 Windows WebView2")
			return true
		}
		var q browserRequest
		if e := decode(w, r, &q); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		addr, e := browserAddress(q.URL, b.host)
		if e != nil {
			fail(w, 400, e.Error())
			return true
		}
		// Serialize opening with session deletion and app shutdown.
		b.core.mu.Lock()
		current := b.core.sessions[owner]
		if b.core.closed || current == nil || current.Time.Archived != 0 || current.PendingDirectory != "" {
			b.core.mu.Unlock()
			fail(w, 409, "任务不可打开浏览器")
			return true
		}
		v, e := mgr.start(owner, addr, b.host, false)
		b.core.mu.Unlock()
		if e != nil {
			fail(w, 500, e.Error())
			return true
		}
		mgr.mu.Lock()
		copy := *v
		mgr.mu.Unlock()
		ok(w, copy)
		return true
	case action == "diagnostics" && r.Method == "POST":
		// Explicit user action; never sends these records to the model.
		var a browserAction
		if e := decode(w, r, &a); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		if (a.Action != "console" && a.Action != "network") || validateBrowserAction(a, b.host) != nil {
			fail(w, 400, "无效诊断请求")
			return true
		}
		v, e := mgr.agentWindow(owner, a.ID)
		if e != nil {
			fail(w, 404, e.Error())
			return true
		}
		reply, e := v.pipe.inspect(a)
		if e != nil {
			fail(w, 409, e.Error())
			return true
		}
		var data json.RawMessage = []byte(reply.Text)
		if !json.Valid(data) {
			fail(w, 500, "无效诊断结果")
			return true
		}
		ok(w, data)
		return true
	case action == "close" && r.Method == "POST":
		var q struct{ ID string }
		if e := decode(w, r, &q); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		v := mgr.windows[q.ID]
		if v == nil || v.Owner != owner {
			fail(w, 404, "浏览器窗口不存在")
			return true
		}
		if e := v.cmd.Process.Kill(); e != nil {
			fail(w, 400, e.Error())
			return true
		}
		ok(w, true)
		return true
	}
	fail(w, 405, "method")
	return true
}
func runBrowserView() error {
	var q browserRequest
	reader := bufio.NewReaderSize(os.Stdin, 16384)
	line, e := reader.ReadSlice('\n')
	if e != nil {
		return e
	}
	if e = json.Unmarshal(line, &q); e != nil {
		return e
	}
	if q.Agent {
		if _, e := hex.DecodeString(q.ID); len(q.ID) != 32 || e != nil {
			return errors.New("invalid browser session")
		}
		setupBrowserAutomation(reader, q.ID)
	}
	addr, e := browserAddress(q.URL, q.Bridge)
	if e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	return launchBrowser(addr, q.Bridge, filepath.Dir(exe))
}
