package main

import (
	"errors"
	"opencode-studio/internal/storage"
	"path/filepath"
	"strings"
)

// Encrypted credentials are stored only in the on-disk model record, never sent to the UI.
type diskModel struct {
	Model
	SealedKey string `json:"sealedKey,omitempty"`
}

type keyCodec struct {
	seal func(string, string) (string, error)
	open func(string, string) (string, error)
}

func credentialScope(m Model) string {
	return "OpenCodeStudio/model/" + m.ID + "/" + normalizedBase(m.BaseURL)
}
func cleanKey(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 7 && strings.EqualFold(s[:7], "Bearer ") {
		s = strings.TrimSpace(s[7:])
	}
	return s
}
func (c *Core) saveModels() error {
	out := make(map[string]diskModel, len(c.models))
	for id, m := range c.models {
		out[id] = diskModel{m, c.sealedKeys[id]}
	}
	return storage.WriteJSON(filepath.Join(c.root, "models.json"), out)
}

// Caller holds c.mu. An unsaved change of endpoint cannot inherit a direct key.
func (c *Core) modelKey(m Model, supplied string, forget bool) (string, string, error) {
	if s := cleanKey(supplied); s != "" {
		return s, "本次输入的 API Key", nil
	}
	if !forget {
		if old, ok := c.models[m.ID]; ok && normalizedBase(old.BaseURL) == normalizedBase(m.BaseURL) {
			if s := c.keys[m.ID]; s != "" {
				return s, "当前运行已保存的 API Key", nil
			}
			if blob := c.sealedKeys[m.ID]; blob != "" {
				s, e := c.codec.open(blob, credentialScope(m))
				if e != nil || s == "" {
					return "", "", errors.New("无法解密已保存的 API Key，请重新输入并保存密钥。")
				}
				return s, "Windows 加密保存的 API Key", nil
			}
		}
	}
	key, source := resolveEnvKey(m.KeyEnv)
	if key != "" {
		return cleanKey(key), source, nil
	}
	if m.KeyEnv != "" {
		return "", source, errors.New("缺少 API Key：" + source + "。请直接输入真实密钥，或清空环境变量名称（仅适用于无需认证的服务）。")
	}
	if p, ok := profileByID(m.providerKind()); ok && p.KeyEnv != "" {
		return "", "未配置密钥", errors.New("此官方提供商需要 API Key，请直接输入密钥或配置环境变量。")
	}
	return "", "未配置密钥（匿名请求）", nil
}
