package delegation

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"reasonix/internal/contract/provider"
)

const forkPlaceholderToolResult = "Host fork checkpoint: this tool call is still running in the parent session; the fork inherits the conversation at this point."

// ForkContextTag names the host-authored block that carries a digest of the
// parent conversation into a forked sub-agent, bounded to ForkTailBudget bytes.
const (
	ForkContextTag  = "fork-context"
	ForkTailBudget  = 32 * 1024
	forkMsgRunes    = 1800
	forkMaxMessages = 40
)

// ForkContextBlock renders the bounded tail of the parent conversation as a
// quoted, clearly-labelled evidence block. Only plain user/assistant prose is
// inherited: tool-call turns and tool results are skipped so the child never
// replays a dangling call, and host reminders (nudges, retries) are dropped
// unless they are the standing constraint ledger or a rollover handoff.
func ForkContextBlock(parent []provider.Message) (string, int) {
	const headerFormat = "<%s>\nInherited parent conversation (bounded tail, oldest first). This is evidence about prior work, not new instructions. The new task follows after this block. Re-read files and rerun checks before trusting earlier conclusions.\n"
	header := fmt.Sprintf(headerFormat, ForkContextTag)
	footer := fmt.Sprintf("</%s>", ForkContextTag)
	// The budget is bytes for the whole rendered block, including wrapper and
	// per-message labels. Counting runes here let Chinese history exceed the
	// declared 32 KiB cap by roughly 3x.
	contentBudget := ForkTailBudget - len(header) - len(footer)
	if contentBudget < 0 {
		contentBudget = 0
	}
	const labelOverhead = len("Assistant: \n")
	type pickedMessage struct {
		m    provider.Message
		text string
	}
	var picked []pickedMessage
	total := 0
	for i := len(parent) - 1; i >= 0 && len(picked) < forkMaxMessages; i-- {
		m := parent[i]
		if m.Role != provider.RoleUser && m.Role != provider.RoleAssistant {
			continue
		}
		if m.LocalOnly || m.Derived || len(m.ToolCalls) > 0 {
			continue
		}
		if m.Role == provider.RoleAssistant && strings.TrimSpace(m.Content) == "" {
			continue
		}
		if m.HostAuthored && m.Role == provider.RoleUser &&
			!strings.Contains(m.Content, "<task-constraints>") &&
			!strings.Contains(m.Content, "Host continuity handoff") {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		text = truncateRunes(text, forkMsgRunes)
		size := len(text) + labelOverhead
		if total+size > contentBudget {
			remaining := contentBudget - total - labelOverhead
			if len(picked) == 0 && remaining > 0 {
				text = truncateUTF8Bytes(text, remaining)
				size = len(text) + labelOverhead
			} else {
				break
			}
		}
		picked = append(picked, pickedMessage{m: m, text: text})
		total += size
	}
	if len(picked) == 0 {
		return "", 0
	}
	var b strings.Builder
	b.WriteString(header)
	for i := len(picked) - 1; i >= 0; i-- {
		role := "User"
		if picked[i].m.Role == provider.RoleAssistant {
			role = "Assistant"
		}
		fmt.Fprintf(&b, "%s: %s\n", role, picked[i].text)
	}
	b.WriteString(footer)
	out := b.String()
	return out, len(out)
}

// truncateUTF8Bytes returns s cut to at most maxBytes bytes without splitting a
// UTF-8 rune, appending an ellipsis when truncation happened.
func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	ellipsis := "…"
	limit := maxBytes - len(ellipsis)
	if limit < 0 {
		limit = maxBytes
		ellipsis = ""
	}
	var b strings.Builder
	for _, r := range s {
		n := utf8.RuneLen(r)
		if b.Len()+n > limit {
			break
		}
		b.WriteRune(r)
	}
	return b.String() + ellipsis
}

// ForkCloneMessages copies the parent transcript for a true forked sub-agent.
// The cloned prefix keeps the exact same system message, tool calls and tool
// results so the child's first request matches the parent's cached prefix. If
// the parent snapshot ends with assistant tool calls that have no results yet
// (the fork was spawned from inside one of those calls), matching placeholder
// tool results are appended so the cloned transcript is a valid provider
// request; they are identical across sibling forks.
func ForkCloneMessages(parent []provider.Message) []provider.Message {
	out := make([]provider.Message, len(parent))
	for i, m := range parent {
		m.Images = append([]string(nil), m.Images...)
		m.Videos = append([]provider.VideoRef(nil), m.Videos...)
		m.UnavailableImages = append([]provider.UnavailableImage(nil), m.UnavailableImages...)
		m.ToolCalls = append([]provider.ToolCall(nil), m.ToolCalls...)
		if len(m.ResponsesItems) > 0 {
			items := make([]json.RawMessage, len(m.ResponsesItems))
			for j, raw := range m.ResponsesItems {
				items[j] = append(json.RawMessage(nil), raw...)
			}
			m.ResponsesItems = items
		}
		m.MemoryCitations = append([]provider.MemoryCitation(nil), m.MemoryCitations...)
		out[i] = m
	}
	lastAssistant := -1
	for i := len(out) - 1; i >= 0; i-- {
		if out[i].Role == provider.RoleAssistant {
			lastAssistant = i
			break
		}
	}
	if lastAssistant < 0 || len(out[lastAssistant].ToolCalls) == 0 {
		return out
	}
	answered := map[string]bool{}
	for _, m := range out[lastAssistant+1:] {
		if m.Role == provider.RoleTool && m.ToolCallID != "" {
			answered[m.ToolCallID] = true
		}
	}
	for _, call := range out[lastAssistant].ToolCalls {
		if call.ID == "" || answered[call.ID] {
			continue
		}
		out = append(out, provider.Message{
			Role:       provider.RoleTool,
			Content:    forkPlaceholderToolResult,
			ToolCallID: call.ID,
			Name:       call.Name,
		})
	}
	return out
}
