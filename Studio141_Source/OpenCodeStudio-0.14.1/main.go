package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
)

//go:embed web/*
var assets embed.FS

func uid() string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}

type bridge struct {
	browser     browserWindows
	token, host string
	life        *pageLifecycle
	core        *Core
	initErr     error
}

func newBridge(host string) *bridge {
	root, e := os.UserConfigDir()
	b := &bridge{token: uid() + uid(), host: host, life: newPageLifecycle(), initErr: e}
	if e == nil {
		b.core, b.initErr = NewCore(filepath.Join(root, "OpenCodeStudio", "go-engine"))
		if b.core != nil {
			b.core.browserManager = &b.browser
			b.core.browserHost = host
		}
	}
	return b
}
func fail(w http.ResponseWriter, code int, s string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": s})
}
func ok(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"data": v})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	limit := int64(2 << 20)
	if _, yes := v.(*PromptRequest); yes {
		limit = 32 << 20
	}
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v)
}
func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != b.host {
		fail(w, 403, "invalid host")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	if r.URL.Path == "/healthz" && r.Method == "GET" {
		io.WriteString(w, "studio-ready")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/studio/") {
		if r.Header.Get("X-Studio-Token") != b.token || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+b.host) {
			fail(w, 403, "无效客户端凭据")
			return
		}
		b.life.touch()
		if r.URL.Path == "/studio/heartbeat" && r.Method == "POST" {
			ok(w, true)
			return
		}
		if r.URL.Path == "/studio/exit" && r.Method == "POST" {
			ok(w, true)
			if f, x := w.(http.Flusher); x {
				f.Flush()
			}
			b.life.stop()
			return
		}
		if b.initErr != nil {
			fail(w, 500, b.initErr.Error())
			return
		}
		if b.browserRoute(w, r) {
			return
		}
		if r.URL.Path == "/studio/open-view" && r.Method == "POST" {
			b.openView(w, r)
			return
		}
		b.core.route(w, r)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		fail(w, 405, "method")
		return
	}
	sub, _ := fs.Sub(assets, "web")
	http.FileServer(http.FS(sub)).ServeHTTP(w, r)
}
func main() {
	preview := flag.Bool("preview", false, "Edge preview")
	headless := flag.Bool("headless", false, "serve only")
	browser := flag.Bool("browser-view", false, "isolated browser workspace")
	secondary := flag.Bool("secondary-view", false, "open a shared session window")
	benchmarkDir := flag.String("benchmark-dir", "", "interactive synthetic benchmark; new output directory")
	benchmarkOptimized := flag.Bool("benchmark-optimized", true, "enable adaptive tools and stable prompt in benchmark")
	benchmarkScenario := flag.String("benchmark-scenario", "pricing", "pricing, ledger, sql, discovery, alternate, long_context")
	benchmarkPolicy := flag.String("benchmark-policy", "", "override benchmark switches: off, adaptive, cache, both")
	flag.Parse()
	if *benchmarkDir != "" {
		adaptive, cache := *benchmarkOptimized, *benchmarkOptimized
		switch *benchmarkPolicy {
		case "":
		case "off":
			adaptive, cache = false, false
		case "adaptive":
			adaptive, cache = true, false
		case "cache":
			adaptive, cache = false, true
		case "both":
			adaptive, cache = true, true
		default:
			fmt.Fprintln(os.Stderr, "invalid benchmark policy")
			os.Exit(1)
		}
		r, e := runBridgeScenarioPolicy(*benchmarkDir, adaptive, cache, *benchmarkScenario)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		if !r.Success {
			os.Exit(2)
		}
		return
	}
	if *browser {
		if e := runBrowserView(); e != nil {
			report(e.Error())
		}
		return
	}
	if *secondary {
		if e := runSecondary(); e != nil {
			report(e.Error())
		}
		return
	}
	if cache, e := os.UserCacheDir(); e == nil {
		dir := filepath.Join(cache, "OpenCodeStudio", "logs")
		if os.MkdirAll(dir, 0700) == nil {
			logPath = filepath.Join(dir, "startup.log")
		}
	}
	root, lockErr := os.UserConfigDir()
	if lockErr != nil {
		report(lockErr.Error())
		return
	}
	release, lockErr := acquireDataDir(filepath.Join(root, "OpenCodeStudio", "go-engine"))
	if lockErr != nil {
		report(lockErr.Error())
		return
	}
	defer release()
	studioLog("Go engine 0.14.2-dev starting")
	b, srv, e := startBridge()
	if e != nil {
		report(e.Error())
		return
	}
	defer srv.Close()
	if b.initErr != nil {
		report(b.initErr.Error())
		return
	}
	defer b.core.Close()
	defer b.browser.closeAll()
	address := "http://" + b.host + "/#" + b.token
	if *headless {
		fmt.Println(address)
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt)
		<-ch
		return
	}
	exe, _ := os.Executable()
	if err := launch(address, filepath.Dir(exe), *preview, b.life); err != nil {
		studioLog("Launch error: %v", err)
		report(err.Error())
	}
}
