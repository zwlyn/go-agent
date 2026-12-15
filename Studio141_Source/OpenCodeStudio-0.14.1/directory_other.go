//go:build !windows

package main

import "errors"

func pickLocalDirectory(string) (directorySelection, error) {
	return directorySelection{}, errors.New("当前平台不支持 Windows 文件夹选择器")
}
