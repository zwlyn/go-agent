//go:build windows && amd64

package main

import (
	"context"
	"fmt"
	"syscall"
	"unsafe"
)

var nativeDiagnostics browserDiagnostics
var diagnosticEvents = [...]string{"Runtime.consoleAPICalled", "Runtime.exceptionThrown", "Log.entryAdded", "Network.requestWillBeSent", "Network.responseReceived", "Network.loadingFailed", "Network.loadingFinished"}
var diagnosticHandlers [len(diagnosticEvents)]struct {
	cb       callback
	vt       [4]uintptr
	receiver uintptr
	token    int64
}

// SDK ICoreWebView2::GetDevToolsProtocolEventReceiver (slot 42), receiver
// add_DevToolsProtocolEventReceived (slot 3), event args get_ParameterObjectAsJson (slot 3).
// Keep COM callbacks/receivers alive for the lifetime of the child window.
func registerBrowserDiagnostics() error {
	for i, name := range diagnosticEvents {
		h := &diagnosticHandlers[i]
		if hr := com(view, 42, ptr(p(name)), ptr(&h.receiver)); failed(hr) || h.receiver == 0 {
			return fmt.Errorf("无法注册浏览器诊断 %s: 0x%x", name, uint32(hr))
		}
		eventName := name
		invoke := syscall.NewCallback(func(self, sender, args uintptr) uintptr {
			var mem uintptr
			if failed(com(args, 3, ptr(&mem))) || mem == 0 {
				nativeDiagnostics.drop()
				return 0
			}
			defer call(ole, "CoTaskMemFree", mem)
			n := 0
			for n < 256<<10 && *(*uint16)(unsafe.Pointer(mem + uintptr(n)*2)) != 0 {
				n++
			}
			if n == 256<<10 {
				nativeDiagnostics.drop()
				return 0
			}
			raw := []byte(syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(mem)), n)))
			nativeDiagnostics.event(eventName, raw, browserNavEpoch.Load())
			return 0
		})
		browserHandler(&h.cb, &h.vt, "e2fda4be-5456-406c-a261-3d452138362c", invoke)
		if hr := com(h.receiver, 3, ptr(&h.cb), ptr(&h.token)); failed(hr) {
			return fmt.Errorf("无法订阅浏览器诊断 %s: 0x%x", name, uint32(hr))
		}
	}
	return nil
}
func (nativeBrowserBackend) Diagnostics(a browserAction) (string, error) {
	return nativeDiagnostics.report(a), nil
}
func initializeBrowserDiagnostics(ctx context.Context, b *browserAutomation) error {
	for _, method := range []string{"Runtime.enable", "Log.enable", "Network.enable"} {
		if e := b.cdp(ctx, method, map[string]any{}, nil); e != nil {
			return fmt.Errorf("%s: %w", method, e)
		}
	}
	var v struct {
		ErrorText string `json:"errorText"`
	}
	if e := b.cdp(ctx, "Page.navigate", map[string]any{"url": dest}, &v); e != nil {
		return e
	}
	if v.ErrorText != "" {
		// Keep a failed initial navigation inspectable; only protocol setup failure is fatal.
		browserNavFailed.Store(true)
		browserLoading.Store(false)
	}
	return nil
}
