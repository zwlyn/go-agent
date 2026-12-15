package main

import (
	"os"
	"strings"
)

// Only the explicitly selected variable is read; no scanning or persistence of secrets.
func resolveEnvKey(name string) (string, string) {
	if name == "" {
		return "", "未提供密钥"
	}
	if s := strings.TrimSpace(os.Getenv(name)); s != "" {
		return s, "进程环境变量 " + name
	}
	if s, scope := persistentEnvKey(name); s != "" {
		return s, scope + "环境变量 " + name
	}
	return "", "环境变量 " + name + " 不存在或为空"
}
