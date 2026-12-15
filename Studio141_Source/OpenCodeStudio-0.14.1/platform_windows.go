//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var user = syscall.NewLazyDLL("user32.dll")
var kernel = syscall.NewLazyDLL("kernel32.dll")
var ole = syscall.NewLazyDLL("ole32.dll")

func p(s string) *uint16 { v, _ := syscall.UTF16PtrFromString(s); return v }
func call(d *syscall.LazyDLL, n string, a ...uintptr) uintptr {
	r, _, _ := d.NewProc(n).Call(a...)
	return r
}
func ptr[T any](v *T) uintptr { return uintptr(unsafe.Pointer(v)) }
func com(o uintptr, slot int, a ...uintptr) uintptr {
	vt := *(*uintptr)(unsafe.Pointer(o))
	fn := *(*uintptr)(unsafe.Pointer(vt + uintptr(slot)*8))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{o}, a...)...)
	return r
}
func failed(hr uintptr) bool { return int32(hr) < 0 }

type rect struct{ L, T, R, B int32 }
type msg struct {
	H       uintptr
	M       uint32
	W, L    uintptr
	T       uint32
	X, Y    int32
	Private uint32
}
type wc struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Class                        *uint16
	SmallIcon                          uintptr
}

var window, controller, view uintptr
var dest string
var nativeErr error
var initialized bool
var envCB, ctlCB callback
var envVT, ctlVT [4]uintptr

type guid [16]byte
type callback struct {
	Vtbl *[4]uintptr
	IID  guid
	Refs uint32
}

var unknown = guid{0, 0, 0, 0, 0, 0, 0, 0, 0xc0, 0, 0, 0, 0, 0, 0, 0x46}

func qi(self, iid, out uintptr) uintptr {
	if out == 0 {
		return 0x80004003
	}
	*(*uintptr)(unsafe.Pointer(out)) = 0
	if iid == 0 {
		return 0x80004003
	}
	c := (*callback)(unsafe.Pointer(self))
	g := *(*guid)(unsafe.Pointer(iid))
	if g != unknown && g != c.IID {
		return 0x80004002
	}
	*(*uintptr)(unsafe.Pointer(out)) = self
	c.Refs++
	return 0
}
func add(self uintptr) uintptr {
	c := (*callback)(unsafe.Pointer(self))
	c.Refs++
	return uintptr(c.Refs)
}
func release(self uintptr) uintptr {
	c := (*callback)(unsafe.Pointer(self))
	if c.Refs > 0 {
		c.Refs--
	}
	return uintptr(c.Refs)
}
func resize() {
	if controller == 0 {
		return
	}
	var r rect
	call(user, "GetClientRect", window, ptr(&r))
	if browserMode {
		r.T = browserToolbar
		if r.B < r.T {
			r.B = r.T
		}
		browserLayout()
	}
	com(controller, 6, ptr(&r))
}
func abort(hr uintptr, where string) {
	nativeErr = fmt.Errorf("%s: HRESULT 0x%08x", where, uint32(hr))
	call(user, "PostMessageW", window, 0x10, 0, 0)
}
func environmentDone(self, hr, env uintptr) uintptr {
	if failed(hr) || env == 0 {
		abort(hr, "WebView2 environment")
		return 0
	}
	r := com(env, 3, window, ptr(&ctlCB))
	if failed(r) {
		abort(r, "CreateController")
	}
	return 0
}
func controllerDone(self, hr, c uintptr) uintptr {
	if failed(hr) || c == 0 {
		abort(hr, "WebView2 controller")
		return 0
	}
	controller = c
	com(c, 1)
	r := com(c, 25, ptr(&view))
	if failed(r) || view == 0 {
		abort(r, "GetCoreWebView2")
		return 0
	}
	if browserMode {
		if e := browserInit(); e != nil {
			nativeErr = e
			call(user, "PostMessageW", window, 0x10, 0, 0)
			return 0
		}
	}
	resize()
	com(c, 4, 1)
	// Agent navigation starts only after diagnostic subscriptions and domains are enabled.
	if browserMode && browserAgentID != "" {
		initialized = true
		browserNativeStart()
		call(user, "KillTimer", window, 1)
		return 0
	}
	r = com(view, 5, ptr(p(dest)))
	if failed(r) {
		abort(r, "Navigate")
	} else {
		initialized = true
		if browserMode {
			browserNativeStart()
		}
		call(user, "KillTimer", window, 1)
	}
	return 0
}
func wndProc(hwnd uintptr, m uint32, w, l uintptr) uintptr {
	switch m {
	case browserRPCMessage:
		if browserMode {
			browserNativeDispatch()
			return 0
		}
	case 0x0113:
		if w == 1 && !initialized {
			nativeErr = errors.New("WebView2 初始化超时，请检查运行时及加载 DLL")
			call(user, "KillTimer", hwnd, 1)
			call(user, "DestroyWindow", hwnd)
			return 0
		}
	case 0x111:
		if browserMode {
			browserCommand(w & 0xffff)
			return 0
		}
	case 5:
		if browserMode {
			browserLayout()
		}
		resize()
		return 0
	case 3:
		if controller != 0 {
			com(controller, 23)
		}
	case 2:
		if controller != 0 {
			com(controller, 24)
			com(controller, 2)
			controller = 0
		}
		if view != 0 {
			com(view, 2)
			view = 0
		}
		call(user, "PostQuitMessage", 0)
		return 0
	}
	return call(user, "DefWindowProcW", hwnd, uintptr(m), w, l)
}
func native(url, loaderPath string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	loader, e := syscall.LoadDLL(loaderPath)
	if e != nil {
		return fmt.Errorf("缺少 WebView2Loader.dll：%w", e)
	}
	defer loader.Release()
	create, e := loader.FindProc("CreateCoreWebView2EnvironmentWithOptions")
	if e != nil {
		return e
	}
	hr := call(ole, "CoInitializeEx", 0, 2)
	if failed(hr) {
		return fmt.Errorf("COM 初始化失败 0x%x", hr)
	}
	defer call(ole, "CoUninitialize")
	dest = url
	nativeErr = nil
	initialized = false
	call(user, "SetProcessDPIAware")
	inst := call(kernel, "GetModuleHandleW", 0)
	class := p("OpenCodeStudio")
	cl := wc{Proc: syscall.NewCallback(wndProc), Instance: inst, Class: class, Cursor: call(user, "LoadCursorW", 0, 32512), Background: 6}
	cl.Size = uint32(unsafe.Sizeof(cl))
	if call(user, "RegisterClassExW", ptr(&cl)) == 0 {
		return errors.New("RegisterClassExW failed")
	}
	title := "OpenCode Studio · Go Agent 0.11.8"
	if browserMode {
		title = "OpenCode Studio · Browser（独立工作区）"
		if browserAgentID != "" {
			title = "OpenCode Studio · Agent Browser（自动化专用）"
		}
	}
	window = call(user, "CreateWindowExW", 0, ptr(class), ptr(p(title)), 0x10CF0000, 0x80000000, 0x80000000, 1440, 900, 0, 0, inst, 0)
	if window == 0 {
		return errors.New("CreateWindowExW failed")
	}
	if browserMode {
		browserControls()
	}
	call(user, "ShowWindow", window, 5)
	call(user, "UpdateWindow", window)
	q, a, z := syscall.NewCallback(qi), syscall.NewCallback(add), syscall.NewCallback(release)
	envVT = [4]uintptr{q, a, z, syscall.NewCallback(environmentDone)}
	ctlVT = [4]uintptr{q, a, z, syscall.NewCallback(controllerDone)}
	envCB = callback{Vtbl: &envVT, IID: guid{0x89, 0x33, 0x8a, 0x4e, 0xd8, 0xc9, 0xd2, 0x4b, 0xb6, 0xb5, 0x12, 0x4f, 0xee, 0x6c, 0xc1, 0x4d}, Refs: 1}
	ctlCB = callback{Vtbl: &ctlVT, IID: guid{0xf3, 0x19, 0x48, 0x6c, 0xb7, 0xc9, 0x60, 0x42, 0x81, 0x27, 0xc9, 0xf5, 0xbd, 0xe7, 0xf6, 0x8c}, Refs: 1}
	cache, e := os.UserCacheDir()
	if e != nil {
		return e
	}
	data := filepath.Join(cache, "OpenCodeStudio", "WebView2")
	if browserMode {
		data = filepath.Join(cache, "OpenCodeStudio", "BrowserWebView2")
		if browserAgentID != "" {
			data = filepath.Join(cache, "OpenCodeStudio", "AgentBrowser", browserAgentID)
		}
	}
	if e = os.MkdirAll(data, 0700); e != nil {
		return e
	}
	r, _, _ := create.Call(0, ptr(p(data)), 0, ptr(&envCB))
	if failed(r) {
		call(user, "DestroyWindow", window)
		return fmt.Errorf("WebView2 Runtime 初始化失败 0x%08x", uint32(r))
	}
	call(user, "SetTimer", window, 1, 20000, 0)
	var m msg
	for {
		v := int32(call(user, "GetMessageW", ptr(&m), 0, 0, 0))
		if v <= 0 {
			break
		}
		call(user, "TranslateMessage", ptr(&m))
		call(user, "DispatchMessageW", ptr(&m))
	}
	return nativeErr
}
func report(s string) { call(user, "MessageBoxW", 0, ptr(p(s)), ptr(p("OpenCode Studio")), 0x10) }
func findLoader(dir string) (string, error) {
	// Always use the SDK bundled with this build; no network bootstrap.
	cache, e := os.UserCacheDir()
	if e != nil {
		return "", e
	}
	path, e := resolveBundledLoader(dir, filepath.Join(cache, "OpenCodeStudio", "sdk"))
	if e == nil {
		studioLog("Bundled Microsoft SDK loader ready: %s", path)
	}
	return path, e
}
func launch(url, dir string, preview bool, life *pageLifecycle) error {
	if !preview {
		loader, e := findLoader(dir)
		if e == nil {
			e = native(url, loader)
		}
		if e == nil {
			return nil
		}
		studioLog("Native WebView2 unavailable: %v", e)
		r := call(user, "MessageBoxW", 0, ptr(p(e.Error()+"\n\n是否使用 Edge 独立应用窗口？（预览模式，界面及 Agent 接口相同）")), ptr(p("OpenCode Studio")), 0x24)
		if r != 6 {
			return e
		}
	}
	for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LOCALAPPDATA")} {
		if root == "" {
			continue
		}
		edge := filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe")
		if _, e := os.Stat(edge); e == nil {
			cache, e := os.UserCacheDir()
			if e != nil {
				return e
			}
			// Use an isolated profile so unrelated Edge windows are not affected.
			profile := filepath.Join(cache, "OpenCodeStudio", "Edge")
			previewURL := strings.Replace(url, "/#", "/?preview=1#", 1)
			cmd := exec.Command(edge, "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check", "--app="+previewURL)
			if e = cmd.Start(); e != nil {
				return e
			}
			studioLog("Edge preview started; keeping HTTP service alive independently of browser launcher")
			go func() { e := cmd.Wait(); studioLog("Edge launcher returned: %v (bridge stays alive)", e) }()
			life.touch()
			// Browser handoff is NOT application shutdown. Wait for explicit exit or
			// lack of authenticated page activity for five minutes.
			return life.wait(context.Background(), 5*time.Minute, 5*time.Second)
		}
	}
	return errors.New("未找到 Edge 浏览器。请安装 Microsoft Edge WebView2 Runtime")
}

func launchSecondary(address, dir string) error {
	loader, e := findLoader(dir)
	if e != nil {
		return e
	}
	return native(address, loader)
}
