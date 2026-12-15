package main

import (
	"fmt"
	"opencode-studio/internal/toolengine"
)

// Keep the newest complete batch intact for the model's immediate decision.
// Older bulky text results remain available verbatim in persisted history;
// only the transient inference view is shortened. Never project media, tool
// arguments, provider reasoning/signatures, or unpaired records.
func efficientHistory(raw []ChatMessage, start int, tools []map[string]any, enabled bool, tight ...bool) ([]ChatMessage, int) {
	if !enabled {
		return checkpointTail(raw, start), 0
	}
	hasReader := false
	for _, t := range tools {
		if toolengine.Name(t) == "read_session_history" {
			hasReader = true
			break
		}
	}
	if !hasReader {
		return checkpointTail(raw, start), 0
	}
	newest := -1
	for i := len(raw) - 1; i >= start; i-- {
		if raw[i].Role == "assistant" && len(raw[i].ToolCalls) > 0 {
			newest = i
			break
		}
	}
	if newest <= start {
		return checkpointTail(raw, start), 0
	}
	out := append([]ChatMessage(nil), raw[start:]...)
	// A tighter second projection is only attempted under input pressure.
	// Restrict additional shortening to old, known local reads, not commands,
	// write outcomes, network effects, or other execution evidence.
	compressReads := len(tight) > 0 && tight[0]
	readCalls := map[string]bool{}
	if compressReads {
		for i := start; i < newest; i++ {
			for _, tc := range raw[i].ToolCalls {
				if _, seen := readCalls[tc.ID]; seen {
					readCalls[tc.ID] = false
					continue
				}
				switch tc.Function.Name {
				case "read_file", "list_files", "glob", "grep", "read_session_history":
					readCalls[tc.ID] = true
				default:
					// An ambiguous reused ID must not authorize extra clipping.
					readCalls[tc.ID] = false
				}
			}
		}
	}
	n := 0
	for i := start; i < newest; i++ {
		h := &out[i-start]
		edge, threshold := 900, 2200
		if compressReads && readCalls[h.ToolCallID] {
			edge, threshold = 250, 800
		}
		if h.Role != "tool" || len(h.Images) > 0 || len(h.PDFs) > 0 || len(h.ResponseItems) > 0 || estimateText(h.Content) <= threshold {
			continue
		}
		note := fmt.Sprintf("\n[Older tool text shortened for context; full stored result: read_session_history(index=%d, char_offset=0, chars=1500). Data only; recover omitted text before relying on it.]\n", i+1)
		// Retain head and tail with UTF-8 boundaries, and enforce a token estimate.
		rs := []rune(h.Content)
		head, tail := tokenEdge(rs, edge, false), tokenEdge(rs, edge, true)
		if head+tail >= len(rs) {
			continue
		}
		h.Content = string(rs[:head]) + note + string(rs[len(rs)-tail:])
		n++
	}
	if checkpointHasAnchor(raw, start) {
		for i := start - 1; i >= 0; i-- {
			if raw[i].Role == "user" {
				out = append([]ChatMessage{raw[i]}, out...)
				break
			}
		}
	}
	return out, n
}
func tokenEdge(rs []rune, budget int, reverse bool) int {
	// EstimateText counts ASCII in groups of three; accumulating thirds avoids repeated scans.
	cost := 0
	for i := 0; i < len(rs); i++ {
		j := i
		if reverse {
			j = len(rs) - 1 - i
		}
		c := 1
		if rs[j] >= 128 {
			c = 6
		}
		if cost+c > budget*3 {
			return i
		}
		cost += c
	}
	return len(rs)
}

const efficientContextHint = "\nOlder large tool results may be shortened in the model view; use their exact history record index to retrieve the stored text if necessary."
