package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"opencode-studio/internal/providerretry"
	"strings"
	"time"
)

const protocolChat = "chat_completions"
const protocolResponses = "responses"
const protocolMessages = "anthropic_messages"

func normalizedBase(s string) string {
	s = strings.TrimSpace(s)
	u, e := url.Parse(s)
	if e != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return s
	}
	p := strings.TrimRight(u.Path, "/")
	for _, suffix := range []string{"/chat/completions", "/responses", "/models", "/messages"} {
		if strings.HasSuffix(p, suffix) {
			p = strings.TrimSuffix(p, suffix)
			break
		}
	}
	if p == "" {
		p = "/v1"
	}
	u.Path = p
	u.RawPath = ""
	return u.String()
}
func (m Model) endpoint(suffix string) string {
	return strings.TrimRight(normalizedBase(m.BaseURL), "/") + suffix
}
func (m Model) wireProtocol() string {
	if m.Protocol == "" && m.Provider != "" {
		if p, ok := profileByID(m.Provider); ok {
			return p.Protocol
		}
	}
	if m.Protocol == protocolResponses || m.Protocol == protocolMessages {
		return m.Protocol
	}
	return protocolChat
}
func (m Model) inferenceURL() string {
	if m.wireProtocol() == protocolMessages {
		return m.endpoint("/messages")
	}
	if m.wireProtocol() == protocolResponses {
		return m.endpoint("/responses")
	}
	return m.endpoint("/chat/completions")
}

func providerError(res *http.Response, key string) error {
	adviceAt := providerretry.Capture(res.Header, time.Now())
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	s := strings.TrimSpace(string(b))
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	var code, kind string
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Code    any             `json:"code"`
		Type    string          `json:"type"`
	}
	if json.Unmarshal(b, &v) == nil {
		code, kind = fmt.Sprint(v.Code), v.Type
		var msg wireError
		if json.Unmarshal(v.Error, &msg) == nil && (msg.Message != "" || msg.Code != nil || msg.Type != "") {
			code, kind = fmt.Sprint(msg.Code), msg.Type
			s = msg.Message
		} else if v.Message != "" {
			s = v.Message
		} else {
			var text string
			if json.Unmarshal(v.Error, &text) == nil {
				s = text
			}
		}
	} else if strings.Contains(strings.ToLower(s), "<html") || strings.Contains(res.Header.Get("Content-Type"), "text/html") {
		s = "服务返回 HTML 页面（可能是 Nginx 网关）"
	}
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	overflow := overflowSignal(code, s) || overflowSignal(kind, s)
	if len([]rune(s)) > 600 {
		s = string([]rune(s)[:600]) + "…"
	}
	advice := ""
	switch res.StatusCode {
	case 401, 403:
		advice = "检查 API Key 和网关认证；若使用环境变量，请确认本程序能读取。"
	case 404:
		advice = "检查 Base URL（通常以 /v1 结尾）、API 协议与模型 ID。"
	case 400, 422:
		advice = "检查模型 ID、协议和请求参数是否受服务支持。"
	case 429:
		advice = "服务限流或额度不足。"
	case 502, 503, 504:
		advice = "检查反向代理及模型服务是否正常。"
	}
	e := &providerHTTPError{status: res.StatusCode, message: fmt.Sprintf("模型 HTTP %d · %s\n%s\n%s", res.StatusCode, res.Request.URL.String(), s, advice), retryAdvice: adviceAt}
	switch res.StatusCode {
	case 400, 413, 422, 500:
		if overflow {
			return &contextOverflowError{e}
		}
	}
	return e
}
func providerRequest(ctx context.Context, m Model, key, method, target string, data any) (*http.Response, error) {
	if !validKeyValue(key) {
		return nil, fmt.Errorf("API Key 格式无效")
	}
	var body io.Reader
	if data != nil {
		b, e := json.Marshal(data)
		if e != nil {
			return nil, e
		}
		limit := 8 << 20
		if m.PDF {
			limit = 32 << 20
		}
		if len(b) > limit {
			return nil, fmt.Errorf("请求超过 %d MiB", limit>>20)
		}
		body = bytes.NewReader(b)
	}
	req, e := http.NewRequestWithContext(ctx, method, target, body)
	if e != nil {
		return nil, e
	}
	if data != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if m.wireProtocol() == protocolMessages {
		req.Header.Set("anthropic-version", "2023-06-01")
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
	} else if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if m.Stream && method == "POST" {
		req.Header.Set("Accept", "text/event-stream")
	} else {
		req.Header.Set("Accept", "application/json")
	}
	res, e := providerHTTP.Do(req)
	if e != nil {
		s := e.Error()
		if key != "" {
			s = strings.ReplaceAll(s, key, "[redacted]")
		}
		return nil, fmt.Errorf("连接模型失败：%s（请检查网络、HTTPS 证书和服务地址）", s)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		return nil, providerError(res, key)
	}
	return res, nil
}

type modelConfigRequest struct {
	Model
	APIKey     string `json:"apiKey"`
	ForgetKey  bool   `json:"forgetKey"`
	TestVision bool   `json:"testVision"`
	TestTools  bool   `json:"testTools"`
}

func (c *Core) probeModel(w http.ResponseWriter, r *http.Request, list bool) {
	var cfg modelConfigRequest
	if e := decode(w, r, &cfg); e != nil {
		fail(w, 400, e.Error())
		return
	}
	m := cfg.Model
	m.BaseURL = normalizedBase(m.BaseURL)
	m.Model = strings.TrimSpace(m.Model)
	validation := m
	if list && validation.Model == "" {
		validation.Model = "list-only"
	}
	if e := validModel(validation); e != nil {
		fail(w, 400, e.Error())
		return
	}
	c.mu.Lock()
	key, source, keyErr := c.modelKey(m, cfg.APIKey, cfg.ForgetKey)
	c.mu.Unlock()
	if keyErr != nil {
		fail(w, 400, keyErr.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if list {
		res, e := providerRequest(ctx, m, key, "GET", m.endpoint("/models"), nil)
		if e != nil {
			fail(w, 400, redactSecret(e.Error(), key)+"\n认证来源："+source)
			return
		}
		defer res.Body.Close()
		var out struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			HasMore bool `json:"has_more"`
		}
		if e = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&out); e != nil || out.Data == nil {
			fail(w, 400, "模型列表不可用或响应格式不兼容；可手动填写实际模型 ID")
			return
		}
		ids := []string{}
		for _, x := range out.Data {
			if x.ID != "" && len(x.ID) <= 300 {
				ids = append(ids, x.ID)
				if len(ids) >= 500 {
					break
				}
			}
		}
		ok(w, map[string]any{"models": ids, "metadata": modelInfoList(m, ids), "partial": out.HasMore || len(out.Data) > len(ids), "baseURL": m.BaseURL, "authSource": source, "endpoint": m.endpoint("/models")})
		return
	}
	// Probe never transmits project files, system prompt, history or callable tools.
	m.Stream = cfg.Stream
	msg := ChatMessage{Role: "user", Content: "Reply with OK only."}
	if cfg.TestTools && cfg.TestVision {
		fail(w, 400, "请分别测试视觉和工具调用")
		return
	}
	expected := ""
	if cfg.TestVision {
		if !m.allowsImages() {
			fail(w, 400, "仅文本模式不能测试图片，请选择自动或视觉模式")
			return
		}
		im, answer, e := visionProbeImage()
		if e != nil {
			fail(w, 500, "生成测试图片失败")
			return
		}
		expected = answer
		msg.Images = []ImageSnapshot{im}
		msg.Content = "The image is a 2 by 2 grid of solid colors. Identify the colors in order: top-left, top-right, bottom-left, bottom-right. Reply only with four English color names separated by spaces, from RED GREEN BLUE YELLOW BLACK WHITE."
	}
	var tools []map[string]any
	if cfg.TestTools {
		msg.Content = "Call studio_probe exactly once with value=studio-ok. Do not reply in text instead of calling the tool."
		tools = []map[string]any{toolDef("studio_probe", "Non-executing connection test", map[string]any{"value": str}, "value")}
	}
	out, _, e := completeWithTools(ctx, m, key, []ChatMessage{msg}, tools, func(string) {})
	if e != nil {
		fail(w, 400, redactSecret(e.Error(), key)+"\n认证来源："+source)
		return
	}
	if cfg.TestTools {
		var args struct {
			Value string `json:"value"`
		}
		if len(out.ToolCalls) != 1 || out.ToolCalls[0].Function.Name != "studio_probe" || json.Unmarshal([]byte(out.ToolCalls[0].Function.Arguments), &args) != nil || args.Value != "studio-ok" {
			fail(w, 400, "接口已响应，但没有返回有效的工具调用；请检查模型是否支持 Function Calling。")
			return
		}
		ok(w, map[string]any{"baseURL": m.BaseURL, "endpoint": m.inferenceURL(), "authSource": source, "reply": "工具调用格式验证通过（未执行任何工具）", "protocol": m.wireProtocol(), "toolTest": true})
		return
	}
	if len(out.ToolCalls) > 0 || strings.TrimSpace(out.Content) == "" {
		fail(w, 400, "接口已响应，但未返回有效的文本回复；请检查模型协议。")
		return
	}
	if cfg.TestVision {
		normalized := strings.Join(strings.Fields(strings.ToUpper(strings.NewReplacer(",", " ", ";", " ", ".", " ", "`", " ", "*", " ").Replace(out.Content))), " ")
		if normalized != expected {
			fail(w, 400, "接口已响应，但测试图片颜色识别未通过。不能确认视觉输入有效。请检查服务端视觉组件、协议和模型配置。预期："+expected+"；返回："+string([]rune(redactSecret(out.Content, key))[:min(200, len([]rune(redactSecret(out.Content, key))))]))
			return
		}
	}
	text := []rune(redactSecret(out.Content, key))
	if len(text) > 200 {
		text = text[:200]
	}
	ok(w, map[string]any{"baseURL": m.BaseURL, "endpoint": m.inferenceURL(), "authSource": source, "reply": string(text), "protocol": m.wireProtocol(), "visionTest": cfg.TestVision})
}

func redactSecret(text, key string) string {
	if key != "" {
		return strings.ReplaceAll(text, key, "[redacted]")
	}
	return text
}
