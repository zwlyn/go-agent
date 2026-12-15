package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"opencode-studio/internal/runcontrol"
	"sort"
	"strings"
)

// Messages is a separate wire adapter. Keep signed thinking and tool-use blocks
// intact for the same model, never convert opaque state from another protocol.
type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	Signature string          `json:"signature,omitempty"`
	Data      string          `json:"data,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}
type anthropicResult struct {
	Content    []json.RawMessage `json:"content"`
	StopReason string            `json:"stop_reason"`
	Usage      struct {
		Input       int  `json:"input_tokens"`
		Output      int  `json:"output_tokens"`
		CacheRead   *int `json:"cache_read_input_tokens"`
		CacheCreate int  `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Error *wireError `json:"error"`
}

func anthropicInput(history []ChatMessage) ([]map[string]any, string, error) {
	messages := []map[string]any{}
	system := []string{}
	add := func(role string, blocks []any) {
		if len(blocks) == 0 {
			return
		}
		if len(messages) > 0 && messages[len(messages)-1]["role"] == role {
			prev := messages[len(messages)-1]
			prev["content"] = append(prev["content"].([]any), blocks...)
			return
		}
		messages = append(messages, map[string]any{"role": role, "content": blocks})
	}
	for _, h := range history {
		blocks := []any{}
		switch h.Role {
		case "system", "developer":
			system = append(system, h.Content)
		case "user":
			if h.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": h.Content})
			}
			for _, im := range h.Images {
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": im.MIME, "data": im.Data}})
			}
			for _, p := range h.PDFs {
				blocks = append(blocks, map[string]any{"type": "document", "source": map[string]string{"type": "base64", "media_type": "application/pdf", "data": p.Data}})
			}
			add("user", blocks)
		case "assistant":
			if len(h.ResponseItems) > 0 {
				for _, raw := range h.ResponseItems {
					var b anthropicBlock
					if json.Unmarshal(raw, &b) != nil {
						return nil, "", errors.New("无效 Claude 历史块")
					}
					switch b.Type {
					case "text", "thinking", "redacted_thinking", "tool_use":
						blocks = append(blocks, raw)
					default:
						return nil, "", errors.New("Claude 历史块协议不匹配")
					}
				}
			} else {
				if h.Content != "" {
					blocks = append(blocks, map[string]any{"type": "text", "text": h.Content})
				}
				for _, t := range h.ToolCalls {
					var args map[string]any
					if json.Unmarshal([]byte(t.Function.Arguments), &args) != nil || args == nil {
						return nil, "", errors.New("历史工具参数无效")
					}
					blocks = append(blocks, map[string]any{"type": "tool_use", "id": t.ID, "name": t.Function.Name, "input": args})
				}
			}
			add("assistant", blocks)
		case "tool":
			var result any = h.Content
			if len(h.Images)+len(h.PDFs) > 0 {
				parts := []any{map[string]any{"type": "text", "text": h.Content}}
				for _, im := range h.Images {
					parts = append(parts, map[string]any{"type": "image", "source": map[string]string{"type": "base64", "media_type": im.MIME, "data": im.Data}})
				}
				for _, p := range h.PDFs {
					parts = append(parts, map[string]any{"type": "document", "source": map[string]string{"type": "base64", "media_type": "application/pdf", "data": p.Data}})
				}
				result = parts
			}
			add("user", []any{map[string]any{"type": "tool_result", "tool_use_id": h.ToolCallID, "content": result}})
		}
	}
	return messages, strings.Join(system, "\n\n"), nil
}
func anthropicTools(tools []map[string]any) []any {
	out := []any{}
	for _, t := range tools {
		f, ok := t["function"].(map[string]any)
		if !ok {
			continue
		}
		out = append(out, map[string]any{"name": f["name"], "description": f["description"], "input_schema": f["parameters"]})
	}
	return out
}
func parseAnthropic(v anthropicResult) (ChatMessage, Usage, error) {
	out := ChatMessage{Role: "assistant"}
	cached := 0
	if v.Usage.CacheRead != nil {
		cached = *v.Usage.CacheRead
	}
	u := Usage{Prompt: v.Usage.Input + cached + v.Usage.CacheCreate, Completion: v.Usage.Output, CacheHit: v.Usage.CacheRead}
	if v.Error != nil {
		return out, u, classifyWireError("", v.Error)
	}
	switch v.StopReason {
	case "model_context_window_exceeded":
		return out, u, &contextOverflowError{errors.New("Claude model_context_window_exceeded；未执行工具")}
	case "end_turn", "tool_use", "stop_sequence":
	default:
		return out, u, fmt.Errorf("Claude 回复未正常完成（%s）；未执行工具", v.StopReason)
	}
	for _, raw := range v.Content {
		var b anthropicBlock
		if e := json.Unmarshal(raw, &b); e != nil {
			return out, u, e
		}
		switch b.Type {
		case "text":
			out.Content += b.Text
		case "thinking":
			out.Reasoning += b.Thinking
		case "redacted_thinking":
		case "tool_use":
			var args map[string]any
			if b.ID == "" || b.Name == "" || json.Unmarshal(b.Input, &args) != nil || args == nil {
				return out, u, errors.New("Claude 工具调用参数无效")
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: b.ID, Type: "function", Function: FunctionCall{Name: b.Name, Arguments: string(b.Input)}})
		default:
			return out, u, fmt.Errorf("Claude 返回未支持的内容类型：%s", b.Type)
		}
		out.ResponseItems = append(out.ResponseItems, raw)
	}
	if (len(out.ToolCalls) > 0) != (v.StopReason == "tool_use") {
		return out, u, errors.New("Claude 停止原因与工具调用不一致")
	}
	if len(out.ToolCalls) == 0 && out.Content == "" {
		return out, u, errors.New("Claude 没有返回文本或工具调用")
	}
	return out, u, nil
}
func anthropicCompletion(ctx context.Context, m Model, key string, history []ChatMessage, tools []map[string]any, delta func(string)) (ChatMessage, Usage, error) {
	empty := ChatMessage{Role: "assistant"}
	var u Usage
	messages, system, e := anthropicInput(history)
	if e != nil {
		return empty, u, e
	}
	maxTokens := m.MaxOutput
	if maxTokens <= 0 {
		limit := m.Context
		if limit <= 0 {
			limit = 32768
		}
		maxTokens = min(4096, limit/4)
	}
	data := map[string]any{"model": m.Model, "max_tokens": maxTokens, "messages": messages, "stream": m.Stream}
	if system != "" {
		data["system"] = system
	}
	if len(tools) > 0 {
		data["tools"] = anthropicTools(tools)
	}
	res, e := providerRequest(ctx, m, key, "POST", m.inferenceURL(), data)
	if e != nil {
		return empty, u, e
	}
	defer res.Body.Close()
	var v anthropicResult
	if !strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		if e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&v); e != nil {
			return empty, u, e
		}
		out, u, e := parseAnthropic(v)
		if e == nil && out.Content != "" {
			delta(out.Content)
		}
		return out, u, e
	}
	type blockState struct {
		raw     map[string]any
		args    string
		stopped bool
	}
	blocks := map[int]*blockState{}
	started, stopped := false, false
	scan := bufio.NewScanner(io.LimitReader(res.Body, 32<<20))
	scan.Buffer(make([]byte, 8192), 8<<20)
	lines := []string{}
	var streamed int
	consume := func() error {
		if len(lines) == 0 {
			return nil
		}
		raw := strings.Join(lines, "\n")
		lines = nil
		var ev struct {
			Type    string          `json:"type"`
			Index   int             `json:"index"`
			Message anthropicResult `json:"message"`
			Block   map[string]any  `json:"content_block"`
			Delta   struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				Signature   string `json:"signature"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				Output int `json:"output_tokens"`
			} `json:"usage"`
			Error *wireError `json:"error"`
		}
		if e := json.Unmarshal([]byte(raw), &ev); e != nil {
			return e
		}
		if ev.Delta.Text != "" || ev.Delta.Thinking != "" || ev.Delta.Signature != "" || ev.Delta.PartialJSON != "" || ev.Type == "content_block_stop" || ev.Type == "message_stop" {
			runcontrol.MarkModelProgress(ctx)
		}
		switch ev.Type {
		case "ping":
			return nil
		case "error":
			if ev.Error != nil {
				return classifyWireError("", ev.Error)
			}
			return errors.New("Claude SSE 错误")
		case "message_start":
			if started {
				return errors.New("重复 Claude message_start")
			}
			started = true
			v = ev.Message
		case "content_block_start":
			if !started || ev.Index < 0 || ev.Index > 128 || ev.Block == nil || blocks[ev.Index] != nil {
				return errors.New("Claude 内容块索引无效")
			}
			blocks[ev.Index] = &blockState{raw: ev.Block}
		case "content_block_delta":
			b := blocks[ev.Index]
			if b == nil || b.stopped {
				return errors.New("Claude delta 没有活动内容块")
			}
			appendField := func(k, s string) { prev, _ := b.raw[k].(string); b.raw[k] = prev + s; streamed += len(s) }
			switch ev.Delta.Type {
			case "text_delta":
				if b.raw["type"] != "text" {
					return errors.New("Claude 内容块类型不匹配")
				}
				appendField("text", ev.Delta.Text)
				delta(ev.Delta.Text)
			case "thinking_delta":
				if b.raw["type"] != "thinking" {
					return errors.New("Claude 内容块类型不匹配")
				}
				appendField("thinking", ev.Delta.Thinking)
			case "signature_delta":
				if b.raw["type"] != "thinking" {
					return errors.New("Claude 内容块类型不匹配")
				}
				appendField("signature", ev.Delta.Signature)
			case "input_json_delta":
				if b.raw["type"] != "tool_use" {
					return errors.New("Claude 内容块类型不匹配")
				}
				b.args += ev.Delta.PartialJSON
				streamed += len(ev.Delta.PartialJSON)
			default:
				return fmt.Errorf("未支持的 Claude delta：%s", ev.Delta.Type)
			}
			if streamed > 4<<20 {
				return errors.New("Claude SSE 输出超限")
			}
		case "content_block_stop":
			b := blocks[ev.Index]
			if b == nil || b.stopped {
				return errors.New("Claude 内容块结束无效")
			}
			b.stopped = true
			if b.args != "" {
				var args map[string]any
				if json.Unmarshal([]byte(b.args), &args) != nil || args == nil {
					return errors.New("Claude 工具参数未完整返回")
				}
				b.raw["input"] = json.RawMessage(b.args)
			}
		case "message_delta":
			v.StopReason = ev.Delta.StopReason
			v.Usage.Output = ev.Usage.Output
		case "message_stop":
			stopped = true
		}
		return nil
	}
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			if e = consume(); e != nil {
				return empty, u, e
			}
			if stopped {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if e = scan.Err(); e != nil {
		return empty, u, e
	}
	if e = consume(); e != nil {
		return empty, u, e
	}
	if !started || !stopped {
		return empty, u, errors.New("Claude SSE 未正常结束")
	}
	keys := []int{}
	for k := range blocks {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	v.Content = nil
	for _, k := range keys {
		b := blocks[k]
		if !b.stopped {
			return empty, u, errors.New("Claude 内容块未完成")
		}
		raw, e := json.Marshal(b.raw)
		if e != nil {
			return empty, u, e
		}
		v.Content = append(v.Content, raw)
	}
	return parseAnthropic(v)
}
