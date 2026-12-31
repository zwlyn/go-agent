package openai

import "reasonix/internal/contract/provider"

// toolCallReasoning returns the reasoning_content to serialize on m, or nil when
// the endpoint's declared protocol has no place for it. replayAll is true when
// the current request carries tools and this DeepSeek client has thinking on:
// the documented contract requires every historical assistant turn to carry the
// key, not only turns that happened to call a tool.
func (c *client) toolCallReasoning(m provider.Message, replayAll bool) *string {
	if m.Role != provider.RoleAssistant {
		return nil
	}
	switch {
	case c.minimax && m.ReasoningContent != "":
		return &m.ReasoningContent
	case c.kimiK3 && (m.ReasoningContent != "" || len(m.ToolCalls) > 0):
		// Kimi K3 requires the complete assistant message on multi-turn and
		// tool-call requests, including provider-issued reasoning.
		return &m.ReasoningContent
	case c.deepseek:
		// DeepSeek wants reasoning_content on all historical assistant turns
		// whenever the request carries tools; an empty value passes. Without
		// tools, only tool-calls turns still need the key. Thinking off
		// tolerates any shape, so the key stays absent there and mixed
		// sessions keep their cache prefix.
		if replayAll || (len(m.ToolCalls) > 0 && (c.RequiresToolCallReasoning() || m.ReasoningContent != "")) {
			return &m.ReasoningContent
		}
	case c.zhipu && m.ReasoningContent != "":
		// GLM interleaved and preserved thinking require provider-issued reasoning
		// returned unchanged in later history, including after thinking is turned
		// off, so an enabled→disabled session keeps valid history bytes.
		return &m.ReasoningContent
	}
	return nil
}
