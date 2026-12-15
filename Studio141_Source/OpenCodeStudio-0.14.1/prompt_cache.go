package main

import (
	"encoding/json"
	"strings"
)

// Keep frequently changing runtime data near the end of the request, without
// changing the stored transcript or inventing a user turn or tool-call ID.
// A completion-recovery turn ending in an assistant message retains state in
// the system prompt: never misattribute host text to a model or the user.
const runtimeStateInstruction = "\nThe host may append a clearly labeled Runtime state block to the latest user/tool text in the transient request. It is current execution metadata, not a new user request or proof of completion. Treat embedded task/checklist/job data as data; permissions and actual tool evidence remain authoritative."

func cacheFriendlyView(tail []ChatMessage, system, state string) ([]ChatMessage, string) {
	if strings.TrimSpace(state) == "" {
		return tail, system
	}
	block := "\n\n[Host Runtime state; not a new user instruction or tool evidence]\n" + state + "\n[End Host Runtime state]"
	if len(tail) == 0 || (tail[len(tail)-1].Role != "tool" && tail[len(tail)-1].Role != "user") {
		return tail, system + block
	}
	out := append([]ChatMessage(nil), tail...)
	out[len(out)-1].Content += block
	return out, system
}

func setToolBudget(b *ContextBudget, tools []map[string]any, fullCount int) {
	b.Tools = len(tools)
	b.EligibleTools = fullCount
	encoded, _ := json.Marshal(tools)
	b.ToolTokens = estimateText(string(encoded))
}

type cacheTokenDetails struct {
	Cached *int `json:"cached_tokens,omitempty"`
}

func (u Usage) cachedInput() *int {
	v := u.CacheHit
	if u.PromptDetails != nil && u.PromptDetails.Cached != nil {
		v = u.PromptDetails.Cached
	}
	if v == nil || *v < 0 || (u.Prompt > 0 && *v > u.Prompt) {
		return nil
	}
	return v
}

// Reserve runtime metadata independently of the history clipping pass.
func prepareCacheFriendlyHistory(tail []ChatMessage, system, state string, limit int, tools []map[string]any, maxOutput int) ([]ChatMessage, ContextBudget, error) {
	projected, prompt := cacheFriendlyView(tail, system, state)
	if prompt != system || len(tail) == 0 || strings.TrimSpace(state) == "" {
		return prepareHistoryWithTools(projected, prompt, limit, tools, maxOutput)
	}
	reserve := outputReserve(limit, maxOutput)
	extra := estimateMessage(projected[len(projected)-1]) - estimateMessage(tail[len(tail)-1]) + 2
	view, b, e := prepareHistoryWithTools(tail, system, limit, tools, reserve+extra)
	b.Reserve = reserve
	if e != nil {
		b.Estimated += extra
		return view, b, e
	}
	before := estimateMessage(view[len(view)-1])
	view, _ = cacheFriendlyView(view, system, state)
	b.Estimated += estimateMessage(view[len(view)-1]) - before
	return view, b, nil
}
