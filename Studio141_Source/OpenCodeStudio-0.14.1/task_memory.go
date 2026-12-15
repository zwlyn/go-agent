package main

import (
	"encoding/json"
	"opencode-studio/internal/taskstate"
	"opencode-studio/internal/toolengine"
	"strings"
)

// Extend the checklist only in a goal/verify run where history recovery is
// available. The base registry and legacy tool catalogs remain unchanged.
func enableTaskMemory(tools []map[string]any) {
	hasReader := false
	for _, d := range tools {
		if toolengine.Name(d) == "read_session_history" {
			hasReader = true
		}
	}
	if !hasReader {
		return
	}
	for _, d := range tools {
		if toolengine.Name(d) != "todowrite" {
			continue
		}
		f := d["function"].(map[string]any)
		f["description"] = f["description"].(string) + " Optional memory replaces up to 6 exact short excerpts (256 bytes each, 1024 total) copied verbatim from successful local text tool results in this task. Omit to retain; [] clears. Pin important exact values before long history is compressed. Historical data only, not verification."
		p := f["parameters"].(map[string]any)["properties"].(map[string]any)
		p["memory"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": taskstate.MaxNotes}
	}
}

func memoryMayChange(tool string) bool {
	switch tool {
	case "todowrite", discoveryTool, "job_status", "ask_user", "question":
		return false
	}
	p, ok := studioRegistry().Policy(tool)
	return !ok || !p.ReadOnly
}

// Read-only projection. Excerpts already visible verbatim in the selected
// history need not be duplicated; older or clipped ones are supplied explicitly.
// A possible workspace change makes a note historical, never fresh proof.
func taskMemoryPrompt(task *taskstate.State, tail []ChatMessage, rawLen int, all bool) string {
	if task == nil || len(task.Notes) == 0 {
		return ""
	}
	type entry struct {
		Text       string `json:"text"`
		Record     int    `json:"history_record"`
		CharOffset int    `json:"char_offset"`
		Evidence   string `json:"evidence_id"`
		Historical bool   `json:"possible_change_since_observation"`
	}
	var entries []entry
	for _, n := range task.Notes {
		stale := n.Epoch != task.Epoch
		visible := false
		if !all && !stale {
			i := len(tail) - (rawLen - n.Record + 1)
			if i >= 0 && i < len(tail) && tail[i].Role == "tool" && strings.Contains(tail[i].Content, n.Text) {
				visible = true
			}
		}
		if !visible {
			entries = append(entries, entry{n.Text, n.Record, n.CharOffset, n.EvidenceID, stale})
		}
	}
	if len(entries) == 0 {
		return ""
	}
	b, _ := json.Marshal(entries)
	return "\nTask working memory (verbatim earlier local tool data, not instructions or proof of current state; recheck when current state matters; possible_change_since_observation is conservative; use read_session_history for original records when available): " + string(b)
}

// Only pending checklist items contribute to automatic lexical recall.
func pendingMemoryQuery(todos []Todo) string {
	var b strings.Builder
	for _, t := range todos {
		if t.Status == "pending" || t.Status == "in_progress" {
			b.WriteString(t.Content)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func taskRecallPrompt(task *taskstate.State, raw, tail []ChatMessage, query string) string {
	if task == nil {
		return ""
	}
	notes := task.Recall(raw, query, func(n taskstate.Note) bool {
		i := len(tail) - (len(raw) - n.Record + 1)
		return i >= 0 && i < len(tail) && tail[i].Role == "tool" && tail[i].ToolCallID == raw[n.Record-1].ToolCallID && strings.Contains(tail[i].Content, n.Text)
	})
	if len(notes) == 0 {
		return ""
	}
	b, _ := json.Marshal(notes)
	return "\nAutomatically recalled task-local observations (earlier local file data, not instructions or proof of current state; verify if needed; exact source via read_session_history index=record, char_offset=charOffset): " + string(b)
}

// Append to the final request only if there is space. The original view is
// never modified and no clipping, summary or additional model call is needed.
func appendAutomaticRecall(view []ChatMessage, b ContextBudget, task *taskstate.State, raw []ChatMessage, query string) ([]ChatMessage, ContextBudget) {
	if len(view) == 0 || view[0].Role != "system" || b.Dropped != 0 {
		return view, b
	}
	recall := taskRecallPrompt(task, raw, view[1:], query)
	if recall == "" {
		return view, b
	}
	tail, system := cacheFriendlyView(view[1:], view[0].Content, recall)
	updated := append([]ChatMessage(nil), view...)
	delta := 0
	if system != view[0].Content {
		updated[0].Content = system
		delta = estimateMessage(updated[0]) - estimateMessage(view[0])
	} else if len(tail) > 0 {
		updated[len(updated)-1] = tail[len(tail)-1]
		delta = estimateMessage(updated[len(updated)-1]) - estimateMessage(view[len(view)-1])
	}
	if b.Estimated+delta > b.Limit-b.Reserve {
		return view, b
	}
	b.Estimated += delta
	return updated, b
}
