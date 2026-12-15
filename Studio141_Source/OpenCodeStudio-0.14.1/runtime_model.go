package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Validate the whole envelope before executing even the first call. Schema and
// permission checks remain in Tool Engine and are returned as paired results.
func validateModelTurn(out ChatMessage) error {
	if len(out.ToolCalls) > 16 {
		return errors.New("单轮工具调用超限")
	}
	seen := map[string]bool{}
	for _, t := range out.ToolCalls {
		if strings.TrimSpace(t.ID) == "" || seen[t.ID] || strings.TrimSpace(t.Function.Name) == "" || !json.Valid([]byte(t.Function.Arguments)) || !strings.HasPrefix(strings.TrimSpace(t.Function.Arguments), "{") {
			return errors.New("模型返回无效工具调用")
		}
		seen[t.ID] = true
	}
	return nil
}

// Shared model-turn retry policy: only explicit HTTP rejections before streamed
// output qualify. No execution or tool replay occurs here. Overflow recovery is
// a separate projection concern owned by the caller.
func requestModelTurn(ctx context.Context, m Model, key string, h []ChatMessage, tools []map[string]any, delta func(string), onRetry func(int, time.Duration)) (ChatMessage, Usage, error) {
	for attempt := 0; ; attempt++ {
		if e := ctx.Err(); e != nil {
			return ChatMessage{}, Usage{}, e
		}
		out, u, e := completeWithTools(ctx, m, key, h, tools, delta)
		if e == nil {
			return out, u, validateModelTurn(out)
		}
		delay, ok := retryDelay(e, attempt, time.Now())
		if !ok {
			return out, u, e
		}
		if onRetry != nil {
			onRetry(attempt+1, delay)
		}
		if e = waitRetry(ctx, delay); e != nil {
			return ChatMessage{}, Usage{}, e
		}
	}
}
