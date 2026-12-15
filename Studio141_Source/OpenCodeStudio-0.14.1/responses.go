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

type responseItem struct {
	Type      string `json:"type"`
	Status    string `json:"status"`
	Role      string `json:"role"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
	Summary []struct {
		Text string `json:"text"`
	} `json:"summary"`
}
type responseResult struct {
	Status string            `json:"status"`
	Output []json.RawMessage `json:"output"`
	Usage  struct {
		Input   int                `json:"input_tokens"`
		Output  int                `json:"output_tokens"`
		Details *cacheTokenDetails `json:"input_tokens_details"`
	} `json:"usage"`
	Error *wireError `json:"error"`
}

func responseInput(history []ChatMessage) ([]any, string) {
	input := []any{}
	instructions := []string{}
	for _, h := range history {
		switch h.Role {
		case "system", "developer":
			instructions = append(instructions, h.Content)
		case "user":
			parts := []any{map[string]any{"type": "input_text", "text": h.Content}}
			for _, im := range h.Images {
				parts = append(parts, map[string]any{"type": "input_image", "image_url": im.DataURL(), "detail": "auto"})
			}
			for _, p := range h.PDFs {
				parts = append(parts, map[string]any{"type": "input_file", "filename": p.Name, "file_data": p.DataURL()})
			}
			input = append(input, map[string]any{"type": "message", "role": "user", "content": parts})
		case "assistant":
			// Reconstruct messages and calls; carry opaque reasoning items from Responses when present.
			if len(h.ResponseItems) > 0 {
				for _, item := range h.ResponseItems {
					input = append(input, item)
				}
				continue
			}
			if h.Content != "" {
				input = append(input, map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": h.Content}}})
			}
			for _, t := range h.ToolCalls {
				input = append(input, map[string]any{"type": "function_call", "call_id": t.ID, "name": t.Function.Name, "arguments": t.Function.Arguments})
			}
		case "tool":
			var output any = h.Content
			if len(h.Images)+len(h.PDFs) > 0 {
				parts := []any{map[string]any{"type": "input_text", "text": h.Content}}
				for _, im := range h.Images {
					parts = append(parts, map[string]any{"type": "input_image", "image_url": im.DataURL(), "detail": "auto"})
				}
				for _, p := range h.PDFs {
					parts = append(parts, map[string]any{"type": "input_file", "filename": p.Name, "file_data": p.DataURL()})
				}
				output = parts
			}
			input = append(input, map[string]any{"type": "function_call_output", "call_id": h.ToolCallID, "output": output})
		}
	}
	return input, strings.Join(instructions, "\n\n")
}
func responseTools(tools []map[string]any) []map[string]any {
	result := []map[string]any{}
	for _, t := range tools {
		f, yes := t["function"].(map[string]any)
		if !yes {
			continue
		}
		d := map[string]any{"type": "function", "strict": false}
		for k, v := range f {
			d[k] = v
		}
		result = append(result, d)
	}
	return result
}
func parseResponse(v responseResult) (ChatMessage, Usage, error) {
	out := ChatMessage{Role: "assistant"}
	usage := Usage{Prompt: v.Usage.Input, Completion: v.Usage.Output, PromptDetails: v.Usage.Details}
	if v.Error != nil {
		return out, usage, classifyWireError("", v.Error)
	}
	if v.Status != "" && v.Status != "completed" {
		return out, usage, fmt.Errorf("Responses 未完成：%s", v.Status)
	}
	for _, raw := range v.Output {
		var x responseItem
		if e := json.Unmarshal(raw, &x); e != nil {
			return out, usage, e
		}
		switch x.Type {
		case "message":
			for _, p := range x.Content {
				switch p.Type {
				case "output_text":
					out.Content += p.Text
				case "refusal":
					out.Content += p.Refusal
				}
			}
		case "function_call":
			if x.Status != "" && x.Status != "completed" {
				return out, usage, errors.New("Responses 工具调用未完成")
			}
			if x.CallID == "" || x.Name == "" || !json.Valid([]byte(x.Arguments)) {
				return out, usage, errors.New("Responses 工具调用缺少 ID、名称或有效参数")
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{ID: x.CallID, Type: "function", Function: FunctionCall{Name: x.Name, Arguments: x.Arguments}})
		case "reasoning":
			for _, p := range x.Summary {
				out.Reasoning += p.Text + "\n"
			}
		default:
			continue
		}
		// Avoid replay of server-side item IDs that may refer to data not stored by a local provider.
		var item map[string]json.RawMessage
		if e := json.Unmarshal(raw, &item); e != nil {
			return out, usage, e
		}
		if x.Type != "reasoning" {
			delete(item, "id")
		} // call_id remains stable
		if x.Type == "reasoning" {
			if _, yes := item["encrypted_content"]; !yes {
				continue
			}
		}
		b, e := json.Marshal(item)
		if e != nil {
			return out, usage, e
		}
		out.ResponseItems = append(out.ResponseItems, b)
	}
	if len(out.ToolCalls) == 0 && out.Content == "" {
		return out, usage, errors.New("Responses 没有返回文本或工具调用")
	}
	return out, usage, nil
}
func responsesCompletion(ctx context.Context, m Model, key string, history []ChatMessage, tools []map[string]any, delta func(string)) (ChatMessage, Usage, error) {
	empty := ChatMessage{Role: "assistant"}
	var usage Usage
	input, instructions := responseInput(history)
	data := map[string]any{"model": m.Model, "input": input, "stream": m.Stream, "store": false}
	if instructions != "" {
		data["instructions"] = instructions
	}
	if len(tools) > 0 {
		data["tools"] = responseTools(tools)
	}
	applyProviderOptions(m, data)
	res, e := providerRequest(ctx, m, key, "POST", m.inferenceURL(), data)
	if e != nil {
		return empty, usage, e
	}
	defer res.Body.Close()
	if !strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		var v responseResult
		if e = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&v); e != nil {
			return empty, usage, fmt.Errorf("Responses JSON 无效：%w", e)
		}
		out, u, e := parseResponse(v)
		if e == nil && out.Content != "" {
			delta(out.Content)
		}
		return out, u, e
	}
	// Parse SSE records (including multi-line data). Only completed responses may execute tools.
	scan := bufio.NewScanner(io.LimitReader(res.Body, 32<<20))
	scan.Buffer(make([]byte, 8192), 8<<20)
	var lines []string
	var v responseResult
	completed := false
	streamed := ""
	items := map[int]json.RawMessage{}
	consume := func() error {
		if len(lines) == 0 {
			return nil
		}
		raw := strings.Join(lines, "\n")
		lines = nil
		if raw == "[DONE]" {
			return nil
		}
		var ev struct {
			Type        string          `json:"type"`
			Delta       string          `json:"delta"`
			OutputIndex int             `json:"output_index"`
			Item        json.RawMessage `json:"item"`
			Response    responseResult  `json:"response"`
			Message     string          `json:"message"`
			Code        any             `json:"code"`
			Error       *wireError      `json:"error"`
		}
		if e := json.Unmarshal([]byte(raw), &ev); e != nil {
			return fmt.Errorf("Responses SSE JSON: %w", e)
		}
		if ev.Delta != "" || ev.Type == "response.output_item.done" || ev.Type == "response.completed" {
			runcontrol.MarkModelProgress(ctx)
		}
		switch ev.Type {
		case "response.output_text.delta", "response.refusal.delta":
			streamed += ev.Delta
			if len(streamed) > 1<<20 {
				return errors.New("模型文本超限")
			}
			delta(ev.Delta)
		case "response.output_item.done":
			if ev.OutputIndex < 0 || ev.OutputIndex > 128 {
				return errors.New("无效 Responses 输出索引")
			}
			items[ev.OutputIndex] = ev.Item
		case "response.completed":
			v = ev.Response
			completed = true
		case "response.failed", "response.incomplete", "error":
			w := &wireError{Message: ev.Message, Code: ev.Code}
			if ev.Error != nil {
				w = ev.Error
			}
			if ev.Response.Error != nil {
				w = ev.Response.Error
			}
			return classifyWireError("Responses 事件 "+ev.Type+": ", w)
		}
		return nil
	}
	for scan.Scan() {
		line := strings.TrimSuffix(scan.Text(), "\r")
		if line == "" {
			if e = consume(); e != nil {
				return empty, usage, e
			}
			if completed {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			lines = append(lines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if e = scan.Err(); e != nil {
		return empty, usage, e
	}
	if !completed {
		if e = consume(); e != nil {
			return empty, usage, e
		}
	}
	if !completed {
		return empty, usage, errors.New("Responses 流中断：未收到 response.completed，未执行工具")
	}
	if len(v.Output) == 0 && len(items) > 0 {
		indices := []int{}
		for i := range items {
			indices = append(indices, i)
		}
		sort.Ints(indices)
		for _, i := range indices {
			v.Output = append(v.Output, items[i])
		}
	}
	out, u, e := parseResponse(v)
	if e == nil && out.Content != "" {
		if strings.HasPrefix(out.Content, streamed) {
			delta(strings.TrimPrefix(out.Content, streamed))
		} else if streamed == "" {
			delta(out.Content)
		}
	}
	return out, u, e
}
