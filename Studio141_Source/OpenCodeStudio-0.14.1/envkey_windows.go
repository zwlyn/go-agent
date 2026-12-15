//go:build windows

package main

import (
	"encoding/binary"
	"strings"
	"syscall"
	"unicode/utf16"
)

// Windows Explorer may have been started before setx updated the registry.
// Read the exact named REG_SZ variable as a fallback, without spawning a shell.
func persistentEnvKey(name string) (string, string) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", ""
	}
	for _, loc := range []struct {
		root        syscall.Handle
		path, scope string
	}{
		{syscall.HKEY_CURRENT_USER, `Environment`, "当前用户持久化"},
		{syscall.HKEY_LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, "系统持久化"},
	} {
		path, _ := syscall.UTF16PtrFromString(loc.path)
		var h syscall.Handle
		if syscall.RegOpenKeyEx(loc.root, path, 0, syscall.KEY_QUERY_VALUE, &h) != nil {
			continue
		}
		var typ, size uint32
		err := syscall.RegQueryValueEx(h, n, nil, &typ, nil, &size)
		if err != nil || typ != syscall.REG_SZ || size < 2 || size > 65536 || size%2 != 0 {
			syscall.RegCloseKey(h)
			continue
		}
		b := make([]byte, size)
		err = syscall.RegQueryValueEx(h, n, nil, &typ, &b[0], &size)
		syscall.RegCloseKey(h)
		if err != nil || typ != syscall.REG_SZ || size%2 != 0 || size > uint32(len(b)) {
			continue
		}
		u := make([]uint16, size/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		s := strings.TrimSpace(strings.TrimRight(string(utf16.Decode(u)), "\x00"))
		if s != "" && !strings.ContainsRune(s, 0) {
			return s, loc.scope
		}
	}
	return "", ""
}
