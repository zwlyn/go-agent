//go:build windows && amd64

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const browserRPCMessage = 0x8001

var browserAgentID string
var browserAgentReader io.Reader
var browserNativeQueue = make(chan nativeBrowserCall, 1)
var browserNativeReady = make(chan struct{})
var browserNavEpoch atomic.Uint64
var browserNavigationID uint64 // UI thread only
var browserLoading, browserNavFailed atomic.Bool
var browserNavDoneCB, browserDevCB, browserDownloadCB callback
var browserNavDoneVT, browserDevVT, browserDownloadVT [4]uintptr
var browserNavDoneToken, browserDownloadToken int64
var browserPending chan nativeBrowserResult // UI thread only

type nativeBrowserResult struct {
	raw  json.RawMessage
	page browserPage
	err  error
}
type nativeBrowserCall struct {
	method string
	args   string
	done   chan nativeBrowserResult
	ctx    context.Context
}
type nativeBrowserBackend struct{}

func setupBrowserAutomation(r io.Reader, id string) { browserAgentID = id; browserAgentReader = r }
func browserNativeStart() {
	if browserAgentID == "" {
		return
	}
	close(browserNativeReady)
}
func browserNavDone(self, sender, args uintptr) uintptr {
	var id uint64
	if failed(com(args, 5, ptr(&id))) || id != browserNavigationID {
		return 0
	}
	var success int32
	if failed(com(args, 3, ptr(&success))) || success == 0 {
		browserNavFailed.Store(true)
	} else {
		browserNavFailed.Store(false)
	}
	browserLoading.Store(false)
	return 0
}
func browserBlockDownload(self, sender, args uintptr) uintptr {
	com(args, 5, 1)
	com(args, 9, 1)
	return 0
}
func browserRPCInit() error {
	if browserAgentID == "" {
		return nil
	}
	browserHandler(&browserNavDoneCB, &browserNavDoneVT, "d33a35bf-1c49-4f98-93ab-006e0533fe1c", syscall.NewCallback(browserNavDone))
	if hr := com(view, 15, ptr(&browserNavDoneCB), ptr(&browserNavDoneToken)); failed(hr) {
		return errors.New("无法注册导航完成事件")
	}
	iid := browserGUID("20d02d59-6df2-42dc-bd06-f98a694b1302")
	var v4 uintptr
	if hr := com(view, 0, ptr(&iid), ptr(&v4)); failed(hr) || v4 == 0 {
		return errors.New("WebView2 Runtime 太旧，无法启用 Agent 下载隔离")
	}
	defer com(v4, 2)
	browserHandler(&browserDownloadCB, &browserDownloadVT, "efedc989-c396-41ca-83f7-07f845a55724", syscall.NewCallback(browserBlockDownload))
	if hr := com(v4, 75, ptr(&browserDownloadCB), ptr(&browserDownloadToken)); failed(hr) {
		return errors.New("无法注册下载拦截")
	}
	return registerBrowserDiagnostics()
}
func browserDevDone(self, hr, result uintptr) uintptr {
	done := browserPending
	browserPending = nil
	if done == nil {
		return 0
	}
	if failed(hr) {
		done <- nativeBrowserResult{err: fmt.Errorf("CDP 操作失败: 0x%08x", uint32(hr))}
		return 0
	}
	if result == 0 {
		done <- nativeBrowserResult{err: errors.New("CDP 返回空结果")}
		return 0
	}
	// WebView2 passes a null-terminated UTF-16 string owned by the callback.
	// Bound conversion before allocating; no retained COM pointer.
	n := 0
	for n < 8<<20 && *(*uint16)(unsafe.Pointer(result + uintptr(n)*2)) != 0 {
		n++
	}
	if n == 8<<20 {
		done <- nativeBrowserResult{err: errors.New("CDP 响应超过上限")}
		return 0
	}
	raw := []byte(syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(result)), n)))
	done <- nativeBrowserResult{raw: raw}
	return 0
}
func browserNativeDispatch() {
	select {
	case q := <-browserNativeQueue:
		if q.ctx.Err() != nil {
			q.done <- nativeBrowserResult{err: q.ctx.Err()}
			return
		}
		if view == 0 {
			q.done <- nativeBrowserResult{err: errors.New("浏览器未就绪")}
			return
		}
		if q.method == "" {
			q.done <- nativeBrowserResult{page: browserPage{URL: comString(view, 4), Title: comString(view, 48), Epoch: browserNavEpoch.Load(), Loading: browserLoading.Load(), Failed: browserNavFailed.Load()}}
			return
		}
		if browserPending != nil {
			q.done <- nativeBrowserResult{err: errors.New("上一次 CDP 请求尚未完成")}
			return
		}
		browserPending = q.done
		browserHandler(&browserDevCB, &browserDevVT, "5c4889f0-5ef6-4c5a-952c-d8f1b92d0574", syscall.NewCallback(browserDevDone))
		if hr := com(view, 36, ptr(p(q.method)), ptr(p(q.args)), ptr(&browserDevCB)); failed(hr) {
			browserPending = nil
			q.done <- nativeBrowserResult{err: fmt.Errorf("CDP 启动失败: 0x%x", uint32(hr))}
		}
	default:
	}
}
func nativeBrowserRequest(ctx context.Context, method, args string) (nativeBrowserResult, error) {
	q := nativeBrowserCall{method: method, args: args, done: make(chan nativeBrowserResult, 1), ctx: ctx}
	select {
	case <-ctx.Done():
		return nativeBrowserResult{}, ctx.Err()
	case browserNativeQueue <- q:
	}
	if call(user, "PostMessageW", window, browserRPCMessage, 0, 0) == 0 {
		return nativeBrowserResult{}, errors.New("浏览器已关闭")
	}
	select {
	case <-ctx.Done():
		return nativeBrowserResult{}, ctx.Err()
	case r := <-q.done:
		return r, r.err
	}
}
func (nativeBrowserBackend) CDP(ctx context.Context, method string, args any) (json.RawMessage, error) {
	b, e := json.Marshal(args)
	if e != nil {
		return nil, e
	}
	r, e := nativeBrowserRequest(ctx, method, string(b))
	return r.raw, e
}
func (nativeBrowserBackend) Page(ctx context.Context) (browserPage, error) {
	r, e := nativeBrowserRequest(ctx, "", "")
	return r.page, e
}
func browserRPCServe() {
	if browserAgentID == "" {
		return
	}
	<-browserNativeReady
	b := browserAutomation{backend: nativeBrowserBackend{}, bridge: browserBridge}
	sc := bufio.NewScanner(browserAgentReader)
	sc.Buffer(make([]byte, 4096), 64<<10)
	enc := json.NewEncoder(os.Stdout)
	initCtx, initCancel := context.WithTimeout(context.Background(), 15*time.Second)
	initErr := initializeBrowserDiagnostics(initCtx, &b)
	initCancel()
	if initErr != nil {
		_ = enc.Encode(browserReply{Error: "浏览器初始化失败: " + initErr.Error()})
		call(user, "PostMessageW", window, 0x10, 0, 0)
		return
	}
	for sc.Scan() {
		var a browserAction
		var r browserReply
		if e := json.Unmarshal(sc.Bytes(), &a); e != nil {
			r.Error = e.Error()
		} else if a.Action != "status" && validateBrowserAction(a, browserBridge) != nil {
			r.Error = "invalid browser operation"
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			r = b.action(ctx, a)
			timed := ctx.Err() != nil
			cancel()
			if timed {
				r.Error = "浏览器操作超时；窗口将关闭，不自动重放"
				_ = enc.Encode(r)
				call(user, "PostMessageW", window, 0x10, 0, 0)
				return
			}
		}
		if e := enc.Encode(r); e != nil {
			break
		}
	}
	call(user, "PostMessageW", window, 0x10, 0, 0)
}
