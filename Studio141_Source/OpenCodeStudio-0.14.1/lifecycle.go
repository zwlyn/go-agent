package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"time"
)

// The browser may delegate --app to another process and immediately return.
// Keep the bridge alive based on authenticated page activity, not launcher PID.
type pageLifecycle struct {
	mu   sync.Mutex
	last time.Time
	exit chan struct{}
	once sync.Once
}

func newPageLifecycle() *pageLifecycle {
	return &pageLifecycle{last: time.Now(), exit: make(chan struct{})}
}
func (p *pageLifecycle) touch() { p.mu.Lock(); p.last = time.Now(); p.mu.Unlock() }
func (p *pageLifecycle) expired(now time.Time, timeout time.Duration) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Sub(p.last) >= timeout
}
func (p *pageLifecycle) stop() { p.once.Do(func() { close(p.exit) }) }
func (p *pageLifecycle) wait(ctx context.Context, timeout, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.exit:
			return nil
		case now := <-ticker.C:
			if p.expired(now, timeout) {
				return nil
			}
		}
	}
}
func checkReady(host string) error {
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, e := client.Get("http://" + host + "/healthz")
		if e == nil {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 32))
			r.Body.Close()
			if r.StatusCode == 200 && string(body) == "studio-ready" {
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("本地界面服务启动超时")
}
func startBridge() (*bridge, *http.Server, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, nil, e
	}
	b := newBridge(l.Addr().String())
	srv := &http.Server{Handler: b, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if e := srv.Serve(l); e != nil && !errors.Is(e, http.ErrServerClosed) {
			studioLog("HTTP service error: %v", e)
		}
	}()
	if e = checkReady(b.host); e != nil {
		srv.Close()
		return nil, nil, e
	}
	studioLog("HTTP service ready on %s", b.host)
	return b, srv, nil
}

var logMu sync.Mutex
var logPath string

func studioLog(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	if logPath == "" {
		return
	}
	f, e := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, a...))
}
