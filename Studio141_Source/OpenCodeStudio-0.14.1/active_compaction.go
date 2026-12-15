package main

import (
	"fmt"
	"strings"
)

// A boundary is immediately before a user/assistant record or at EOF, with
// no outstanding assistant tool calls. Do not split a protocol exchange.
func safeCheckpointBoundary(h []ChatMessage, end int) bool {
	if end <= 0 || end > len(h) || (end < len(h) && h[end].Role != "user" && h[end].Role != "assistant") {
		return false
	}
	for i := 0; i < end; i++ {
		m := h[i]
		if m.Role == "tool" {
			return false
		}
		if len(m.ToolCalls) == 0 {
			continue
		}
		if m.Role != "assistant" || i+len(m.ToolCalls) >= end {
			return false
		}
		ids := map[string]bool{}
		for _, t := range m.ToolCalls {
			if t.ID == "" || ids[t.ID] {
				return false
			}
			ids[t.ID] = true
		}
		for j := 0; j < len(m.ToolCalls); j++ {
			i++
			if h[i].Role != "tool" || !ids[h[i].ToolCallID] {
				return false
			}
			delete(ids, h[i].ToolCallID)
		}
	}
	return true
}
func checkpointHasAnchor(h []ChatMessage, start int) bool {
	return start > 0 && (start == len(h) || h[start].Role != "user")
}
func checkpointTail(h []ChatMessage, start int) []ChatMessage {
	if checkpointHasAnchor(h, start) {
		for i := start - 1; i >= 0; i-- {
			if h[i].Role == "user" {
				return append([]ChatMessage{h[i]}, h[start:]...)
			}
		}
	}
	return h[start:]
}
func activeCheckpointBoundary(h []ChatMessage, start int, emergency bool) int {
	user := -1
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == "user" {
			user = i
			break
		}
	}
	if user < 0 {
		return 0
	}
	// The latest completed exchange is kept normally; if it is itself too
	// large, allow checkpointing it, while retaining the exact user message.
	last, previous := 0, 0
	for i := user + 1; i < len(h); {
		if h[i].Role != "assistant" {
			break
		}
		next := i + 1 + len(h[i].ToolCalls)
		if next > len(h) {
			break
		}
		ids := map[string]bool{}
		for _, t := range h[i].ToolCalls {
			if t.ID == "" || ids[t.ID] {
				return 0
			}
			ids[t.ID] = true
		}
		for j := i + 1; j < next; j++ {
			if h[j].Role != "tool" || !ids[h[j].ToolCallID] {
				return 0
			}
			delete(ids, h[j].ToolCallID)
		}
		if next > start && (next == len(h) || h[next].Role == "assistant") {
			previous, last = last, next
		}
		i = next
	}
	if emergency && last > 0 && safeCheckpointBoundary(h, last) {
		return last
	}
	if previous > 0 && safeCheckpointBoundary(h, previous) {
		return previous
	}
	return 0
}

// Limit by the same estimate used by the request budget, not bytes alone.
func boundedCheckpoint(s string, tokens int) string {
	if estimateText(s) <= tokens {
		return s
	}
	rs := []rune(s)
	lo, hi := 0, len(rs)
	suffix := "\n[checkpoint clipped; original records retained]"
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if estimateText(string(rs[:mid])+suffix) <= tokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(rs[:lo]) + suffix
}

// Extractive fallback: exact snippets only, indexed into immutable history.
func localCheckpoint(h []ChatMessage, offset int, prior string, tokens int) string {
	var b strings.Builder
	b.WriteString("LOCAL EXTRACT (model summary unavailable within budget; incomplete, not verified). Original records retained. Inspect exact history/workspace before acting; do not replay previous operations blindly.\n")
	if prior != "" {
		b.WriteString("Prior checkpoint: " + boundedCheckpoint(prior, tokens/4) + "\n")
	}
	for i, m := range h {
		if m.Role == "user" {
			b.WriteString(fmt.Sprintf("Record %d user: %s\n", offset+i+1, boundedCheckpoint(m.Content, max(80, tokens/5))))
		}
	}
	head := boundedCheckpoint(b.String(), tokens/2)
	b.Reset()
	b.WriteString(head)
	b.WriteByte('\n')
	var lines []string
	left := tokens - estimateText(b.String())
	for i := len(h) - 1; i >= 0 && left > 80; i-- {
		m := h[i]
		if m.Role == "user" {
			continue
		}
		line := fmt.Sprintf("Record %d %s: %s", offset+i+1, m.Role, m.Content)
		for _, t := range m.ToolCalls {
			line += fmt.Sprintf(" [%s id=%s args=%s]", t.Function.Name, t.ID, t.Function.Arguments)
		}
		if m.ToolCallID != "" {
			line += " [tool id=" + m.ToolCallID + "]"
		}
		line = boundedCheckpoint(line, min(320, left-8)) + "\n"
		left -= estimateText(line)
		lines = append(lines, line)
	}
	for i := len(lines) - 1; i >= 0; i-- {
		b.WriteString(lines[i])
	}
	return boundedCheckpoint(b.String(), tokens)
}
