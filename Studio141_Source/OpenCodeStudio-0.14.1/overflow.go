package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// A provider's explicit input-context rejection, distinct from output truncation,
// authentication, rate limits, generic payload limits and network failures.
type wireError struct {
	Message string `json:"message"`
	Code    any    `json:"code"`
	Type    string `json:"type"`
}
type contextOverflowError struct{ cause error }

func (e *contextOverflowError) Error() string { return e.cause.Error() }
func (e *contextOverflowError) Unwrap() error { return e.cause }
func isContextOverflow(e error) bool          { var x *contextOverflowError; return errors.As(e, &x) }
func overflowSignal(code, message string) bool {
	code = strings.ToLower(strings.TrimSpace(code))
	s := strings.ToLower(message)
	for _, p := range []string{"request entity too large", "payload too large", "request body too large", "body size limit", "maximum number of bytes", "image size exceeds", "file size exceeds"} {
		if strings.Contains(s, p) {
			return false
		}
	}
	switch code {
	case "context_length_exceeded", "context_window_exceeded", "model_context_window_exceeded", "context_overflow", "context_length_error", "input_too_long", "prompt_too_long", "input_length_exceeded", "exceed_context_size_error":
		return true
	}
	for _, p := range []string{"maximum context length", "maximum context window", "context length exceeded", "context_length_exceeded", "context window exceeded", "exceeds the context window", "exceed the context window", "exceeds the available context", "exceed context size", "exceeds the context size", "exceeds the model's context", "exceeds model context", "prompt is too long", "prompt too long", "input is too long", "input length exceeds", "input tokens exceed", "too many input tokens", "request exceeds the available context", "too large for the model's configured input limit", "exceeded this model context window limit", "greater than the context length", "reduce the length of the messages", "prompt exceeds max length", "prompt 超长", "number of input tokens exceeds maximum length", "上下文长度超限", "超过上下文长度", "超过模型上下文"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}
func classifyWireError(prefix string, w *wireError) error {
	e := errors.New(prefix + w.Message)
	if overflowSignal(fmt.Sprint(w.Code), w.Message) || overflowSignal(w.Type, w.Message) {
		return &contextOverflowError{e}
	}
	return e
}

// One recovery per rejected inference, using the rejected projection rather than
// trusting the configured window. Never mutate the source transcript or execute a tool.
func (c *Core) recoverOverflow(ctx context.Context, sid string, m Model, key, system string, raw, rejected []ChatMessage, tools []map[string]any, old ContextBudget, state ...string) ([]ChatMessage, ContextBudget, Model, error) {
	c.mu.Lock()
	auto := c.preferences.CompactionAuto == nil || *c.preferences.CompactionAuto
	cp := c.sessions[sid].Checkpoint
	c.mu.Unlock()
	if !auto {
		return nil, old, m, errors.New("服务端上下文超限；自动压缩已关闭，原始历史保留")
	}
	if ctx.Err() != nil {
		return nil, old, m, ctx.Err()
	}
	rejectedCost := estimateRequestWithTools(rejected, tools)
	// A real rejection proves the estimate/declared cap was optimistic. Aim below
	// the rejected input, allowing room for the output and summary.
	limit := m.Context
	if limit <= 0 {
		limit = 32768
	}
	// Choose an input target, not a total-window target: the reserve itself
	// shrinks when the runtime window shrinks (unless the user set MaxOutput).
	desired := rejectedCost * 65 / 100
	// Convert estimator units to physical tokens before recalibration.
	if old.CalibrationFactor > 1000 {
		desired = int(int64(desired) * int64(old.CalibrationFactor) / 1000)
	}
	lo, hi := 1, limit-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if mid-outputReserve(mid, m.MaxOutput) <= desired {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	target := lo
	if target <= outputReserve(target, m.MaxOutput)+256 {
		return nil, old, m, errors.New("上下文超限：没有足够的空间保留当前请求及输出预算")
	}
	smaller := m
	smaller.Context = target
	c.mu.Lock()
	c.emit("session.compaction.overflow", map[string]any{"sessionID": sid, "limit": target})
	c.mu.Unlock()
	runtimeState := ""
	if len(state) > 0 {
		runtimeState = state[0]
	}
	view, b, e := c.compactHistoryWithState(ctx, sid, smaller, key, system, runtimeState, raw, cp, tools, true)
	if e != nil {
		return nil, b, m, fmt.Errorf("上下文超限恢复失败（原始会话保留）：%w", e)
	}
	if estimateRequestWithTools(view, tools) >= rejectedCost {
		return nil, b, m, errors.New("上下文超限：无法进一步缩减请求而不丢失当前用户输入或工具结构；请缩短任务或调整模型窗口")
	}
	b.Recovered = old.Recovered + 1
	return view, b, smaller, nil
}
