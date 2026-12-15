package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"opencode-studio/internal/message"
	"opencode-studio/internal/runcontrol"
	"sort"
	"strings"
	"time"
)

type FunctionCall = message.FunctionCall
type ToolCall = message.ToolCall

// The Gemini OpenAI-compatible API requires thought signatures on replayed tool calls.
// Keep only its documented opaque field, not arbitrary provider-supplied JSON.
type GoogleToolExtra = message.GoogleToolExtra
type ChatMessage = message.ChatMessage
type Usage struct {
	Prompt        int                `json:"prompt_tokens"`
	Completion    int                `json:"completion_tokens"`
	PromptDetails *cacheTokenDetails `json:"prompt_tokens_details,omitempty"`
	CacheHit      *int               `json:"prompt_cache_hit_tokens,omitempty"`
}
type ChatResponse struct {
	Choices []struct {
		Message ChatMessage `json:"message"`
		Delta   struct {
			Content   string `json:"content"`
			Reasoning string `json:"reasoning_content"`
			ToolCalls []struct {
				Index *int `json:"index"`
				ToolCall
			} `json:"tool_calls"`
		} `json:"delta"`
		Finish string `json:"finish_reason"`
	} `json:"choices"`
	Usage *Usage     `json:"usage"`
	Error *wireError `json:"error"`
}

var providerHTTP = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 30 * time.Minute}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var errOutputLength = errors.New("模型输出被截断（达到输出限制）；未执行工具")

func completion(ctx context.Context, m Model, key string, history []ChatMessage, delta func(string)) (ChatMessage, Usage, error) {
	return completeWithTools(ctx, m, key, history, definitions(), delta)
}
func completeWithTools(ctx context.Context, m Model, key string, history []ChatMessage, tools []map[string]any, delta func(string)) (ChatMessage, Usage, error) {
	first, idle := modelWaitLimits(m)
	return completeWithWait(ctx, m, key, history, tools, delta, first, idle)
}
func completeWithWait(ctx context.Context, m Model, key string, history []ChatMessage, tools []map[string]any, delta func(string), first, idle time.Duration) (ChatMessage, Usage, error) {
	waitCtx, guard := runcontrol.StartModelWait(ctx, first, idle)
	defer guard.Close()
	out, usage, err := completeProviderWire(waitCtx, m, key, providerHistory(m, history), tools, delta)
	if cause := context.Cause(waitCtx); cause != nil {
		return ChatMessage{}, Usage{}, cause
	}
	if err == nil {
		out.WireSource = m.wireSource()
	}
	return out, usage, err
}
func completeProviderWire(ctx context.Context, m Model, key string, history []ChatMessage, tools []map[string]any, delta func(string)) (ChatMessage, Usage, error) {
	history = pdfModelView(history, m)
	for _, h := range history {
		if len(h.Images) > 0 && !m.allowsImages() {
			return ChatMessage{}, Usage{}, errors.New("当前模型设为仅文本；请在模型设置中切换自动或视觉模式")
		}
	}
	if m.wireProtocol() == protocolMessages {
		return anthropicCompletion(ctx, m, key, history, tools, delta)
	}
	if m.wireProtocol() == protocolResponses {
		return responsesCompletion(ctx, m, key, history, tools, delta)
	}
	out := ChatMessage{Role: "assistant"}
	var usage Usage
	// Do not send protocol-specific persisted items to Chat Completions servers.
	clean := append([]ChatMessage(nil), history...)
	for i := range clean {
		clean[i].ResponseItems = nil
	}
	wire, err := chatWire(clean, m.allowsImages())
	if err != nil {
		return out, usage, err
	}
	data := map[string]any{"model": m.Model, "messages": wire, "stream": m.Stream}
	if len(tools) > 0 {
		data["tools"] = tools
	}
	applyProviderOptions(m, data)
	res, e := providerRequest(ctx, m, key, "POST", m.inferenceURL(), data)
	if e != nil {
		return out, usage, e
	}
	defer res.Body.Close()
	if !strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		var v ChatResponse
		if e = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&v); e != nil {
			return out, usage, e
		}
		if v.Error != nil {
			return out, usage, classifyWireError("模型返回错误: ", v.Error)
		}
		if len(v.Choices) == 0 {
			return out, usage, errors.New("模型未返回 choices")
		}
		if v.Choices[0].Finish == "length" {
			return out, usage, errOutputLength
		}
		if v.Choices[0].Finish == "content_filter" {
			return out, usage, errors.New("模型输出被过滤；未执行工具")
		}
		out = v.Choices[0].Message
		out.Role = "assistant"
		if v.Usage != nil {
			usage = *v.Usage
		}
		if out.Content != "" {
			delta(out.Content)
		}
		return out, usage, nil
	}
	scan := bufio.NewScanner(io.LimitReader(res.Body, 16<<20))
	scan.Buffer(make([]byte, 8192), 2<<20)
	calls := map[int]ToolCall{}
	latestIndex := -1
	done := false
	finished := false
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "[DONE]" {
			done = true
			break
		}
		var v ChatResponse
		if e = json.Unmarshal([]byte(raw), &v); e != nil {
			return out, usage, fmt.Errorf("SSE JSON: %w", e)
		}
		if v.Error != nil {
			return out, usage, classifyWireError("模型流错误: ", v.Error)
		}
		if v.Usage != nil {
			usage = *v.Usage
		}
		if len(v.Choices) == 0 {
			continue
		}
		ch := v.Choices[0]
		if ch.Finish != "" {
			if ch.Finish == "length" {
				return out, usage, errOutputLength
			}
			if ch.Finish == "content_filter" {
				return out, usage, errors.New("模型输出被过滤；未执行工具")
			}
			finished = true
		}
		d := ch.Delta
		progress := d.Content != "" || d.Reasoning != "" || ch.Finish != ""
		for _, tc := range d.ToolCalls {
			if tc.ID != "" || tc.Function.Name != "" || tc.Function.Arguments != "" {
				progress = true
				break
			}
		}
		if progress {
			runcontrol.MarkModelProgress(ctx)
		}
		if d.Content != "" {
			out.Content += d.Content
			delta(d.Content)
		}
		out.Reasoning += d.Reasoning
		for pos, t := range d.ToolCalls {
			// Match omitted indexes by stable ID or batch position. Never merge two known IDs.
			idx := latestIndex
			if t.Index != nil {
				idx = *t.Index
			} else {
				if len(d.ToolCalls) > 1 {
					idx = pos
				}
				if idx < 0 {
					idx = pos
				}
				if t.ID != "" {
					found := false
					for k, c := range calls {
						if c.ID == t.ID {
							idx = k
							found = true
							break
						}
					}
					if !found && calls[idx].ID != "" && calls[idx].ID != t.ID {
						idx = 0
						for {
							if _, ok := calls[idx]; !ok {
								break
							}
							idx++
						}
					}
				}
			}
			if idx < 0 || idx > 31 {
				return out, usage, errors.New("无效工具索引")
			}
			x := calls[idx]
			if t.ID != "" && t.ID != x.ID {
				x.ID += t.ID
			}
			if t.Type != "" && t.Type != "function" {
				return out, usage, errors.New("模型返回未支持的工具类型")
			}
			x.Type = "function"
			x.Function.Name += t.Function.Name
			x.Function.Arguments += t.Function.Arguments
			if t.ExtraContent != nil {
				if len(t.ExtraContent.Google.ThoughtSignature) > 1<<20 {
					return out, usage, errors.New("工具签名超限")
				}
				x.ExtraContent = t.ExtraContent
			}
			calls[idx] = x
			latestIndex = idx
		}
		if len(out.Content)+len(out.Reasoning) > 1<<20 {
			return out, usage, errors.New("模型输出超限")
		}
	}
	if e = scan.Err(); e != nil {
		return out, usage, e
	}
	if (!done && !finished) || (len(calls) > 0 && !finished) {
		return out, usage, errors.New("模型事件流未正常结束")
	}
	idx := []int{}
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		out.ToolCalls = append(out.ToolCalls, calls[i])
	}
	return out, usage, nil
}
