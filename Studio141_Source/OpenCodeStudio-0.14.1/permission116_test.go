package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Actual approval entry points, including the dynamic MCP canonical action.
var approvalActions116 = []string{"write_file", "edit_file", "edit_ranges", "patch", "export_spreadsheet_analysis", "run_command", "webfetch", "websearch", "get_weather", "browser", "mcp_call", "terminal_exec", "write_stdin", "subagent", "opencode_worktree_create", "opencode_worktree_remove", "opencode_session_move"}

func TestFullAccessEveryApproval116(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	for _, action := range approvalActions116 {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			done := make(chan bool, 1)
			go func() { done <- c.approve(ctx, s.ID, action, nil, "fixture") }()
			for {
				select {
				case granted := <-done:
					if !granted {
						t.Fatal("full access did not grant")
					}
					if len(c.permissions.List(s.ID)) != 0 {
						t.Fatal("unexpected pending approval")
					}
					return
				case <-time.After(time.Millisecond):
					if p := c.permissions.List(s.ID); len(p) > 0 {
						_ = c.permissions.Resolve(s.ID, p[0].ID, "reject", nil)
						<-done
						t.Fatal("unexpected approval: " + action)
					}
				}
			}
		})
	}
}

func TestFullAccessWebTools116(t *testing.T) {
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	oldFetch, oldService := publicFetchHTTP, networkServiceHTTP
	defer func() { publicFetchHTTP = oldFetch; networkServiceHTTP = oldService }()
	var fetch, weather, search atomic.Int32
	publicFetchHTTP = &http.Client{Transport: networkRoundTrip(func(r *http.Request) (*http.Response, error) {
		if fetch.Add(1) == 1 {
			v := networkFixture(302, "text/html", "")
			v.Header.Set("Location", "https://example.org/next")
			return v, nil
		}
		return networkFixture(200, "text/html", "<h1>full-access fixture</h1>"), nil
	}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	wc := fixtureWeather(t, &weather)
	networkServiceHTTP = &http.Client{Transport: networkRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "mcp.exa.ai" {
			search.Add(1)
			return networkFixture(200, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"fixture search https://example.org"}]}}`), nil
		}
		return wc.Transport.RoundTrip(r)
	})}
	for _, tc := range []struct{ name, args, want string }{{"webfetch", `{"url":"https://example.com/","format":"text"}`, "full-access fixture"}, {"websearch", `{"query":"fixture"}`, "fixture search"}, {"get_weather", `{"city":"德清","region":"浙江"}`, "12.5"}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			out, _ := c.execute(ctx, s.ID, s.Location.Directory, testCall(uid(), tc.name, tc.args))
			if !strings.Contains(out, tc.want) {
				t.Fatal(out)
			}
			if len(c.permissions.List(s.ID)) != 0 {
				t.Fatal("pending approval")
			}
		})
	}
	if fetch.Load() != 2 || weather.Load() != 2 || search.Load() != 1 {
		t.Fatal(fetch.Load(), weather.Load(), search.Load())
	}
	off := false
	c.mu.Lock()
	c.preferences.NetworkTools = &off
	c.mu.Unlock()
	out, _ := c.execute(context.Background(), s.ID, s.Location.Directory, testCall(uid(), "webfetch", `{"url":"https://example.com/"}`))
	if !strings.Contains(out, "关闭") || fetch.Load() != 2 {
		t.Fatal(out, fetch.Load())
	}
}

func TestPermissionModeMatrix116(t *testing.T) {
	writes := map[string]bool{"write_file": true, "edit_file": true, "edit_ranges": true, "patch": true, "export_spreadsheet_analysis": true}
	netRead := map[string]bool{"webfetch": true, "websearch": true, "get_weather": true}
	for _, mode := range []string{modeAsk, modePlan, modeRead, modeEdit, modeFull} {
		for _, action := range approvalActions116 {
			for _, network := range []bool{false, true} {
				want := approvalAsk
				switch {
				case !network && (netRead[action] || action == "browser"):
					want = approvalDeny
				case (mode == modeRead || mode == modePlan) && !netRead[action]:
					want = approvalDeny
				case mode == modeFull || mode == modeEdit && writes[action]:
					want = approvalAllow
				}
				if got := approvalPolicy(mode, action, network); got != want {
					t.Errorf("mode=%s action=%s network=%t got=%v want=%v", mode, action, network, got, want)
				}
			}
		}
	}
	for _, action := range []string{"unknown_tool", "question"} {
		if approvalPolicy(modeFull, action, true) != approvalDeny {
			t.Fatal(action)
		}
	}
	c, e := NewCore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	s := workflowSession(t, c)
	other := workflowSession(t, c)
	request(t, c, "POST", "/api/session/"+s.ID+"/mode", map[string]any{"mode": modeFull, "confirm": true}, 200)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c.approve(ctx, s.ID, "webfetch", nil, "") || c.approve(context.Background(), "missing", "webfetch", nil, "") {
		t.Fatal("invalid session or canceled approval accepted")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- c.approve(ctx, other.ID, "webfetch", nil, "fixture") }()
	waitFor(t, func() bool { return len(c.permissions.List(other.ID)) == 1 })
	if len(c.permissions.List(s.ID)) != 0 {
		t.Fatal("cross-session authorization")
	}
	off := false
	c.mu.Lock()
	c.preferences.NetworkTools = &off
	c.mu.Unlock()
	p := c.permissions.List(other.ID)[0]
	if e := c.permissions.Resolve(other.ID, p.ID, "once", nil); e != nil {
		t.Fatal(e)
	}
	if <-done {
		t.Fatal("network disabled during approval was not rechecked")
	}
	c.mu.Lock()
	c.sessions[s.ID].Time.Archived = 1
	c.mu.Unlock()
	if c.approve(context.Background(), s.ID, "run_command", nil, "") {
		t.Fatal("archived session granted")
	}
}
