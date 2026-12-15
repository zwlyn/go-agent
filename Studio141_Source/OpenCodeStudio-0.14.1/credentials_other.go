//go:build !windows

package main

import "errors"

func platformKeyCodec() keyCodec {
	unavailable := func(string, string) (string, error) {
		return "", errors.New("当前系统不支持 Windows DPAPI，请使用环境变量或仅本次运行的密钥")
	}
	return keyCodec{unavailable, unavailable}
}
