package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Secondary views share the parent's authenticated loopback server and never open a second Core.
func (b *bridge) openView(w http.ResponseWriter, r *http.Request) {
	var q struct{ SessionID string }
	if e := decode(w, r, &q); e != nil {
		fail(w, 400, e.Error())
		return
	}
	b.core.mu.Lock()
	exists := b.core.sessions[q.SessionID] != nil
	b.core.mu.Unlock()
	if !exists {
		fail(w, 404, "任务不存在")
		return
	}
	exe, e := os.Executable()
	if e != nil {
		fail(w, 500, e.Error())
		return
	}
	u := url.URL{Scheme: "http", Host: b.host, Path: "/", RawQuery: url.Values{"session": {q.SessionID}, "secondary": {"1"}}.Encode(), Fragment: b.token}
	cmd := exec.Command(exe, "--secondary-view")
	cmd.Stdin = strings.NewReader(u.String())
	if e = cmd.Start(); e != nil {
		fail(w, 500, e.Error())
		return
	}
	go cmd.Wait()
	ok(w, true)
}
func runSecondary() error {
	raw, e := io.ReadAll(io.LimitReader(os.Stdin, 4096))
	if e != nil {
		return e
	}
	u, e := url.Parse(string(raw))
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || len(u.Fragment) != 64 || u.Query().Get("secondary") != "1" {
		return fmt.Errorf("无效子窗口地址")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	return launchSecondary(u.String(), filepath.Dir(exe))
}
