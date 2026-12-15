package main

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestStartupReadinessAndPageHandoff(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	b, s, e := startBridge()
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	c := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer c.CloseIdleConnections()
	base := "http://" + b.host
	r, e := c.Get(base + "/")
	if e != nil {
		t.Fatal(e)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !bytes.Contains(body, []byte("OpenCode Studio")) {
		t.Fatal("embedded UI not ready")
	}
	done := make(chan error, 1)
	// Launcher exits before the first browser request. The bridge still responds.
	go func() { done <- b.life.wait(context.Background(), time.Second, 5*time.Millisecond) }()
	request := func(path, token string) int {
		q, _ := http.NewRequest("POST", base+path, nil)
		q.Header.Set("X-Studio-Token", token)
		r, e := c.Do(q)
		if e != nil {
			t.Fatal(e)
		}
		_, err := io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		return r.StatusCode
	}
	if n := request("/studio/exit", "wrong"); n != 403 {
		t.Fatal(n)
	}
	time.Sleep(40 * time.Millisecond)
	select {
	case <-done:
		t.Fatal("premature service shutdown")
	default:
	}
	if n := request("/studio/heartbeat", b.token); n != 200 {
		t.Fatal(n)
	}
	if n := request("/studio/exit", b.token); n != 200 {
		t.Fatal(n)
	}
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("explicit exit not delivered")
	}
}
func TestPageTimeoutAndRefresh(t *testing.T) {
	p := newPageLifecycle()
	p.last = time.Now().Add(-time.Minute)
	if !p.expired(time.Now(), time.Second) {
		t.Fatal("should expire")
	}
	p.touch()
	if p.expired(time.Now(), time.Second) {
		t.Fatal("heartbeat should refresh")
	}
	if e := p.wait(context.Background(), 20*time.Millisecond, 5*time.Millisecond); e != nil {
		t.Fatal(e)
	}
}
func TestLoaderRejectsInvalidPackage(t *testing.T) {
	if _, e := loaderBytes([]byte("not zip")); e == nil {
		t.Fatal("invalid ZIP accepted")
	}
	for _, name := range []string{"build/native/x86/WebView2Loader.dll", "build/native/x64/WebView2Loader.dll"} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		w, _ := z.Create(name)
		w.Write([]byte("not DLL"))
		z.Close()
		if _, e := loaderBytes(b.Bytes()); e == nil {
			t.Fatal("invalid DLL accepted")
		}
	}
}
