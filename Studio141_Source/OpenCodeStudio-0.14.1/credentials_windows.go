//go:build windows

package main

import (
	"encoding/base64"
	"errors"
	"runtime"
	"syscall"
	"unsafe"
)

type dataBlob struct {
	size uint32
	data *byte
}

var crypt32 = syscall.NewLazyDLL("crypt32.dll")
var cryptProtect = crypt32.NewProc("CryptProtectData")
var cryptUnprotect = crypt32.NewProc("CryptUnprotectData")
var credentialLocalFree = syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree")

func toBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{uint32(len(b)), &b[0]}
}
func dpapi(b []byte, scope string, decrypt bool) ([]byte, error) {
	if len(b) == 0 || len(b) > 1<<20 {
		return nil, errors.New("密钥数据长度无效")
	}
	entropy := []byte(scope)
	in, extra := toBlob(b), toBlob(entropy)
	var out dataBlob
	proc := cryptProtect
	if decrypt {
		proc = cryptUnprotect
	}
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&in)), 0, uintptr(unsafe.Pointer(&extra)), 0, 0, 1, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(b)
	runtime.KeepAlive(entropy)
	if r == 0 {
		return nil, errors.New("Windows DPAPI 操作失败")
	}
	if out.data != nil {
		defer credentialLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	}
	if out.data == nil || out.size == 0 || out.size > 1<<20 {
		return nil, errors.New("Windows DPAPI 返回无效数据")
	}
	return append([]byte(nil), unsafe.Slice(out.data, int(out.size))...), nil
}
func platformKeyCodec() keyCodec {
	return keyCodec{
		seal: func(key, scope string) (string, error) {
			b, e := dpapi([]byte(key), scope, false)
			if e != nil {
				return "", e
			}
			return base64.StdEncoding.EncodeToString(b), nil
		},
		open: func(blob, scope string) (string, error) {
			b, e := base64.StdEncoding.DecodeString(blob)
			if e != nil {
				return "", e
			}
			p, e := dpapi(b, scope, true)
			return string(p), e
		},
	}
}
