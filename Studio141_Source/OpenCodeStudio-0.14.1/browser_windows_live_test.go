//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Optional real WebView2 test: build the Studio EXE first, then set
// STUDIO_BROWSER_TEST_EXE to its absolute path on an interactive Windows desktop.
// It opens a visible browser, uses a local controlled HTML fixture, no model API.
func TestBrowserWindowsLive(t *testing.T) {
	exe := os.Getenv("STUDIO_BROWSER_TEST_EXE")
	if exe == "" {
		t.Skip("set STUDIO_BROWSER_TEST_EXE on an interactive Windows desktop")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/fail" {
			http.Error(w, "fixture failure", 500)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><title>Browser fixture</title><body><label for="name">Name</label><input id="name"><button id="save" onclick="document.getElementById('result').textContent='Saved '+document.getElementById('name').value">Save</button><p role="status" id="result">Not saved</p><script>console.error("fixture-console-error");fetch("/api/fail?secret=fixture-query-secret").then(r=>{document.getElementById("result").textContent="API "+r.status});</script><div style="height:1800px">Bottom of fixture</div></body></html>`)
	}))
	defer server.Close()
	cmd := exec.Command(exe, "--browser-view")
	in, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	kill := func() { _ = cmd.Process.Kill(); _ = in.Close(); _ = out.Close() }
	defer func() { kill(); <-done }()
	p := newBrowserPipe(in, out, kill)
	id := uid()
	if e = json.NewEncoder(in).Encode(browserRequest{URL: server.URL, Bridge: "127.0.0.1:1", Agent: true, ID: id}); e != nil {
		t.Fatal(e)
	}
	act := func(a browserAction) browserReply {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		a.ID = id
		r, e := p.request(ctx, a)
		if e != nil {
			t.Fatal(a.Action, e)
		}
		return r
	}
	ref := func(out, role, name string) string {
		t.Helper()
		for _, l := range strings.Split(out, "\n") {
			f := strings.Fields(l)
			if len(f) >= 3 && strings.HasPrefix(f[0], "e") && f[1] == role && strings.Contains(l, `"`+name+`"`) {
				return f[0]
			}
		}
		t.Fatal("missing element", role, name, out)
		return ""
	}
	act(browserAction{Action: "status"})
	rWait := act(browserAction{Action: "wait", Condition: "text", Query: "API 500", TimeoutMS: 10000})
	if !strings.Contains(rWait.Text, "wait: met") {
		t.Fatal(rWait)
	}
	console := act(browserAction{Action: "console", ErrorsOnly: true})
	if !strings.Contains(console.Text, "fixture-console-error") {
		t.Fatal(console)
	}
	network := act(browserAction{Action: "network", ErrorsOnly: true})
	if !strings.Contains(network.Text, `"status":500`) || strings.Contains(network.Text, "fixture-query-secret") {
		t.Fatal(network)
	}
	r := act(browserAction{Action: "snapshot"})
	act(browserAction{Action: "fill", Ref: ref(r.Text, "textbox", "Name"), Text: "中文 Alice"})
	r = act(browserAction{Action: "snapshot"})
	act(browserAction{Action: "click", Ref: ref(r.Text, "button", "Save")})
	r = act(browserAction{Action: "snapshot"})
	if !strings.Contains(r.Text, "Saved 中文 Alice") {
		t.Fatal("page did not react to actual input and click", r.Text)
	}
	r = act(browserAction{Action: "screenshot"})
	if _, _, e = validateImage("browser.jpg", r.Image); e != nil {
		t.Fatal(e)
	}
	r = act(browserAction{Action: "screenshot", FullPage: true})
	if _, _, e = validateImage("full.jpg", r.Image); e != nil {
		t.Fatal(e)
	}
}
