package main

import (
	"errors"
	"strings"
)

// Provider defaults are independent of individual model IDs, as in OpenCode.
// Only protocols implemented by this client are advertised here.
type ProviderProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	BaseURL    string `json:"baseURL"`
	Protocol   string `json:"protocol"`
	KeyEnv     string `json:"keyEnv"`
	VisionMode string `json:"visionMode"`
}

var providerProfiles = []ProviderProfile{
	{"openai", "OpenAI / ChatGPT API", "https://api.openai.com/v1", protocolResponses, "OPENAI_API_KEY", "auto"},
	{"deepseek", "DeepSeek", "https://api.deepseek.com/v1", protocolChat, "DEEPSEEK_API_KEY", "text_only"},
	{"openrouter", "OpenRouter", "https://openrouter.ai/api/v1", protocolChat, "OPENROUTER_API_KEY", "auto"},
	{"alibaba", "阿里云百炼 / Qwen（中国）", "https://dashscope.aliyuncs.com/compatible-mode/v1", protocolChat, "DASHSCOPE_API_KEY", "auto"},
	{"moonshotai", "Kimi / 月之暗面", "https://api.moonshot.ai/v1", protocolChat, "MOONSHOT_API_KEY", "auto"},
	{"xai", "xAI / Grok", "https://api.x.ai/v1", protocolChat, "XAI_API_KEY", "auto"},
	{"groq", "Groq", "https://api.groq.com/openai/v1", protocolChat, "GROQ_API_KEY", "auto"},
	{"anthropic", "Anthropic / Claude API", "https://api.anthropic.com/v1", protocolMessages, "ANTHROPIC_API_KEY", "auto"},
	{"gemini", "Google Gemini（OpenAI 兼容接口）", "https://generativelanguage.googleapis.com/v1beta/openai", protocolChat, "GEMINI_API_KEY", "auto"},
	{"moonshot-cn", "Kimi / 月之暗面（中国）", "https://api.moonshot.cn/v1", protocolChat, "MOONSHOT_API_KEY", "auto"},
	{"zai", "智谱 GLM（国际）", "https://api.z.ai/api/paas/v4", protocolChat, "ZAI_API_KEY", "auto"},
	{"zhipu", "智谱 GLM（中国）", "https://open.bigmodel.cn/api/paas/v4", protocolChat, "ZHIPU_API_KEY", "auto"},
	{"minimax", "MiniMax（国际）", "https://api.minimax.io/v1", protocolChat, "MINIMAX_API_KEY", "text_only"},
	{"minimax-cn", "MiniMax（中国）", "https://api.minimaxi.com/v1", protocolChat, "MINIMAX_API_KEY", "text_only"},
	{"ollama", "Ollama（本机）", "http://localhost:11434/v1", protocolChat, "", "auto"},
	{"lmstudio", "LM Studio（本机）", "http://localhost:1234/v1", protocolChat, "", "auto"},
	{"compatible", "自定义 / 本地 OpenAI 兼容", "", protocolChat, "", "auto"},
}

func profileByID(id string) (ProviderProfile, bool) {
	for _, p := range providerProfiles {
		if p.ID == id {
			return p, true
		}
	}
	return ProviderProfile{}, false
}
func (m Model) providerKind() string {
	if m.Provider != "" {
		return m.Provider
	}
	for _, p := range providerProfiles {
		if p.BaseURL != "" && normalizedBase(m.BaseURL) == p.BaseURL && (m.Protocol == "" || p.ID == "openai" && m.Protocol != protocolMessages || m.Protocol == p.Protocol) {
			return p.ID
		}
	}
	return "compatible"
}
func (m Model) providerLabel() string {
	if p, ok := profileByID(m.providerKind()); ok {
		return p.Name
	}
	return "自定义"
}
func validateProvider(m Model) error {
	p, ok := profileByID(m.providerKind())
	if !ok {
		return errors.New("未知模型提供商")
	}
	if m.Provider != "" && p.BaseURL != "" && normalizedBase(m.BaseURL) != p.BaseURL {
		return errors.New("提供商地址已改变，请选择自定义提供商（避免将官方 API Key 发往其他地址）")
	}
	limit := m.Context
	if limit <= 0 {
		limit = 32768
	}
	if m.MaxOutput < 0 || m.MaxOutput > 262144 || m.MaxOutput > limit-1024 {
		return errors.New("最大输出 Token 无效，须小于上下文长度")
	}
	switch m.ReasoningEffort {
	case "", "low", "medium", "high", "none", "max", "xhigh", "minimal":
	default:
		return errors.New("无效推理强度")
	}
	if p.ID != "compatible" && p.ID != "openai" && m.wireProtocol() != p.Protocol {
		return errors.New("该提供商未适配所选协议；其他兼容接口请使用自定义配置")
	}
	if p.ID == "openai" && m.wireProtocol() == protocolMessages {
		return errors.New("OpenAI 请使用 Responses 或 Chat Completions")
	}
	if m.ReasoningEffort != "" {
		if info := lookupModelInfo(m); info != nil && !info.Reasoning {
			return errors.New("上游模型目录标记此模型不支持推理强度，请使用服务默认")
		}
		if p.ID == "openai" && m.ReasoningEffort == "max" {
			return errors.New("OpenAI 推理强度不支持 max")
		}
		if p.ID != "openai" && p.ID != "deepseek" {
			return errors.New("当前提供商尚未适配推理强度参数，请使用服务端默认设置")
		}
		if p.ID == "deepseek" && m.wireProtocol() != protocolChat {
			return errors.New("DeepSeek 原生推理设置当前仅支持 Chat Completions")
		}
		if p.ID == "deepseek" && (m.ReasoningEffort == "medium" || m.ReasoningEffort == "xhigh" || m.ReasoningEffort == "minimal") {
			return errors.New("DeepSeek 推理强度请选择 none、low、high 或 max")
		}
	}
	return nil
}
func (m Model) wireSource() string {
	return m.providerKind() + "|" + normalizedBase(m.BaseURL) + "|" + m.wireProtocol() + "|" + m.Model
}

// Never replay opaque provider-specific reasoning across model/endpoint changes.
func providerHistory(m Model, history []ChatMessage) []ChatMessage {
	out := append([]ChatMessage(nil), history...)
	for i := range out {
		h := &out[i]
		if (h.WireSource != "" && h.WireSource != m.wireSource()) || (m.wireProtocol() == protocolMessages && h.WireSource == "") {
			h.Reasoning = ""
			h.ResponseItems = nil
		}
		if m.providerKind() == "openai" && m.wireProtocol() == protocolChat {
			h.Reasoning = ""
		}
		if m.wireProtocol() == protocolChat || (m.providerKind() == "openai" && h.WireSource == "") {
			h.ResponseItems = nil
		}
		if h.WireSource != m.wireSource() || m.wireProtocol() != protocolChat || (m.providerKind() != "gemini" && m.providerKind() != "compatible" && m.providerKind() != "openrouter") {
			h.ToolCalls = append([]ToolCall(nil), h.ToolCalls...)
			for j := range h.ToolCalls {
				h.ToolCalls[j].ExtraContent = nil
			}
		}
		h.WireSource = ""
	}
	return out
}
func applyProviderOptions(m Model, data map[string]any) {
	kind := m.providerKind()
	if m.wireProtocol() == protocolResponses {
		if kind == "openai" && (lookupModelInfo(m) == nil || lookupModelInfo(m).Reasoning) {
			data["include"] = []string{"reasoning.encrypted_content"}
		}
		if m.MaxOutput > 0 {
			data["max_output_tokens"] = m.MaxOutput
		}
		if kind == "openai" && m.ReasoningEffort != "" {
			data["reasoning"] = map[string]string{"effort": m.ReasoningEffort}
		}
		return
	}
	if m.Stream && kind == "openai" {
		data["stream_options"] = map[string]any{"include_usage": true}
	}
	if m.MaxOutput > 0 {
		field := "max_tokens"
		if kind == "openai" || kind == "groq" {
			field = "max_completion_tokens"
		}
		data[field] = m.MaxOutput
	}
	if kind == "openai" && m.ReasoningEffort != "" {
		data["reasoning_effort"] = m.ReasoningEffort
	}
	if kind == "deepseek" && m.ReasoningEffort != "" {
		mode := "enabled"
		if m.ReasoningEffort == "none" {
			mode = "disabled"
		}
		data["thinking"] = map[string]string{"type": mode}
		if mode == "enabled" {
			data["reasoning_effort"] = m.ReasoningEffort
		}
	}
}
func validKeyValue(key string) bool {
	return len(key) <= 16384 && !strings.ContainsAny(key, "\r\n\x00")
}
