package main

import (
	"encoding/json"
	"fmt"
	sessionstore "opencode-studio/internal/session"
	"strings"
	"unicode/utf8"
)

// Estimate, not a model tokenizer. Include schema, role framing and UTF-8 text.
func estimateText(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+2)/3 + other*2
}
func estimateMessage(m ChatMessage) int {
	images := m.Images
	m.Images = nil
	pdfs := m.PDFs
	m.PDFs = nil
	b, _ := json.Marshal(m)
	n := 12 + estimateText(string(b))
	for _, im := range images {
		n += 256 + 256*((im.Width+511)/512)*((im.Height+511)/512)
	}
	for _, p := range pdfs {
		n += 1024 + p.Bytes/4096
	} // heuristic only, provider document tokens are unknown
	return n
}
func estimateRequest(h []ChatMessage) int {
	return estimateRequestWithTools(h, definitions())
}
func estimateRequestWithTools(h []ChatMessage, tools []map[string]any) int {
	b, _ := json.Marshal(tools)
	n := 32 + estimateText(string(b))
	for _, m := range h {
		n += estimateMessage(m)
	}
	return n
}

type ContextBudget = sessionstore.ContextBudget

func outputReserve(limit int, requested ...int) int {
	reserve := max(256, min(8192, limit/4))
	if len(requested) > 0 {
		reserve = max(reserve, requested[0])
	}
	return reserve
}

// Build a transient model view. Never mutate stored history, never orphan tool replies.
// Drop whole older user turns first, then shorten tool output in the active turn.
func prepareHistory(history []ChatMessage, system string, limit int) ([]ChatMessage, ContextBudget, error) {
	return prepareHistoryWithTools(history, system, limit, definitions())
}
func prepareHistoryWithTools(history []ChatMessage, system string, limit int, tools []map[string]any, requestedOutput ...int) ([]ChatMessage, ContextBudget, error) {
	if limit <= 0 {
		limit = 32768
	}
	reserve := outputReserve(limit, requestedOutput...)
	budget := ContextBudget{Limit: limit, Reserve: reserve}
	h := append([]ChatMessage{{Role: "system", Content: system}}, history...)
	// Measure once and subtract whole-turn costs, rather than reserializing long histories.
	costs := make([]int, len(h))
	imageBytes := 0
	pdfBytes := 0
	pdfCosts := make([]int, len(h))
	imageCosts := make([]int, len(h))
	budget.Estimated = estimateRequestWithTools(nil, tools)
	for i, m := range h {
		costs[i] = estimateMessage(m)
		for _, im := range m.Images {
			imageCosts[i] += len(im.Data)
		}
		imageBytes += imageCosts[i]
		for _, p := range m.PDFs {
			pdfCosts[i] += len(p.Data)
		}
		pdfBytes += pdfCosts[i]
		budget.Estimated += costs[i]
	}
	fits := func() bool {
		return budget.Estimated <= limit-reserve && imageBytes <= 6<<20 && pdfBytes+imageBytes <= maxPDFWireBytes+64
	}
	if fits() {
		return h, budget, nil
	}
	omittedSystem := ChatMessage{Role: "system", Content: system + "\nOlder conversation turns omitted to fit context; inspect workspace again when necessary."}
	newest := 0
	for i := 1; i < len(h); i++ {
		if h[i].Role == "user" {
			newest = i
		}
	}
	droppedUntil := 1
	for i := 2; i <= newest; i++ {
		if h[i].Role != "user" {
			continue
		}
		if droppedUntil == 1 {
			budget.Estimated += estimateMessage(omittedSystem) - costs[0]
		}
		for j := droppedUntil; j < i; j++ {
			budget.Estimated -= costs[j]
			imageBytes -= imageCosts[j]
			pdfBytes -= pdfCosts[j]
		}
		budget.Dropped += i - droppedUntil
		droppedUntil = i
		if fits() {
			break
		}
	}
	if droppedUntil > 1 {
		h = append([]ChatMessage{omittedSystem}, h[droppedUntil:]...)
	}
	if fits() {
		return h, budget, nil
	}
	// Preserve role, tool ID, and arguments. Truncate only result text in oldest-first order.
	for _, max := range []int{4096, 1024, 256, 0} {
		for i := 1; i < len(h); i++ {
			if h[i].Role != "tool" || len(h[i].Content) <= max+100 || strings.HasPrefix(h[i].Content, "[Tool output omitted") {
				continue
			}
			oldCost := estimateMessage(h[i])
			h[i].Content = clipTool(h[i].Content, max)
			budget.Estimated += estimateMessage(h[i]) - oldCost
			budget.Shortened++
			if fits() {
				return h, budget, nil
			}
		}
	}
	return nil, budget, fmt.Errorf("当前任务及工具定义预计需要 %d tokens，超过输入预算 %d；请增大上下文或缩小任务（估算值）", budget.Estimated, limit-reserve)
}
func clipTool(s string, max int) string {
	if max > 0 && len(s) <= max {
		return s
	}
	if max == 0 {
		return "[Tool output omitted to fit context; read again if needed.]"
	}
	n := max / 2
	a := n
	b := len(s) - n
	for a > 0 && !utf8.RuneStart(s[a]) {
		a--
	}
	for b < len(s) && !utf8.RuneStart(s[b]) {
		b++
	}
	return s[:a] + "\n[Tool output shortened to fit context]\n" + s[b:]
}
