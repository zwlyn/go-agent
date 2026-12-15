//go:build windows && amd64

package main

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const browserSupported = true

var browserMode bool
var browserBridge string
var browserEdit, browserEditProc uintptr
var browserButtons [6]uintptr
var navCB, frameCB, popupCB, sourceCB, permissionCB, captureCB callback
var navVT, frameVT, popupVT, sourceVT, permissionVT, captureVT [4]uintptr
var browserTokens [5]int64
var captureStream uintptr

const browserToolbar int32 = 42

func browserGUID(s string) guid {
	b, _ := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	var g guid
	copy(g[:], b)
	g[0], g[1], g[2], g[3] = g[3], g[2], g[1], g[0]
	g[4], g[5] = g[5], g[4]
	g[6], g[7] = g[7], g[6]
	return g
}
func browserHandler(cb *callback, vt *[4]uintptr, iid string, invoke uintptr) {
	*vt = [4]uintptr{syscall.NewCallback(qi), syscall.NewCallback(add), syscall.NewCallback(release), invoke}
	*cb = callback{Vtbl: vt, IID: browserGUID(iid), Refs: 1}
}
func comString(obj uintptr, slot int) string {
	var mem uintptr
	if failed(com(obj, slot, ptr(&mem))) || mem == 0 {
		return ""
	}
	defer call(ole, "CoTaskMemFree", mem)
	a := unsafe.Slice((*uint16)(unsafe.Pointer(mem)), 1<<20)
	i := 0
	for i < len(a) && a[i] != 0 {
		i++
	}
	return syscall.UTF16ToString(a[:i])
}
func browserNav(self, sender, args uintptr) uintptr {
	raw := comString(args, 3)
	if browserAgentID != "" {
		browserNavEpoch.Add(1)
		browserLoading.Store(true)
		browserNavFailed.Store(false)
		_ = com(args, 9, ptr(&browserNavigationID))
	}
	if _, e := browserAddress(raw, browserBridge); e != nil {
		com(args, 8, 1)
		if browserAgentID != "" {
			browserNavFailed.Store(true)
			browserLoading.Store(false)
		}
		return 0
	}
	return 0
}
func browserFrameNav(self, sender, args uintptr) uintptr {
	if _, e := browserAddress(comString(args, 3), browserBridge); e != nil {
		com(args, 8, 1)
	}
	return 0
}
func browserPopup(self, sender, args uintptr) uintptr      { com(args, 6, 1); return 0 }
func browserPermission(self, sender, args uintptr) uintptr { com(args, 7, 2); return 0 } // DENY
func browserSource(self, sender, args uintptr) uintptr {
	if browserAgentID != "" {
		browserNavEpoch.Add(1)
	}
	if browserEdit != 0 && call(user, "GetFocus") != browserEdit {
		call(user, "SetWindowTextW", browserEdit, ptr(p(comString(sender, 4))))
	}
	return 0
}
func browserInit() error {
	// Registration failures are fatal: don't navigate without the isolation controls.
	var settings uintptr
	if hr := com(view, 3, ptr(&settings)); failed(hr) || settings == 0 {
		return fmt.Errorf("读取浏览器设置失败")
	}
	defer com(settings, 2)
	if failed(com(settings, 6, 0)) || failed(com(settings, 16, 0)) {
		return fmt.Errorf("关闭宿主桥接失败")
	}
	if browserAgentID != "" && failed(com(settings, 8, 0)) {
		return fmt.Errorf("无法关闭 Agent 页面脚本弹窗")
	}
	browserHandler(&navCB, &navVT, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", syscall.NewCallback(browserNav))
	browserHandler(&frameCB, &frameVT, "9adbe429-f36d-432b-9ddc-f8881fbd76e3", syscall.NewCallback(browserFrameNav))
	browserHandler(&popupCB, &popupVT, "d4c185fe-c81c-4989-97af-2d3fa7ab5651", syscall.NewCallback(browserPopup))
	browserHandler(&sourceCB, &sourceVT, "3c067f9f-5388-4772-8b48-79f7ef1ab37c", syscall.NewCallback(browserSource))
	browserHandler(&permissionCB, &permissionVT, "15e1c6a3-c72a-4df3-91d7-d097fbec6bfd", syscall.NewCallback(browserPermission))
	for i, x := range []struct {
		slot int
		cb   *callback
	}{{7, &navCB}, {17, &frameCB}, {44, &popupCB}, {11, &sourceCB}, {23, &permissionCB}} {
		if hr := com(view, x.slot, ptr(x.cb), ptr(&browserTokens[i])); failed(hr) {
			return fmt.Errorf("注册浏览器隔离事件失败: 0x%x", uint32(hr))
		}
	}
	return browserRPCInit()
}
func browserGo() {
	if view == 0 {
		return
	}
	n := call(user, "GetWindowTextLengthW", browserEdit)
	if n > 8192 {
		return
	}
	buf := make([]uint16, n+1)
	call(user, "GetWindowTextW", browserEdit, ptr(&buf[0]), n+1)
	raw := strings.TrimSpace(syscall.UTF16ToString(buf))
	if !strings.Contains(raw, "://") && raw != "" {
		if strings.HasPrefix(raw, "localhost") || strings.HasPrefix(raw, "127.0.0.1") || strings.HasPrefix(raw, "[::1]") {
			raw = "http://" + raw
		} else {
			raw = "https://" + raw
		}
	}
	addr, e := browserAddress(raw, browserBridge)
	if e != nil {
		report(e.Error())
		return
	}
	call(user, "SetWindowTextW", browserEdit, ptr(p(addr)))
	call(user, "SetFocus", window)
	if hr := com(view, 5, ptr(p(addr))); failed(hr) {
		report(fmt.Sprintf("导航失败: 0x%x", uint32(hr)))
	}
}
func browserEditWnd(hwnd uintptr, m uint32, w, l uintptr) uintptr {
	if m == 0x100 && w == 13 {
		browserGo()
		return 0
	}
	return call(user, "CallWindowProcW", browserEditProc, hwnd, uintptr(m), w, l)
}
func browserControls() {
	inst := call(kernel, "GetModuleHandleW", 0)
	font := call(syscall.NewLazyDLL("gdi32.dll"), "GetStockObject", 17)
	for i, label := range []string{"←", "→", "刷新", "停止", "打开", "截图"} {
		browserButtons[i] = call(user, "CreateWindowExW", 0, ptr(p("BUTTON")), ptr(p(label)), 0x50010000, 0, 0, 0, 0, window, uintptr(100+i), inst, 0)
		call(user, "SendMessageW", browserButtons[i], 0x30, font, 1)
	}
	browserEdit = call(user, "CreateWindowExW", 0x200, ptr(p("EDIT")), ptr(p(dest)), 0x50810080, 0, 0, 0, 0, window, 200, inst, 0)
	call(user, "SendMessageW", browserEdit, 0x30, font, 1)
	browserEditProc = call(user, "SetWindowLongPtrW", browserEdit, ^uintptr(3), syscall.NewCallback(browserEditWnd))
	browserLayout()
}
func browserLayout() {
	if browserEdit == 0 {
		return
	}
	var r rect
	call(user, "GetClientRect", window, ptr(&r))
	x := int32(6)
	for i := 0; i < 4; i++ {
		w := int32(52)
		call(user, "MoveWindow", browserButtons[i], uintptr(x), 6, uintptr(w), 30, 1)
		x += w + 4
	}
	width := r.R - x - 124
	if width < 60 {
		width = 60
	}
	call(user, "MoveWindow", browserEdit, uintptr(x), 6, uintptr(width), 30, 1)
	x += width + 4
	for i := 4; i < 6; i++ {
		call(user, "MoveWindow", browserButtons[i], uintptr(x), 6, 54, 30, 1)
		x += 58
	}
}
func browserCommand(id uintptr) {
	if view == 0 {
		return
	}
	switch id {
	case 100:
		com(view, 40)
	case 101:
		com(view, 41)
	case 102:
		com(view, 31)
	case 103:
		com(view, 43)
	case 104:
		browserGo()
	case 105:
		browserCapture()
	}
}
func browserCapture() {
	if captureStream != 0 {
		return
	}
	var stream uintptr
	hr := call(ole, "CreateStreamOnHGlobal", 0, 1, ptr(&stream))
	if failed(hr) || stream == 0 {
		report("无法创建截图缓冲区")
		return
	}
	captureStream = stream
	browserHandler(&captureCB, &captureVT, "697e05e9-3d8f-45fa-96f4-8ffe1ededaf5", syscall.NewCallback(browserCaptured))
	if hr = com(view, 30, 0, stream, ptr(&captureCB)); failed(hr) {
		captureStream = 0
		com(stream, 2)
		report("截图请求失败")
	}
}
func browserCaptured(self, hr uintptr) uintptr {
	stream := captureStream
	captureStream = 0
	if stream == 0 {
		return 0
	}
	defer com(stream, 2)
	if failed(hr) {
		report("网页截图失败")
		return 0
	}
	var size uint64
	if failed(com(stream, 5, 0, 2, ptr(&size))) || size == 0 || size > 32<<20 {
		report("截图大小异常或超过32MiB")
		return 0
	}
	if failed(com(stream, 5, 0, 0, 0)) {
		report("截图读取失败")
		return 0
	}
	buf := make([]byte, int(size))
	var got uint32
	if failed(com(stream, 3, ptr(&buf[0]), uintptr(len(buf)), ptr(&got))) || int(got) != len(buf) {
		report("截图读取不完整")
		return 0
	}
	home, e := os.UserHomeDir()
	if e != nil {
		report(e.Error())
		return 0
	}
	dir := filepath.Join(home, "Downloads")
	if st, e := os.Stat(dir); e != nil || !st.IsDir() {
		report("未找到 Downloads 目录，截图未保存")
		return 0
	}
	name := filepath.Join(dir, "StudioBrowser-"+time.Now().Format("20060102-150405")+"-"+uid()[:8]+".png")
	f, e := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e == nil {
		_, e = f.Write(buf)
		if ce := f.Close(); e == nil {
			e = ce
		}
	}
	if e != nil {
		report(e.Error())
	} else {
		call(user, "MessageBoxW", window, ptr(p("截图已保存：\n"+name)), ptr(p("Browser")), 0x40)
	}
	return 0
}
func launchBrowser(address, bridge, dir string) error {
	browserMode = true
	browserBridge = bridge
	loader, e := findLoader(dir)
	if e != nil {
		return e
	}
	if browserAgentID != "" {
		go browserRPCServe()
	}
	return native(address, loader)
}
