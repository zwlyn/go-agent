//go:build windows && amd64

package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var shell32 = syscall.NewLazyDLL("shell32.dll")

// IFileOpenDialog: the same Windows folder-selection UI used by Explorer.
// No PowerShell, npm, or separately distributed DLL is required.
func pickLocalDirectory(initial string) (directorySelection, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr := call(ole, "CoInitializeEx", 0, 2)
	if failed(hr) {
		return directorySelection{}, fmt.Errorf("COM 0x%08x", uint32(hr))
	}
	defer call(ole, "CoUninitialize")
	cls := guid{0x9c, 0x5a, 0x1c, 0xdc, 0x8a, 0xe8, 0xde, 0x4d, 0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}
	iid := guid{0x88, 0x72, 0x7c, 0xd5, 0xad, 0xd4, 0x68, 0x47, 0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}
	shellIID := guid{0x1e, 0x6d, 0x82, 0x43, 0x18, 0xe7, 0xee, 0x42, 0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}
	var dialog uintptr
	hr = call(ole, "CoCreateInstance", ptr(&cls), 0, 1, ptr(&iid), ptr(&dialog))
	if failed(hr) || dialog == 0 {
		return directorySelection{}, fmt.Errorf("IFileOpenDialog 0x%08x", uint32(hr))
	}
	defer com(dialog, 2)
	var options uint32
	hr = com(dialog, 10, ptr(&options))
	if failed(hr) {
		return directorySelection{}, fmt.Errorf("GetOptions 0x%08x", uint32(hr))
	}
	// PICKFOLDERS | FORCEFILESYSTEM | PATHMUSTEXIST | NOCHANGEDIR.
	hr = com(dialog, 9, uintptr(options|0x20|0x40|0x800|0x8))
	if failed(hr) {
		return directorySelection{}, fmt.Errorf("SetOptions 0x%08x", uint32(hr))
	}
	com(dialog, 17, ptr(p("选择项目文件夹")))
	com(dialog, 18, ptr(p("选择文件夹")))
	if initial != "" {
		var item uintptr
		hr = call(shell32, "SHCreateItemFromParsingName", ptr(p(initial)), 0, ptr(&shellIID), ptr(&item))
		if !failed(hr) && item != 0 {
			com(dialog, 12, item)
			com(item, 2)
		}
	}
	// Only use a foreground HWND owned by this process. The standalone Edge
	// preview and secondary views may be in other processes.
	owner := call(user, "GetForegroundWindow")
	var pid uint32
	if owner != 0 {
		call(user, "GetWindowThreadProcessId", owner, ptr(&pid))
		if uintptr(pid) != call(kernel, "GetCurrentProcessId") {
			owner = 0
		}
	}
	hr = com(dialog, 3, owner)
	if uint32(hr) == 0x800704c7 {
		return directorySelection{Cancelled: true}, nil
	}
	if failed(hr) {
		return directorySelection{}, fmt.Errorf("Show 0x%08x", uint32(hr))
	}
	var item uintptr
	hr = com(dialog, 20, ptr(&item))
	if failed(hr) || item == 0 {
		return directorySelection{}, fmt.Errorf("GetResult 0x%08x", uint32(hr))
	}
	defer com(item, 2)
	var value *uint16
	hr = com(item, 5, 0x80058000, ptr(&value))
	if failed(hr) || value == nil {
		return directorySelection{}, fmt.Errorf("GetDisplayName 0x%08x", uint32(hr))
	}
	defer call(ole, "CoTaskMemFree", ptr(value))
	chars := make([]uint16, 0, 260)
	for i := 0; i < 32768; i++ {
		ch := *(*uint16)(unsafe.Add(unsafe.Pointer(value), i*2))
		if ch == 0 {
			return directorySelection{Directory: syscall.UTF16ToString(chars)}, nil
		}
		chars = append(chars, ch)
	}
	return directorySelection{}, fmt.Errorf("文件夹路径过长")
}
